package tailnet

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// ReadSecret resolves a secret reference:
//
//	op://Vault/Item/field        1Password (set OP_ACCOUNT if you have several accounts)
//	keychain:SERVICE/ACCOUNT     macOS Keychain generic password
//	file:/path/to/file           a file's contents
//	env:NAME                     an environment variable
//
// Anything else is an error: a literal secret would sit in config.toml and show in
// regent config. ReadValue reads values that may be literal.
func ReadSecret(ctx context.Context, ref string) ([]byte, error) {
	if err := CheckRef(ref); err != nil {
		return nil, err
	}
	return read(ctx, strings.TrimSpace(ref))
}

// ReadValue reads a value that isn't secret (an OAuth client ID): a secret reference is
// resolved, anything else is returned as is.
func ReadValue(ctx context.Context, s string) ([]byte, error) {
	if !IsRef(strings.TrimSpace(s)) {
		if b := bytes.TrimSpace([]byte(s)); len(b) > 0 {
			return b, nil
		}
		return nil, errors.New("the value is empty")
	}
	return read(ctx, strings.TrimSpace(s))
}

func read(ctx context.Context, ref string) ([]byte, error) {
	var b []byte
	var err error
	switch {
	case strings.HasPrefix(ref, "op://"):
		args := []string{"read", "--no-newline", ref}
		if acct := OPAccount; acct != "" && os.Getenv("OP_ACCOUNT") == "" {
			args = append(args, "--account", acct)
		}
		b, err = output(ctx, "op", args...)
	case strings.HasPrefix(ref, "keychain:"):
		service, account, ok := strings.Cut(strings.TrimPrefix(ref, "keychain:"), "/")
		if !ok {
			return nil, fmt.Errorf("keychain reference %q: want keychain:SERVICE/ACCOUNT", ref)
		}
		b, err = output(ctx, "security", "find-generic-password", "-s", service, "-a", account, "-w")
	case strings.HasPrefix(ref, "file:"):
		b, err = os.ReadFile(strings.TrimPrefix(ref, "file:"))
	case strings.HasPrefix(ref, "env:"):
		b = []byte(os.Getenv(strings.TrimPrefix(ref, "env:")))
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", Redact(ref), err)
	}
	b = bytes.TrimSpace(b)
	if len(b) == 0 {
		return nil, fmt.Errorf("%s is empty (was the password manager locked, or the prompt dismissed?)", Redact(ref))
	}
	return b, nil
}

// OPAccount is the 1Password account for op:// references when OP_ACCOUNT isn't set
// (needed when the 1Password app has several accounts).
var OPAccount string

// IsRef reports whether s is a secret reference rather than a literal value.
func IsRef(s string) bool {
	for _, p := range []string{"op://", "keychain:", "file:", "env:"} {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// CheckRef returns an error unless s (spaces around it aside) is a secret reference. The
// error never contains s, which may be the secret itself.
func CheckRef(s string) error {
	if !IsRef(strings.TrimSpace(s)) {
		return errors.New("not a secret reference: use op://Vault/Item/field, keychain:SERVICE/ACCOUNT, file:PATH or env:NAME, never the secret itself")
	}
	return nil
}

// Redact names a reference for printing, without ever printing a literal secret.
func Redact(ref string) string {
	if IsRef(ref) {
		return ref
	}
	return "a literal value"
}

func output(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}
