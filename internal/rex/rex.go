// Package rex drives the host's `rex` CLI and the Rex server inside environments.
package rex

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/frkcn/regent/internal/execx"
	"github.com/frkcn/regent/internal/sshx"
)

// AddHost registers (or replaces) a Rex host with endpoints tried in order.
func AddHost(ctx context.Context, label string, endpoints ...string) error {
	_ = RemoveHost(ctx, label)
	return execx.Run(ctx, "rex", append([]string{"hosts", "add", label}, endpoints...)...)
}

// RemoveHost removes a Rex host; a missing host is not an error.
func RemoveHost(ctx context.Context, label string) error {
	_ = execx.Run(ctx, "rex", "hosts", "remove", label)
	return nil
}

// EnsureSession returns the ID of a session named label on the host, creating it if needed.
func EnsureSession(ctx context.Context, host, label string) (string, error) {
	out, err := execx.Output(ctx, "rex", "-S", host, "session", "ls", "--json")
	if err == nil {
		var ls struct {
			Sessions []struct {
				ID    string `json:"session_id"`
				Label string `json:"label"`
			} `json:"sessions"`
		}
		if json.Unmarshal([]byte(out), &ls) == nil {
			for _, s := range ls.Sessions {
				if s.Label == label {
					return s.ID, nil
				}
			}
		}
	}
	out, err = execx.Output(ctx, "rex", "-S", host, "new", label, "--json")
	if err != nil {
		return "", err
	}
	var created struct {
		ID string `json:"session_id"`
	}
	if err := json.Unmarshal([]byte(out), &created); err != nil {
		return "", fmt.Errorf("parsing rex new: %w", err)
	}
	return created.ID, nil
}

// GuestTailscale is the Tailscale part of `rex server status` inside an environment.
type GuestTailscale struct {
	State   string   `json:"state"`
	DNSName string   `json:"dns_name"`
	Tags    []string `json:"tags"`
	HTTPS   struct {
		State string `json:"state"`
		URL   string `json:"url"`
	} `json:"https"`
}

// GuestStatus reads the guest Rex server's Tailscale state over ssh. nil means Tailscale is off.
func GuestStatus(ctx context.Context, env string) (*GuestTailscale, error) {
	out, err := sshx.Exec(ctx, env, nil, "rex", "server", "status", "--json")
	if err != nil {
		return nil, err
	}
	var st struct {
		Tailscale *GuestTailscale `json:"tailscale"`
	}
	if err := json.Unmarshal([]byte(out), &st); err != nil {
		return nil, fmt.Errorf("parsing guest rex status: %w", err)
	}
	return st.Tailscale, nil
}

// Enrolled reports whether the guest has been enrolled (the marker the entrypoint checks).
func Enrolled(ctx context.Context, env string) bool {
	_, err := sshx.Exec(ctx, env, nil, "test", "-f", ".config/regent/tailscale-enrolled")
	return err == nil
}

// Enroll joins the guest's Rex server to the tailnet with the auth key streamed from key,
// and marks it enrolled so later boots start with --tailscale.
func Enroll(ctx context.Context, env, hostname string, tags []string, key io.Reader) error {
	args := []string{"rex", "server", "tailscale", "on", "--auth-key-file", "-", "--hostname", hostname, "--allow-tailnet-members", "--json"}
	for _, t := range tags {
		args = append(args, "--advertise-tag", t)
	}
	if _, err := sshx.Exec(ctx, env, key, args...); err != nil {
		return fmt.Errorf("tailscale enrollment failed (is the key valid, reusable and tagged %v?): %w", tags, err)
	}
	// ssh joins its arguments into one string for the remote shell, so pass a single string.
	_, err := sshx.Exec(ctx, env, nil, "mkdir -p .config/regent && touch .config/regent/tailscale-enrolled")
	return err
}

// Logout signs the guest's node out of the tailnet.
func Logout(ctx context.Context, env string) error {
	_, err := sshx.Exec(ctx, env, nil, "rex", "server", "tailscale", "logout")
	return err
}

// WaitHTTPS waits for the guest node's HTTPS certificate (the first one can take minutes).
func WaitHTTPS(ctx context.Context, env string, timeout time.Duration, progress func(string)) (*GuestTailscale, error) {
	deadline := time.Now().Add(timeout)
	last := ""
	for {
		st, err := GuestStatus(ctx, env)
		if err == nil && st != nil {
			if st.HTTPS.State == "available" && st.DNSName != "" {
				return st, nil
			}
			if st.HTTPS.State != last && progress != nil {
				progress(fmt.Sprintf("tailnet %s, https %s", st.State, st.HTTPS.State))
				last = st.HTTPS.State
			}
		}
		if time.Now().After(deadline) {
			return st, fmt.Errorf("tailnet HTTPS certificate not ready after %s", timeout)
		}
		select {
		case <-ctx.Done():
			return st, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}
