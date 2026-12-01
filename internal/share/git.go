package share

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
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

// EmailChoice is an address the git identity could use, and where regent found it.
type EmailChoice struct {
	Email  string
	Source string
}

// EmailChoices collects the user's likely git addresses: the current identity, this
// Mac's git config (and files it includes), and the GitHub account of gh on the Mac or
// in the shared store (public and verified addresses, and the private noreply one).
// It also returns a name, if one was found. Lookups that fail are skipped.
func EmailChoices(ctx context.Context) (name string, out []EmailChoice) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	seen := map[string]bool{}
	var mu sync.Mutex
	add := func(email, source string) {
		email = strings.TrimSpace(email)
		mu.Lock()
		defer mu.Unlock()
		if email == "" || !strings.Contains(email, "@") || seen[strings.ToLower(email)] {
			return
		}
		seen[strings.ToLower(email)] = true
		out = append(out, EmailChoice{email, source})
	}
	if n, e, ok := GitIdentity(); ok {
		name = n
		add(e, "current")
	}
	macName, macEmail := MacGitIdentity(ctx)
	if name == "" {
		name = macName
	}
	add(macEmail, "git config on this Mac")
	for _, f := range includedGitConfigs(ctx) {
		if b, err := exec.CommandContext(ctx, "git", "config", "--file", f, "user.email").Output(); err == nil {
			add(string(b), "git config: "+filepath.Base(f))
		}
	}

	// GitHub, through gh on the Mac and through the shared login (same account or not).
	var gh []EmailChoice
	var ghName string
	var wg sync.WaitGroup
	for _, dir := range []string{"", ItemDir("gh")} {
		wg.Add(1)
		go func(dir string) {
			defer wg.Done()
			n, emails := githubEmails(ctx, dir)
			mu.Lock()
			if ghName == "" {
				ghName = n
			}
			gh = append(gh, emails...)
			mu.Unlock()
		}(dir)
	}
	wg.Wait()
	if name == "" {
		name = ghName
	}
	for _, c := range gh {
		add(c.Email, c.Source)
	}
	return name, out
}

// includedGitConfigs are the files the Mac's global git config includes.
func includedGitConfigs(ctx context.Context) []string {
	b, err := exec.CommandContext(ctx, "git", "config", "--global", "--get-regexp", `^include(if\..*)?\.path$`).Output()
	if err != nil {
		return nil
	}
	home, _ := os.UserHomeDir()
	var files []string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		_, p, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		p = strings.TrimSpace(p)
		if strings.HasPrefix(p, "~/") {
			p = filepath.Join(home, p[2:])
		} else if !filepath.IsAbs(p) {
			p = filepath.Join(home, p)
		}
		files = append(files, p)
	}
	return files
}

// githubEmails asks GitHub, through gh with config dir dir ("" for gh's own), for the
// account's addresses. The full list needs the "user" scope; without it, the public
// address and the noreply one remain.
func githubEmails(ctx context.Context, dir string) (name string, out []EmailChoice) {
	if dir != "" {
		if _, err := os.Stat(filepath.Join(dir, "hosts.yml")); err != nil {
			return "", nil
		}
	}
	ghAPI := func(path string, v any) error {
		cmd := exec.CommandContext(ctx, "gh", "api", path)
		if dir != "" {
			cmd.Env = append(os.Environ(), "GH_CONFIG_DIR="+dir)
		}
		b, err := cmd.Output()
		if err != nil {
			return err
		}
		return json.Unmarshal(b, v)
	}
	var user struct {
		Login, Name, Email string
		ID                 int64
	}
	if err := ghAPI("user", &user); err != nil || user.Login == "" {
		return "", nil
	}
	src := "GitHub " + user.Login
	out = append(out, EmailChoice{user.Email, src})
	var emails []struct {
		Email    string
		Verified bool
		Primary  bool
	}
	if ghAPI("user/emails", &emails) == nil {
		for _, e := range emails {
			if e.Verified {
				out = append(out, EmailChoice{e.Email, src})
			}
		}
	}
	out = append(out, EmailChoice{fmt.Sprintf("%d+%s@users.noreply.github.com", user.ID, user.Login), src + ", private address"})
	return user.Name, out
}
