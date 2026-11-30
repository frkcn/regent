package share

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// WriteGitIdentity writes the shared git config: name, email, and gh as the credential
// helper for GitHub over https (it does nothing until gh is logged in).
func WriteGitIdentity(name, email string) error {
	if err := Ensure([]string{"git"}); err != nil {
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Shared by regent: every environment that shares \"git\" uses this file.\n[user]\n\tname = %s\n\temail = %s\n[init]\n\tdefaultBranch = main\n", name, email)
	{
		b.WriteString("[credential \"https://github.com\"]\n\thelper =\n\thelper = !/usr/bin/gh auth git-credential\n[credential \"https://gist.github.com\"]\n\thelper =\n\thelper = !/usr/bin/gh auth git-credential\n")
	}
	return os.WriteFile(filepath.Join(ItemDir("git"), "config"), []byte(b.String()), 0o600)
}

// MacGitIdentity returns this Mac's global git name and email.
func MacGitIdentity(ctx context.Context) (name, email string) {
	get := func(key string) string {
		out, _ := exec.CommandContext(ctx, "git", "config", "--global", key).Output()
		return strings.TrimSpace(string(out))
	}
	return get("user.name"), get("user.email")
}
