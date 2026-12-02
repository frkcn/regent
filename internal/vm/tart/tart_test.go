package tart

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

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
