package store

import (
	"os"
	"path/filepath"
	"strings"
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
				if err := os.WriteFile(ConfigPath(), []byte("[tailscale]\nauth_key = \"env:OLD\"\nop_account = \"old.1password.com\"\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			c := &Config{OPAccount: "my.1password.com"}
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
			if err != nil || got.OPAccount != "my.1password.com" {
				t.Errorf("LoadConfig = %+v, %v", got, err)
			}
			if left, _ := filepath.Glob(filepath.Join(ConfigRoot(), "*.tmp*")); len(left) != 0 {
				t.Errorf("temporary files left: %v", left)
			}
		})
	}
}

// Regent kept tailnet credentials in [tailscale] once, and the 1Password account with
// them: the account still counts, for op:// secrets, and saving drops the rest.
func TestConfigDropsOldTailnetCredentials(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := os.MkdirAll(ConfigRoot(), 0o700); err != nil {
		t.Fatal(err)
	}
	old := "[create]\nnetwork = \"tailnet\"\n\n[tailscale]\noauth_client_secret = \"op://V/I/secret\"\nauth_key = \"op://V/I/key\"\nop_account = \"my.1password.com\"\n"
	if err := os.WriteFile(ConfigPath(), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := LoadConfig()
	if err != nil || c.OPAccount != "my.1password.com" || c.Create.Network != "tailnet" {
		t.Fatalf("LoadConfig = %+v, %v", c, err)
	}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{"[tailscale]", "oauth", "auth_key"} {
		if strings.Contains(string(data), gone) {
			t.Errorf("saved config still has %q:\n%s", gone, data)
		}
	}
	if c, err = LoadConfig(); err != nil || c.OPAccount != "my.1password.com" {
		t.Errorf("after saving: OPAccount = %q, %v", c.OPAccount, err)
	}
}
