package tart

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/frkcn/regent/internal/vm"
)

// fakeTart is a backend whose tart records each command and its stdin on a line and reports the given
// machines as running (so launch doesn't start them).
func fakeTart(t *testing.T, machines ...string) (b Backend, calls func() []string) {
	t.Helper()
	dir := t.TempDir()
	var list []string
	for _, m := range machines {
		list = append(list, `{"Name":"`+m+`","Source":"local","State":"running"}`)
	}
	log := filepath.Join(dir, "calls")
	script := "#!/bin/sh\n" +
		"printf '%s ' \"$@\" | tr '\\n' ' ' >> " + quote(log) + "\n" +
		"[ \"$2\" = -i ] && tr '\\n' ' ' >> " + quote(log) + "\necho >> " + quote(log) + "\n" +
		"[ \"$1\" = list ] && echo " + quote("["+strings.Join(list, ",")+"]") + "\n" +
		"exit 0\n"
	bin := filepath.Join(dir, "tart")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return Backend{StateDir: filepath.Join(dir, "state"), Bin: bin}, func() []string {
		data, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(log); err != nil {
			t.Fatal(err)
		}
		return strings.Split(strings.TrimSpace(string(data)), "\n")
	}
}

// index is the first call that has every one of parts, or -1.
func index(calls []string, parts ...string) int {
	for i, c := range calls {
		all := true
		for _, p := range parts {
			all = all && strings.Contains(c, p)
		}
		if all {
			return i
		}
	}
	return -1
}

func TestBuildSetsDNSBeforeProvisioning(t *testing.T) {
	b, calls := fakeTart(t, "img-building")
	if err := b.Build(context.Background(), vm.BuildSpec{Dir: t.TempDir(), Tag: "img", From: "base", DNS: "9.9.9.9"}, func(string) {}); err != nil {
		t.Fatal(err)
	}
	got := calls()
	dns, provision := index(got, "-setdnsservers", " 9.9.9.9 "), index(got, "provision.sh")
	if dns < 0 || provision < 0 || dns > provision {
		t.Errorf("DNS set in call %d, provision.sh in %d:\n%s", dns, provision, strings.Join(got, "\n"))
	}
}

func TestStartSetsDNSBeforeBoot(t *testing.T) {
	for _, tt := range []struct{ name, dns, want string }{
		{"server", "9.9.9.9", " 9.9.9.9 "},
		// The image can carry the server it was built with: none given means DHCP's again.
		{"none", "", " empty "},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b, calls := fakeTart(t, "regent-mac")
			check := func(op string) {
				t.Helper()
				got := calls()
				dns, boot := index(got, "-setdnsservers", tt.want), index(got, "regent-boot")
				if dns < 0 || boot < 0 || dns > boot {
					t.Errorf("%s: DNS set in call %d, boot script in %d:\n%s", op, dns, boot, strings.Join(got, "\n"))
				}
			}
			ctx := context.Background()
			if err := b.Run(ctx, vm.RunSpec{Name: "regent-mac", Image: "img", DNS: tt.dns}); err != nil {
				t.Fatal(err)
			}
			check("run")
			if err := b.Start(ctx, "regent-mac"); err != nil {
				t.Fatal(err)
			}
			check("start")
		})
	}
}

// Machines made before regent kept their DNS server start as they did.
func TestStartLeavesDNSOfOlderMachines(t *testing.T) {
	b, calls := fakeTart(t, "regent-mac")
	if err := os.MkdirAll(b.StateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b.specPath("regent-mac"), []byte(`{"env":{},"dirs":null}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := b.Start(context.Background(), "regent-mac"); err != nil {
		t.Fatal(err)
	}
	if got := calls(); index(got, "-setdnsservers") >= 0 {
		t.Errorf("DNS changed:\n%s", strings.Join(got, "\n"))
	}
}

// setDNSScript runs here against a stand-in networksetup.
func TestSetDNSScript(t *testing.T) {
	for _, tt := range []struct {
		name, services, want string
		fails                bool
	}{
		{"every service", "Ethernet\n*USB 10/100 LAN", "[Ethernet][1.1.1.1]\n[USB 10/100 LAN][1.1.1.1]\n", false},
		{"no service", "", "", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			log := filepath.Join(dir, "log")
			ns := "#!/bin/sh\nif [ \"$1\" = -listallnetworkservices ]; then echo 'An asterisk (*) denotes that a network service is disabled.'; printf '%s' " + quote(tt.services) +
				"; else printf '[%s][%s]\\n' \"$2\" \"$3\" >> " + quote(log) + "; fi\n"
			for name, body := range map[string]string{"networksetup": ns, "sudo": "#!/bin/sh\nexec \"$@\"\n"} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			c := exec.Command("/bin/sh", "-s", "1.1.1.1")
			c.Stdin = strings.NewReader(setDNSScript)
			c.Env = []string{"PATH=" + dir + ":/usr/bin:/bin"}
			out, err := c.CombinedOutput()
			if (err != nil) != tt.fails {
				t.Errorf("err = %v, want failure %v: %s", err, tt.fails, out)
			}
			if got, _ := os.ReadFile(log); string(got) != tt.want {
				t.Errorf("set %q, want %q", got, tt.want)
			}
		})
	}
}

func TestParseList(t *testing.T) {
	vms, err := ParseList(`[{"Name":"regent-mac","Source":"local","State":"running","Disk":50,"Size":20},{"Name":"ghcr.io/cirruslabs/macos-golden-gate-base:latest","Source":"OCI","State":"stopped"}]`)
	if err != nil || len(vms) != 2 || !vms[0].Running || vms[1].Running {
		t.Fatalf("ParseList = %+v, %v", vms, err)
	}
}

func TestDirs(t *testing.T) {
	got := Dirs([]string{"/data/shared/gh:/regent-shared/gh", "/data/shared/git:/regent-shared/git:ro"})
	want := []string{"gh:/data/shared/gh", "git:/data/shared/git:ro"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Dirs = %q, want %q", got, want)
	}
}

func TestMegabytes(t *testing.T) {
	for in, want := range map[string]int{"8G": 8192, "512M": 512, "16g": 16384, "x": 0} {
		if got := megabytes(in); got != want {
			t.Errorf("megabytes(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestBootCommandKeepsEnvOutOfArgv(t *testing.T) {
	env := map[string]string{
		"REGENT_DESKTOP_TOKEN": "tok-SECRET",
		"REGENT_SHARE_ENV":     "A=/x;B=/y z",
		"REGENT_PROXY_CA":      "-----BEGIN-----\nline 2\n-----END-----",
	}
	script := filepath.Join(t.TempDir(), "boot")
	if err := os.WriteFile(script, []byte("printf '%s|%s|%s' \"$REGENT_DESKTOP_TOKEN\" \"$REGENT_SHARE_ENV\" \"$REGENT_PROXY_CA\""), 0o755); err != nil {
		t.Fatal(err)
	}
	stdin, argv := bootCommand(env, script)
	if strings.Contains(strings.Join(argv, " "), "SECRET") {
		t.Errorf("the token is in argv, which ps shows: %q", argv)
	}
	// The guest runs argv with stdin; bash on this Mac stands in for it.
	c := exec.Command(argv[0], argv[1:]...)
	c.Stdin = bytes.NewReader(stdin)
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if want := "tok-SECRET|A=/x;B=/y z|-----BEGIN-----\nline 2\n-----END-----"; string(out) != want {
		t.Errorf("boot script saw %q, want %q", out, want)
	}
}
