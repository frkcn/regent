package share

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// WriteGitIdentity writes the git config every environment uses: name, email, and gh as
// the credential helper for GitHub over https (it does nothing until gh is logged in).
func WriteGitIdentity(name, email string) error {
	if err := Ensure([]string{GitID}); err != nil {
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Written by regent: every environment uses this file (regent config set git).\n[user]\n\tname = %s\n\temail = %s\n[init]\n\tdefaultBranch = main\n", name, email)
	{
		b.WriteString("[credential \"https://github.com\"]\n\thelper =\n\thelper = !/usr/bin/gh auth git-credential\n[credential \"https://gist.github.com\"]\n\thelper =\n\thelper = !/usr/bin/gh auth git-credential\n")
	}
	return os.WriteFile(gitConfig(), []byte(b.String()), 0o600)
}

func gitConfig() string { return filepath.Join(ItemDir(GitID), "config") }

// GitIdentity reads the git identity every environment uses; ok is false when it's not set.
func GitIdentity() (name, email string, ok bool) {
	data, err := os.ReadFile(gitConfig())
	if err != nil {
		return "", "", false
	}
	section := ""
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			section = strings.Trim(line, "[] ")
			continue
		}
		k, v, found := strings.Cut(line, "=")
		if !found || section != "user" {
			continue
		}
		switch strings.TrimSpace(k) {
		case "name":
			name = strings.TrimSpace(v)
		case "email":
			email = strings.TrimSpace(v)
		}
	}
	return name, email, name != "" && email != ""
}

// GitSet reports whether the git identity is set.
func GitSet() bool {
	_, _, ok := GitIdentity()
	return ok
}

// ForgetGitIdentity removes it; regent create asks again.
func ForgetGitIdentity() error {
	err := os.Remove(gitConfig())
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// MacGitIdentity returns this Mac's global git name and email.
func MacGitIdentity(ctx context.Context) (name, email string) {
	get := func(key string) string {
		out, _ := exec.CommandContext(ctx, "git", "config", "--global", key).Output()
		return strings.TrimSpace(string(out))
	}
	return get("user.name"), get("user.email")
}
