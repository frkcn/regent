// Package sshconf manages per-environment ssh keys and Host entries, which Rex and people
// use to reach an environment. Regent itself provisions guests over vm exec, not ssh.
package sshconf

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/frkcn/regent/internal/run"
	"github.com/frkcn/regent/internal/store"
)

// Files holds the paths sshconf works with. The zero value uses the user's real
// locations; tests point it at a temporary directory.
type Files struct {
	UserConfig string // ~/.ssh/config
	Dir        string // ~/.config/regent/ssh
}

func (f Files) userConfig() string {
	if f.UserConfig != "" {
		return f.UserConfig
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".ssh", "config")
}

func (f Files) dir() string {
	if f.Dir != "" {
		return f.Dir
	}
	return filepath.Join(store.ConfigRoot(), "ssh")
}

func (f Files) entry(name string) string { return filepath.Join(f.dir(), name+".conf") }

// IncludeLine is the line added to the top of ~/.ssh/config once: it includes the entries
// wherever they are (XDG_CONFIG_HOME moves them), as ~/... when under the home.
func (f Files) IncludeLine() string {
	p := filepath.Join(f.dir(), "*.conf")
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(p, home+"/") {
		p = "~/" + strings.TrimPrefix(p, home+"/")
	}
	if strings.ContainsAny(p, " \t\"") {
		p = `"` + p + `"`
	}
	return "Include " + p
}

// HasInclude reports whether ~/.ssh/config already includes regent's files.
func (f Files) HasInclude() bool {
	b, err := os.ReadFile(f.userConfig())
	return err == nil && strings.Contains(string(b), f.IncludeLine())
}

// EnsureInclude puts IncludeLine at the top of ~/.ssh/config (Include must precede Host
// blocks to apply globally). The previous file is kept as config.before-regent.
func (f Files) EnsureInclude() (added bool, err error) {
	if f.HasInclude() {
		return false, nil
	}
	cfg := f.userConfig()
	if err := os.MkdirAll(filepath.Dir(cfg), 0o700); err != nil {
		return false, err
	}
	old, err := os.ReadFile(cfg)
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	if len(old) > 0 {
		if err := os.WriteFile(cfg+".before-regent", old, 0o600); err != nil {
			return false, err
		}
	}
	content := "# Added by regent. Must stay above any Host block.\n" + f.IncludeLine() + "\n\n" + string(old)
	return true, os.WriteFile(cfg, []byte(content), 0o600)
}

// Entry is the Host block for a Linux environment (user regent).
func Entry(alias, ip, key, knownHosts string) string {
	return EntryFor(alias, ip, "regent", key, knownHosts)
}

// ProxyFor is the ProxyCommand that wakes a stopped environment on connect and reaches its
// current address (set by regent; empty: none).
var ProxyFor func(name string) string

// EntryFor is the Host block for an environment whose guest account is user.
func EntryFor(alias, ip, user, key, knownHosts string) string {
	return fmt.Sprintf(`# Managed by regent. Rewritten on every start.
Host %s
  HostName %s
  User %s
  IdentityFile %s
  IdentitiesOnly yes
  UserKnownHostsFile %s
  HostKeyAlias %s
  StrictHostKeyChecking accept-new
  ForwardAgent no
  ConnectTimeout 90
`, alias, ip, user, key, knownHosts, alias)
}

// Write writes the Host block for an environment. Called whenever its IP may have changed
// (a machine gets a new address on every start).
func (f Files) Write(env *store.Env, ip string) error {
	if err := os.MkdirAll(f.dir(), 0o700); err != nil {
		return err
	}
	entry := EntryFor(env.ContainerName(), ip, env.GuestUser(), store.KeyPath(env.Name), store.KnownHostsPath(env.Name))
	if ProxyFor != nil {
		if pc := ProxyFor(env.Name); pc != "" {
			entry += "  ProxyCommand " + pc + "\n"
		}
	}
	return os.WriteFile(f.entry(env.Name), []byte(entry), 0o600)
}

// Remove deletes an environment's Host block.
func (f Files) Remove(name string) error {
	err := os.Remove(f.entry(name))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// Keygen creates the environment's ed25519 key pair if needed and returns the public key.
func Keygen(ctx context.Context, r run.Runner, name string) (string, error) {
	key := store.KeyPath(name)
	if _, err := os.Stat(key); os.IsNotExist(err) {
		if err := os.MkdirAll(filepath.Dir(key), 0o700); err != nil {
			return "", err
		}
		if _, err := r.Output(ctx, run.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", store.ContainerName(name), "-f", key)); err != nil {
			return "", err
		}
	}
	pub, err := os.ReadFile(key + ".pub")
	return strings.TrimSpace(string(pub)), err
}

// Manager bundles the ssh operations an environment needs, for use through an interface.
type Manager struct {
	Files
	R run.Runner
}

// Keygen creates the environment's key pair if needed and returns the public key.
func (m Manager) Keygen(ctx context.Context, name string) (string, error) {
	return Keygen(ctx, m.R, name)
}

// WaitReady waits until ssh to alias works.
func (m Manager) WaitReady(ctx context.Context, alias string, timeout time.Duration) error {
	return WaitReady(ctx, m.R, alias, timeout)
}

// ForgetHostKey drops the guest's host key (a recreated guest has a new one).
func ForgetHostKey(name string) { _ = os.Remove(store.KnownHostsPath(name)) }

// ForgetHostKey drops the guest's host key (a recreated guest has a new one).
func (Manager) ForgetHostKey(name string) { ForgetHostKey(name) }

// WaitReady waits until ssh to alias works. It goes straight to the entry's address, not
// through regent ssh-proxy: regent has just written it, and the proxy's own startup would
// eat the short timeout.
func WaitReady(ctx context.Context, r run.Runner, alias string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var err error
	for {
		if _, err = r.Output(ctx, run.Command("ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=2", "-o", "ProxyCommand=none", alias, "true")); err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("ssh %s not ready after %s: %w", alias, timeout, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}
