// Package sshx manages per-environment ssh keys and config, and runs commands over ssh.
package sshx

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/frkcn/regent/internal/execx"
	"github.com/frkcn/regent/internal/state"
)

// IncludeLine is added to the top of ~/.ssh/config once.
const IncludeLine = "Include ~/.config/regent/ssh/*.conf"

func confDir() string             { return filepath.Join(state.ConfigRoot(), "ssh") }
func confPath(name string) string { return filepath.Join(confDir(), name+".conf") }

// UserConfigPath is ~/.ssh/config.
func UserConfigPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".ssh", "config")
}

// HasInclude reports whether ~/.ssh/config already includes regent's files.
func HasInclude() bool {
	b, err := os.ReadFile(UserConfigPath())
	return err == nil && strings.Contains(string(b), IncludeLine)
}

// EnsureInclude puts IncludeLine at the top of ~/.ssh/config (Include must precede Host
// blocks to apply globally). The previous file is kept as config.before-regent.
func EnsureInclude() (added bool, err error) {
	if HasInclude() {
		return false, nil
	}
	cfg := UserConfigPath()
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
	content := "# Added by regent. Must stay above any Host block.\n" + IncludeLine + "\n\n" + string(old)
	return true, os.WriteFile(cfg, []byte(content), 0o600)
}

// Keygen creates the environment's ed25519 key pair if it doesn't exist and returns the
// public key.
func Keygen(ctx context.Context, name string) (string, error) {
	key := state.KeyPath(name)
	if _, err := os.Stat(key); os.IsNotExist(err) {
		if err := os.MkdirAll(filepath.Dir(key), 0o700); err != nil {
			return "", err
		}
		if err := execx.Run(ctx, "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", state.ContainerName(name), "-f", key); err != nil {
			return "", err
		}
	}
	pub, err := os.ReadFile(key + ".pub")
	return strings.TrimSpace(string(pub)), err
}

// WriteConfig writes the Host block for an environment. Called whenever its IP may have
// changed (the container gets a new address on every start).
func WriteConfig(name, ip string) error {
	if err := os.MkdirAll(confDir(), 0o700); err != nil {
		return err
	}
	block := fmt.Sprintf(`# Managed by regent. Rewritten on every start.
Host %s
  HostName %s
  User regent
  IdentityFile %s
  IdentitiesOnly yes
  UserKnownHostsFile %s
  StrictHostKeyChecking accept-new
  ForwardAgent no
  ConnectTimeout 5
`, state.ContainerName(name), ip, state.KeyPath(name), state.KnownHostsPath(name))
	return os.WriteFile(confPath(name), []byte(block), 0o600)
}

// RemoveConfig deletes the environment's Host block.
func RemoveConfig(name string) error {
	err := os.Remove(confPath(name))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// ResetKnownHost forgets the guest host key (a recreated guest has a new one).
func ResetKnownHost(name string) { _ = os.Remove(state.KnownHostsPath(name)) }

// Exec runs a command in the environment over ssh and returns its stdout.
func Exec(ctx context.Context, name string, stdin io.Reader, command ...string) (string, error) {
	args := append([]string{"-o", "BatchMode=yes", state.ContainerName(name)}, command...)
	return execx.OutputIn(ctx, stdin, "ssh", args...)
}

// WaitReady waits until ssh into the environment works.
func WaitReady(ctx context.Context, name string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var err error
	for time.Now().Before(deadline) {
		if _, err = Exec(ctx, name, nil, "true"); err == nil {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return fmt.Errorf("ssh to %s not ready after %s: %w", state.ContainerName(name), timeout, err)
}
