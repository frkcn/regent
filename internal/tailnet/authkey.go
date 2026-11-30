// Package authkey finds the Tailscale auth key used to enroll environments, and streams it
// without writing it to disk or a command line.
package tailnet

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// Env vars, in order of precedence.
const (
	EnvRef  = "REGENT_TS_AUTHKEY_REF"  // 1Password secret reference, e.g. op://Vault/Item/field
	EnvFile = "REGENT_TS_AUTHKEY_FILE" // path to a file holding the key
)

// Keychain item: security add-generic-password -s regent -a tailscale-authkey -w
const (
	keychainService = "regent"
	keychainAccount = "tailscale-authkey"
)

// Source is where the key will come from.
type Source struct {
	Kind   string // "1password", "file" or "keychain"
	Detail string
}

func (s Source) String() string {
	if s.Detail == "" {
		return s.Kind
	}
	return s.Kind + " (" + s.Detail + ")"
}

// Find returns the configured source, or ok=false if there is none.
func Find(ctx context.Context) (Source, bool) {
	if ref := os.Getenv(EnvRef); ref != "" {
		return Source{Kind: "1password", Detail: ref}, true
	}
	if f := os.Getenv(EnvFile); f != "" {
		return Source{Kind: "file", Detail: f}, true
	}
	if exec.CommandContext(ctx, "security", "find-generic-password", "-s", keychainService, "-a", keychainAccount).Run() == nil {
		return Source{Kind: "keychain", Detail: keychainService + "/" + keychainAccount}, true
	}
	return Source{}, false
}

// Help explains how to configure a source.
const Help = `No Tailscale auth key is configured. Create a reusable auth key tagged tag:regent
(https://login.tailscale.com/admin/settings/keys), then do one of:

  export REGENT_TS_AUTHKEY_REF='op://Vault/Item/field'   # 1Password (set OP_ACCOUNT if you have several)
  export REGENT_TS_AUTHKEY_FILE=/path/to/key
  security add-generic-password -s regent -a tailscale-authkey -w   # macOS Keychain

Or pass --no-tailscale to create an ssh-only environment.`

// Open starts streaming the key. The caller must Close the returned reader, which waits
// for the helper process and reports its error.
func (s Source) Open(ctx context.Context) (io.ReadCloser, error) {
	switch s.Kind {
	case "file":
		return os.Open(s.Detail)
	case "1password":
		return pipe(ctx, "op", "read", "--no-newline", s.Detail)
	case "keychain":
		return pipe(ctx, "security", "find-generic-password", "-s", keychainService, "-a", keychainAccount, "-w")
	}
	return nil, fmt.Errorf("unknown auth key source %q", s.Kind)
}

type cmdReader struct {
	io.ReadCloser
	cmd    *exec.Cmd
	stderr *strings.Builder
}

func (c *cmdReader) Close() error {
	_ = c.ReadCloser.Close()
	if err := c.cmd.Wait(); err != nil {
		return fmt.Errorf("%s: %w: %s", c.cmd.Path, err, strings.TrimSpace(c.stderr.String()))
	}
	return nil
}

func pipe(ctx context.Context, name string, args ...string) (io.ReadCloser, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &cmdReader{ReadCloser: out, cmd: cmd, stderr: &stderr}, nil
}
