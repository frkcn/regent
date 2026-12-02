package main

import (
	"context"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/frkcn/regent/internal/store"
)

func TestDesktopFromForwards(t *testing.T) {
	out := []byte(`{"forwards": [
		{"state": "orphaned", "listen": "127.0.0.1:1111", "connect": "localhost:8080"},
		{"state": "active", "listen": "127.0.0.1:2222", "connect": "localhost:3000"},
		{"state": "active", "listen": "127.0.0.1:59719", "connect": "localhost:8080"}]}`)
	if got := desktopFromForwards(out, &store.Env{Name: "desk"}); got != "http://localhost:59719/" {
		t.Errorf("linux: %q", got)
	}
	mac := &store.Env{Name: "mac", Backend: "tart", DesktopToken: "tok"}
	if got := desktopFromForwards(out, mac); got != "http://localhost:59719/#token=tok" {
		t.Errorf("macos: %q", got)
	}
	if got := desktopFromForwards([]byte(`{"forwards": []}`), mac); got != "" {
		t.Errorf("none open: %q", got)
	}
}

// Another program listening on the desktop's saved port must not get the viewer's
// address, which carries the macOS token.
func TestExistingDesktopIgnoresOtherListeners(t *testing.T) {
	t.Setenv("REGENT_INTEGRATIONS", "") // no Rex: the ssh forward path
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	port := l.Addr().(*net.TCPAddr).Port
	e := &store.Env{Name: "mac", Backend: "tart", DesktopToken: "tok", DesktopPort: port}
	if err := os.MkdirAll(store.Dir(e.Name), 0o700); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		record string // the forward record's content; "" for none
	}{
		{"no record", ""},
		{"record of a process that isn't ssh", strconv.Itoa(os.Getpid())},
		{"record of a process that's gone", "999999"},
		{"garbage record", "not a pid"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			os.Remove(desktopForwardFile(e))
			if tt.record != "" {
				if err := os.WriteFile(desktopForwardFile(e), []byte(tt.record), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if got := existingDesktop(context.Background(), e); got != "" {
				t.Errorf("existingDesktop = %q, want \"\" (not regent's forward)", got)
			}
		})
	}
}

func TestIsSSHForward(t *testing.T) {
	ours := "ssh " + strings.Join(sshForwardArgs("regent-mac", 5000, desktopPort), " ")
	tests := []struct {
		command string
		want    bool
	}{
		{ours, true},
		{ours + "\n", true},
		{"python3 -m http.server 5000", false},
		{"ssh -N -L 127.0.0.1:5000:localhost:8080 regent-other", false},
		{"ssh -N -o BatchMode=yes -o ExitOnForwardFailure=yes -L 127.0.0.1:5001:localhost:8080 regent-mac", false},
	}
	for _, tt := range tests {
		if got := isSSHForward(tt.command, "regent-mac", 5000, desktopPort); got != tt.want {
			t.Errorf("isSSHForward(%q) = %v, want %v", tt.command, got, tt.want)
		}
	}
}
