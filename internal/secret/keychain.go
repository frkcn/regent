package secret

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
)

var (
	keychainSafe = regexp.MustCompile(`^[A-Za-z0-9._:/+=-]+$`)
	// keychainValue is what security -i keeps intact inside double quotes: anything
	// printable but spaces, " and \.
	keychainValue = regexp.MustCompile(`^[!#-\[\]-~]+$`)
)

// keychainLine is the security -i command that stores secret under service and account.
func keychainLine(service, account, secret string) (string, error) {
	if !keychainValue.MatchString(secret) {
		return "", fmt.Errorf("the value has spaces, quotes or backslashes, which can't be stored this way: store it yourself and pass a reference")
	}
	for _, v := range []string{service, account} {
		if !keychainSafe.MatchString(v) {
			return "", fmt.Errorf("invalid keychain name %q", v)
		}
	}
	return fmt.Sprintf("add-generic-password -U -s %s -a %s -w \"%s\"\n", service, account, secret), nil
}

// SaveKeychain stores a secret as a macOS Keychain generic password (service, account)
// and returns its reference. The secret is passed to security(1) on stdin through its
// interactive mode, never as an argument, so it doesn't appear in the process list.
func SaveKeychain(ctx context.Context, service, account string, secret []byte) (string, error) {
	line, err := keychainLine(service, account, strings.TrimSpace(string(secret)))
	if err != nil {
		return "", err
	}
	// Run directly, not through run.Runner: its script carries the secret, and -v and
	// regent trace show what runners run.
	cmd := exec.CommandContext(ctx, "security", "-i")
	cmd.Stdin = strings.NewReader(line)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("save to keychain: %w: %s", err, strings.TrimSpace(out.String()))
	}
	if strings.Contains(strings.ToLower(out.String()), "error") {
		return "", fmt.Errorf("save to keychain: %s", strings.TrimSpace(out.String()))
	}
	return "keychain:" + service + "/" + account, nil
}
