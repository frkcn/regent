package tailnet

import (
	"bytes"
	"context"
	"encoding/json"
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

// OPItem is a 1Password item, without secret values.
type OPItem struct {
	ID, Title, Vault, Account string
}

// OPItems lists 1Password items whose title contains filter (case-insensitive) in every
// account the CLI can reach.
func OPItems(ctx context.Context, filter string) ([]OPItem, error) {
	accts, err := opAccounts(ctx)
	if err != nil {
		return nil, err
	}
	var out []OPItem
	for _, a := range accts {
		b, err := output(ctx, "op", "item", "list", "--account", a, "--format", "json")
		if err != nil {
			continue
		}
		var items []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
			Vault struct {
				Name string `json:"name"`
			} `json:"vault"`
		}
		if err := jsonUnmarshal(b, &items); err != nil {
			continue
		}
		for _, it := range items {
			if filter == "" || strings.Contains(strings.ToLower(it.Title), strings.ToLower(filter)) {
				out = append(out, OPItem{ID: it.ID, Title: it.Title, Vault: it.Vault.Name, Account: a})
			}
		}
	}
	return out, nil
}

// OPFields returns an item's field labels with a hint of what each holds (a Tailscale
// key type, or just a length), so a person can tell them apart without seeing a secret.
func OPFields(ctx context.Context, it OPItem) ([][2]string, error) {
	b, err := output(ctx, "op", "item", "get", it.ID, "--account", it.Account, "--format", "json")
	if err != nil {
		return nil, err
	}
	var item struct {
		Fields []struct {
			Label string `json:"label"`
			Value string `json:"value"`
		} `json:"fields"`
	}
	if err := jsonUnmarshal(b, &item); err != nil {
		return nil, err
	}
	var out [][2]string
	for _, f := range item.Fields {
		if f.Value == "" || f.Label == "notesPlain" {
			continue
		}
		out = append(out, [2]string{f.Label, hintOf(f.Value)})
	}
	return out, nil
}

func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }

func opAccounts(ctx context.Context) ([]string, error) {
	b, err := output(ctx, "op", "account", "list", "--format", "json")
	if err != nil {
		return nil, err
	}
	var accts []struct {
		URL string `json:"url"`
	}
	if err := jsonUnmarshal(b, &accts); err != nil {
		return nil, err
	}
	var out []string
	for _, a := range accts {
		out = append(out, a.URL)
	}
	return out, nil
}

// hintOf describes a value without revealing it: the Tailscale key type for tskey-*
// values, otherwise only its length.
func hintOf(v string) string {
	if strings.HasPrefix(v, "tskey-") {
		parts := strings.SplitN(v, "-", 3)
		if len(parts) == 3 {
			return "tskey-" + parts[1] + "-…"
		}
	}
	return fmt.Sprintf("%d characters", len(v))
}
