package share

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestGuest(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", "/data")
	env, vols := Guest([]string{"claude-code", "opencode", "git"})
	if want := "CLAUDE_CONFIG_DIR=/regent-shared/claude-code;GIT_CONFIG_GLOBAL=/regent-shared/git/config"; env["REGENT_SHARE_ENV"] != want {
		t.Errorf("env = %q, want %q", env["REGENT_SHARE_ENV"], want)
	}
	if want := ".config/opencode=/regent-shared/opencode/config;.local/share/opencode=/regent-shared/opencode/data"; env["REGENT_SHARE_LINKS"] != want {
		t.Errorf("links = %q, want %q", env["REGENT_SHARE_LINKS"], want)
	}
	want := []string{"/data/regent/shared/claude-code:/regent-shared/claude-code", "/data/regent/shared/opencode:/regent-shared/opencode", "/data/regent/shared/git:/regent-shared/git"}
	if !reflect.DeepEqual(vols, want) {
		t.Errorf("volumes = %v", vols)
	}
}

func TestForAndParse(t *testing.T) {
	var ids []string
	for _, it := range For([]string{"codex"}) {
		ids = append(ids, it.ID)
	}
	if want := []string{"codex", "gh"}; !reflect.DeepEqual(ids, want) {
		t.Errorf("For(codex) = %v, want %v", ids, want)
	}
	if got, err := Parse("claude, gh"); err != nil || !reflect.DeepEqual(got, []string{"claude-code", "gh"}) {
		t.Errorf("Parse = %v, %v", got, err)
	}
	if _, err := Parse("ssh-keys"); err == nil {
		t.Error("unknown item accepted")
	}
}

func TestGitIdentityAndLoginDetection(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dir)
	t.Setenv("HOME", dir)
	if err := WriteGitIdentity("Ada", "ada@example.com"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(ItemDir("git"), "config"))
	for _, want := range []string{"name = Ada", "email = ada@example.com", "gh auth git-credential"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("git config missing %q:\n%s", want, b)
		}
	}
	if fi, _ := os.Stat(Dir()); fi.Mode().Perm() != 0o700 {
		t.Errorf("store mode = %v, want 0700", fi.Mode().Perm())
	}

	if name, email, ok := GitIdentity(); !ok || name != "Ada" || email != "ada@example.com" {
		t.Errorf("GitIdentity = %q %q %v", name, email, ok)
	}
	if got := WithGit([]string{"gh", "git"}); !reflect.DeepEqual(got, []string{"gh", "git"}) {
		t.Errorf("WithGit = %v", got)
	}
	if _, err := Parse("git"); err == nil {
		t.Error("git accepted as a shared item")
	}
	if err := ForgetGitIdentity(); err != nil || GitSet() {
		t.Errorf("ForgetGitIdentity: %v, still set %v", err, GitSet())
	}
	if got := WithGit([]string{"gh", "git"}); !reflect.DeepEqual(got, []string{"gh"}) {
		t.Errorf("WithGit without an identity = %v", got)
	}
	gh, _ := Lookup("gh")
	if in, known := gh.IsLoggedIn(); in || !known {
		t.Error("gh reported logged in with an empty store")
	}
}
