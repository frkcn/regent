// Package secret reads values kept outside regent's config, by reference: from 1Password,
// the macOS Keychain, a file or an environment variable. Regent saves references, never
// the secrets themselves.
package secret

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Read resolves a secret reference:
//
//	op://Vault/Item/field        1Password (opAccount, unless OP_ACCOUNT is set)
//	keychain:SERVICE/ACCOUNT     macOS Keychain generic password
//	file:/path/to/file           a file's contents
//	env:NAME                     an environment variable
//
// Anything else is an error: a literal secret would sit in config.toml and show in
// regent secret ls. opAccount picks the 1Password account when the app has several; empty
// leaves it to 1Password.
func Read(ctx context.Context, ref, opAccount string) ([]byte, error) {
	if err := CheckRef(ref); err != nil {
		return nil, err
	}
	ref = strings.TrimSpace(ref)
	var b []byte
	var err error
	switch {
	case strings.HasPrefix(ref, "op://"):
		args := []string{"read", "--no-newline", ref}
		if opAccount != "" && os.Getenv("OP_ACCOUNT") == "" {
			args = append(args, "--account", opAccount)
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
