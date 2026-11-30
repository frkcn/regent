package share

import (
	"context"
	"fmt"
	"io/fs"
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

// ImportGH copies this Mac's gh login (its token, from `gh auth token`) into the store.
// The token can then be used from every environment sharing gh.
func ImportGH(ctx context.Context) (user string, err error) {
	tok, err := exec.CommandContext(ctx, "gh", "auth", "token").Output()
	if err != nil || len(strings.TrimSpace(string(tok))) == 0 {
		return "", fmt.Errorf("gh on this Mac isn't logged in (gh auth login)")
	}
	u, _ := exec.CommandContext(ctx, "gh", "api", "user", "--jq", ".login").Output()
	user = strings.TrimSpace(string(u))
	if err := Ensure([]string{"gh"}); err != nil {
		return "", err
	}
	hosts := fmt.Sprintf("github.com:\n    git_protocol: https\n    users:\n        %s:\n            oauth_token: %s\n    oauth_token: %s\n    user: %s\n", user, strings.TrimSpace(string(tok)), strings.TrimSpace(string(tok)), user)
	if err := os.WriteFile(filepath.Join(ItemDir("gh"), "hosts.yml"), []byte(hosts), 0o600); err != nil {
		return "", err
	}
	return user, os.WriteFile(filepath.Join(ItemDir("gh"), "config.yml"), []byte("version: \"1\"\ngit_protocol: https\n"), 0o600)
}

// settingsOnly lists what ImportSettings copies for each agent: settings, instructions
// and extensions, never history, caches or logins.
var settingsOnly = map[string][][2]string{
	"claude-code": {{"~/.claude/settings.json", "settings.json"}, {"~/.claude/CLAUDE.md", "CLAUDE.md"}, {"~/.claude/skills", "skills"}, {"~/.claude/commands", "commands"}, {"~/.claude/agents", "agents"}},
	"codex":       {{"~/.codex/config.toml", "config.toml"}, {"~/.codex/AGENTS.md", "AGENTS.md"}},
	"opencode":    {{"~/.config/opencode", "config"}},
	"pi":          {{"~/.pi/agent/settings.json", "pi/agent/settings.json"}, {"~/.pi/agent/models.json", "pi/agent/models.json"}},
}

// CanImportSettings reports whether ImportSettings knows the item.
func CanImportSettings(id string) bool { _, ok := settingsOnly[id]; return ok }

// ImportSettings copies an agent's settings from this Mac into the store (not its login,
// history or caches). It returns the paths it copied.
func ImportSettings(id string) ([]string, error) {
	pairs, ok := settingsOnly[id]
	if !ok {
		return nil, fmt.Errorf("regent can't import %s settings", id)
	}
	if err := Ensure([]string{id}); err != nil {
		return nil, err
	}
	home, _ := os.UserHomeDir()
	var copied []string
	for _, p := range pairs {
		src := strings.Replace(p[0], "~", home, 1)
		if _, err := os.Stat(src); err != nil {
			continue
		}
		if err := copyTree(src, filepath.Join(ItemDir(id), p[1])); err != nil {
			return copied, err
		}
		copied = append(copied, p[0])
	}
	return copied, nil
}

// copyTree copies a file or directory, skipping symlinks that point outside it and
// anything larger than 50 MB (a settings import shouldn't carry caches).
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return os.MkdirAll(target, 0o700)
		case info.Mode()&fs.ModeSymlink != 0, info.Size() > 50<<20:
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		return os.WriteFile(target, b, info.Mode().Perm()|0o600)
	})
}
