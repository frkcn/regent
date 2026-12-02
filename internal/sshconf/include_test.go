package sshconf

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIncludeLineFollowsDir(t *testing.T) {
	home, _ := os.UserHomeDir()
	cases := map[string]string{
		filepath.Join(home, ".config/regent/ssh"): "Include ~/.config/regent/ssh/*.conf",
		"/opt/x/regent/ssh":                       "Include /opt/x/regent/ssh/*.conf",
		"/opt/my dir/ssh":                         `Include "/opt/my dir/ssh/*.conf"`,
	}
	for dir, want := range cases {
		if got := (Files{Dir: dir}).IncludeLine(); got != want {
			t.Errorf("dir %s: %q, want %q", dir, got, want)
		}
	}
}
