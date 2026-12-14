package guest

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/frkcn/regent/internal/vm"
	"github.com/frkcn/regent/internal/vm/fake"
)

// localShell is a vm.Backend whose Exec runs the command on this machine, to test the
// shell scripts regent sends into guests.
type localShell struct{ vm.Backend }

func (localShell) Exec(ctx context.Context, _, _ string, stdin io.Reader, argv ...string) (string, error) {
	if argv[0] == "env" { // run the script itself; the clean environment is the guest's business
		for i, a := range argv {
			if a == "bash" {
				argv = argv[i:]
				break
			}
		}
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdin = stdin
	out, err := cmd.Output()
	return string(out), err
}

func TestVersionsScript(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	g := Guest{VM: localShell{}, Name: "x"}
	got, err := g.Versions(context.Background(), []string{"good", "bad", "multi"}, map[string]string{
		"good":  "echo 'tool 1.2.3'",
		"bad":   "echo 'not found' >&2; exit 127",
		"multi": "printf 'v2\\nsecond line\\n'",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []Version{
		{ID: "good", Output: "tool 1.2.3", OK: true},
		{ID: "bad", Output: "not found", OK: false},
		{ID: "multi", Output: "v2", OK: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Versions = %+v, want %+v", got, want)
	}
}

func TestParseStatus(t *testing.T) {
	st, err := ParseStatus(`{"tailscale":{"state":"running","dns_name":"regent-dev.tail1234.ts.net","https":{"state":"available"}}}`)
	if err != nil || st == nil || st.DNSName != "regent-dev.tail1234.ts.net" || st.HTTPS.State != "available" {
		t.Errorf("ParseStatus = %+v, %v", st, err)
	}
	for _, off := range []string{`{"endpoint":"unix:///x"}`, `{"tailscale":{"state":"disabled","allow_tailnet_members":false}}`} {
		if st, err := ParseStatus(off); err != nil || st != nil {
			t.Errorf("Tailscale off (%s): got %+v, %v; want nil", off, st, err)
		}
	}
}

func TestWaitSignedIn(t *testing.T) {
	const (
		starting = `{"tailscale":{"state":"starting"}}`
		noLink   = `{"tailscale":{"state":"needs_login"}}`
		linkA    = `{"tailscale":{"state":"needs_login","auth_url":"https://login.tailscale.com/a/1"}}`
		linkB    = `{"tailscale":{"state":"needs_login","auth_url":"https://login.tailscale.com/a/2"}}`
		running  = `{"tailscale":{"state":"running","dns_name":"regent-dev.tail1234.ts.net"}}`
	)
	tests := []struct {
		name     string
		statuses []string // one per look; the last one stays
		nobody   bool     // nobody to show the link to
		links    []string
		needed   string // the link in a SignInNeeded error
		err      string // any other error
	}{
		{name: "already in", statuses: []string{starting, running}},
		{name: "signs in", statuses: []string{starting, noLink, linkA, linkA, running}, links: []string{"https://login.tailscale.com/a/1"}},
		{name: "the link changes", statuses: []string{linkA, linkB, running}, links: []string{"https://login.tailscale.com/a/1", "https://login.tailscale.com/a/2"}},
		{name: "never signs in", statuses: []string{linkA}, links: []string{"https://login.tailscale.com/a/1"}, needed: "https://login.tailscale.com/a/1"},
		{name: "nobody there", statuses: []string{linkA}, nobody: true, needed: "https://login.tailscale.com/a/1"},
		{name: "never comes up", statuses: []string{starting}, err: "state starting"},
		// The guest may run anything: only Tailscale's own links reach the Mac's browser.
		{name: "another site", statuses: []string{`{"tailscale":{"state":"needs_login","auth_url":"https://login.tailscale.com.evil.test/a/1"}}`}, err: "isn't a Tailscale one"},
		{name: "a file", statuses: []string{`{"tailscale":{"state":"needs_login","auth_url":"file:///Applications/Calculator.app"}}`}, err: "isn't a Tailscale one"},
		{name: "user info", statuses: []string{`{"tailscale":{"state":"needs_login","auth_url":"https://x@login.tailscale.com/a/1"}}`}, err: "isn't a Tailscale one"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			b := fake.New()
			looks := 0
			b.Machines["m"] = &fake.Machine{State: "running"}
			b.ExecFunc = func(_, _, _ string, argv []string) (string, error) {
				if line := fake.Line(argv); line != "rex server status --json" {
					return "", errors.New("unexpected exec: " + line)
				}
				st := tt.statuses[min(looks, len(tt.statuses)-1)]
				looks++
				return st, nil
			}
			var links []string
			show := func(url string) { links = append(links, url) }
			if tt.nobody {
				show = nil
			}
			st, err := Guest{VM: b, Name: "m"}.WaitSignedIn(context.Background(), 600*time.Millisecond, 600*time.Millisecond, show)
			if !reflect.DeepEqual(links, tt.links) {
				t.Errorf("links shown = %v, want %v", links, tt.links)
			}
			var needed *SignInNeeded
			switch {
			case tt.needed != "":
				if !errors.As(err, &needed) || needed.URL != tt.needed {
					t.Errorf("err = %v, want SignInNeeded with %s", err, tt.needed)
				}
			case tt.err != "":
				if err == nil || errors.As(err, &needed) || !strings.Contains(err.Error(), tt.err) {
					t.Errorf("err = %v, want %q", err, tt.err)
				}
			case err != nil || st.DNSName != "regent-dev.tail1234.ts.net":
				t.Errorf("= %+v, %v; want the running node", st, err)
			}
		})
	}
}
