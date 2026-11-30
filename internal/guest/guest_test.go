package guest

import (
	"context"
	"io"
	"os/exec"
	"reflect"
	"testing"

	"github.com/frkcn/regent/internal/vm"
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
	st, err := ParseStatus(`{"tailscale":{"state":"running","dns_name":"regent-dev.tail1234.ts.net","tags":["tag:regent"],"https":{"state":"available"}}}`)
	if err != nil || st == nil || st.DNSName != "regent-dev.tail1234.ts.net" || st.HTTPS.State != "available" {
		t.Errorf("ParseStatus = %+v, %v", st, err)
	}
	if st, err := ParseStatus(`{"endpoint":"unix:///x"}`); err != nil || st != nil {
		t.Errorf("Tailscale off: got %+v, %v; want nil", st, err)
	}
}
