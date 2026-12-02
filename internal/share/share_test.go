package share

import (
	"os"
	"os/exec"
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
	for _, want := range []string{`name = "Ada"`, `email = "ada@example.com"`, "gh auth git-credential"} {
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

func TestGitIdentityRoundTrip(t *testing.T) {
	tests := []struct {
		name, email string
	}{
		{"Ada", "ada@example.com"},
		{"Ada # not a comment", "ada;x@example.com"},
		{`Ada "The Countess" Lovelace`, "ada@example.com"},
		{`C:\Users\ada`, "ada@example.com"},
		{"  Ada  ", "ada@example.com"}, // spaces inside quotes are kept
		{"Ada [user] = x", "ada@example.com"},
	}
	git, gitErr := exec.LookPath("git")
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("XDG_DATA_HOME", dir)
			t.Setenv("HOME", dir)
			if err := WriteGitIdentity(tt.name, tt.email); err != nil {
				t.Fatal(err)
			}
			if name, email, ok := GitIdentity(); !ok || name != tt.name || email != tt.email {
				t.Errorf("GitIdentity() = %q, %q, %v", name, email, ok)
			}
			if gitErr != nil {
				return
			}
			// git itself must read the same values, and nothing else from them.
			for key, want := range map[string]string{"user.name": tt.name, "user.email": tt.email} {
				out, err := exec.Command(git, "config", "--file", gitConfig(), "--get-all", key).Output()
				if err != nil || string(out) != want+"\n" {
					t.Errorf("git config %s = %q, %v; want %q", key, out, err, want)
				}
			}
			out, err := exec.Command(git, "config", "--file", gitConfig(), "--get-regexp", "^user\\.").Output()
			if n := strings.Count(string(out), "\n"); err != nil || n != 2 {
				t.Errorf("user keys:\n%s(%v), want only name and email", out, err)
			}
		})
	}
}

func TestGitIdentityRefusesControlCharacters(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dir)
	t.Setenv("HOME", dir)
	for _, tt := range []struct{ name, email string }{
		{"Ada\n[core]\n\tsshCommand = touch /tmp/x", "ada@example.com"},
		{"Ada", "ada@example.com\r\n[alias]"},
		{"Ada\x00", "ada@example.com"},
		{"Ada\t", "ada@example.com"},
		{"", "ada@example.com"},
		{"Ada", " "},
	} {
		if err := WriteGitIdentity(tt.name, tt.email); err == nil {
			t.Errorf("WriteGitIdentity(%q, %q) = nil, want an error", tt.name, tt.email)
		}
	}
	if GitSet() {
		t.Error("a refused identity was written")
	}
}

func TestParseGitValue(t *testing.T) {
	for in, want := range map[string]string{
		"Ada Lovelace":        "Ada Lovelace", // written unquoted by older regent
		"Ada   # comment":     "Ada",
		"ada@example.com ; x": "ada@example.com",
		`"Ada # kept"`:        "Ada # kept",
		`"  Ada  "  `:         "  Ada  ",
		`"say \"hi\" \\ bye"`: `say "hi" \ bye`,
	} {
		if got := parseGitValue(in); got != want {
			t.Errorf("parseGitValue(%q) = %q, want %q", in, got, want)
		}
	}
}
