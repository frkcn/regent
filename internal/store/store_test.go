package store

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValidName(t *testing.T) {
	for name, ok := range map[string]bool{
		"dev":     true,
		"web-2":   true,
		"snap-ab": true,
		"d":       false, // too short
		"Dev":     false,
		"2dev":    false,
		"dev-":    false,
		"a_b":     false,
		"egress":  false, // regent's egress proxy keeps its CA and policy there
		"tart":    false, // and the macOS machines' run settings there
	} {
		if err := ValidName(name); (err == nil) != ok {
			t.Errorf("ValidName(%q) = %v, want ok=%v", name, err, ok)
		}
	}
}

func TestSaveConfigIsPrivate(t *testing.T) {
	tests := []struct {
		name     string
		existing bool // a config written by an older regent (0644 in a 0755 dir)
	}{
		{"new", false},
		{"existing", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			if tt.existing {
				if err := os.MkdirAll(ConfigRoot(), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(ConfigPath(), []byte("[tailscale]\nauth_key = \"env:OLD\"\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			c := &Config{Tailscale: Tailscale{AuthKey: "env:NEW"}}
			if err := c.Save(); err != nil {
				t.Fatal(err)
			}
			for path, want := range map[string]os.FileMode{ConfigRoot(): 0o700, ConfigPath(): 0o600} {
				fi, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				if got := fi.Mode().Perm(); got != want {
					t.Errorf("%s: mode %o, want %o", filepath.Base(path), got, want)
				}
			}
			got, err := LoadConfig()
			if err != nil || got.Tailscale.AuthKey != "env:NEW" {
				t.Errorf("LoadConfig = %+v, %v", got, err)
			}
			if left, _ := filepath.Glob(filepath.Join(ConfigRoot(), "*.tmp*")); len(left) != 0 {
				t.Errorf("temporary files left: %v", left)
			}
		})
	}
}
