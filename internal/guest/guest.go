// Package guest does regent's work inside a running environment: tailnet enrollment,
// Rex status and agent checks. It uses the backend's exec (no ssh, no keys, no network
// wait), as the guest's "regent" user.
package guest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	"github.com/frkcn/regent/internal/vm"
)

// User is the default guest account regent and Rex run as (Linux).
const User = "regent"

const enrolledMarker = ".config/regent/tailscale-enrolled"

// Guest is one running environment.
type Guest struct {
	VM   vm.Backend
	Name string // backend machine name
	User string // guest account; default User
}

func (g Guest) user() string {
	if g.User == "" {
		return User
	}
	return g.User
}

// home is the account's home directory in the guest.
func (g Guest) home() string {
	if g.user() == User {
		return "/home/" + User
	}
	return "/Users/" + g.user()
}

func (g Guest) exec(ctx context.Context, stdin io.Reader, argv ...string) (string, error) {
	return g.VM.Exec(ctx, g.Name, g.user(), stdin, argv...)
}

// Sh runs a shell snippet in a fresh login shell with a clean environment, exactly like
// a Rex or ssh session (container exec would otherwise pass the image's ENV along and
// hide problems those sessions have).
func (g Guest) Sh(ctx context.Context, script string) (string, error) {
	return g.exec(ctx, nil, "env", "-i", "HOME="+g.home(), "USER="+g.user(), "LOGNAME="+g.user(), "TERM=dumb", "bash", "-lc", script)
}

// Tailscale is the Tailscale part of the guest Rex server's status.
type Tailscale struct {
	State   string `json:"state"`
	DNSName string `json:"dns_name"`
	AuthURL string `json:"auth_url"` // the sign-in link, while the node needs one
	HTTPS   struct {
		State string `json:"state"`
		URL   string `json:"url"`
	} `json:"https"`
}

// ParseStatus reads `rex server status --json`; nil means Tailscale is off.
func ParseStatus(out string) (*Tailscale, error) {
	var st struct {
		Tailscale *Tailscale `json:"tailscale"`
	}
	if err := json.Unmarshal([]byte(out), &st); err != nil {
		return nil, fmt.Errorf("parse rex server status: %w", err)
	}
	if st.Tailscale != nil && st.Tailscale.State == "disabled" {
		return nil, nil
	}
	return st.Tailscale, nil
}

// Status reads the guest Rex server's Tailscale state.
func (g Guest) Status(ctx context.Context) (*Tailscale, error) {
	out, err := g.exec(ctx, nil, "rex", "server", "status", "--json")
	if err != nil {
		return nil, err
	}
	return ParseStatus(out)
}

// WaitRex waits until the guest's Rex server answers (the entrypoint starts it at boot).
func (g Guest) WaitRex(ctx context.Context, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		_, err := g.exec(ctx, nil, "rex", "server", "status", "--json")
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("rex server in the guest not answering after %s: %w", timeout, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// Enrolled reports whether the guest has joined the tailnet (the marker the entrypoint
// checks to start Rex with --tailscale).
func (g Guest) Enrolled(ctx context.Context) bool {
	_, err := g.exec(ctx, nil, "test", "-f", enrolledMarker)
	return err == nil
}

// MarkEnrolled records that the guest has joined, so every later boot starts Rex with
// --tailscale.
func (g Guest) MarkEnrolled(ctx context.Context) error {
	_, err := g.exec(ctx, nil, "sh", "-c", "mkdir -p .config/regent && touch "+enrolledMarker)
	return err
}

// TailscaleOn turns on the Tailscale node of the guest's Rex server. A new node then asks
// for a sign-in (WaitSignedIn). Only the person who signs in can reach it.
func (g Guest) TailscaleOn(ctx context.Context, hostname string) error {
	_, err := g.exec(ctx, nil, "rex", "server", "tailscale", "on", "--hostname", hostname, "--json")
	return err
}

// SignInNeeded means a person has to sign in to Tailscale at URL before the guest's node
// is in the tailnet.
type SignInNeeded struct{ URL, State string }

func (e *SignInNeeded) Error() string {
	return fmt.Sprintf("not signed in to Tailscale yet (state %s): %s", e.State, e.URL)
}

// WaitSignedIn waits until the guest's node is in the tailnet. If it needs a sign-in,
// show gets the link (and again if the link changes) and the wait goes on for up to
// signIn; with a nil show, nobody can sign in, so it returns SignInNeeded at once. A node
// that neither comes up nor asks for a sign-in is an error after settle.
func (g Guest) WaitSignedIn(ctx context.Context, settle, signIn time.Duration, show func(url string)) (*Tailscale, error) {
	const askAgain = 3 * time.Second // Rex can need asking before it has a link
	deadline := time.Now().Add(settle)
	ask := time.Now().Add(askAgain)
	link, state := "", "unknown"
	for {
		st, err := g.Status(ctx)
		if err == nil && st != nil {
			state = st.State
			switch {
			case st.State == "running" && st.DNSName != "":
				return st, nil
			case st.AuthURL != "" && st.AuthURL != link:
				if !isSignInURL(st.AuthURL) {
					return nil, errors.New("the guest's sign-in link isn't a Tailscale one")
				}
				first := link == ""
				link = st.AuthURL
				if show == nil {
					return nil, &SignInNeeded{URL: link, State: state}
				}
				show(link)
				if first {
					deadline = time.Now().Add(signIn)
				}
			case st.State == "needs_login" && st.AuthURL == "" && time.Now().After(ask):
				_, _ = g.exec(ctx, nil, "rex", "server", "tailscale", "login", "--json")
				ask = time.Now().Add(askAgain)
			}
		}
		if time.Now().After(deadline) {
			if link != "" {
				return nil, &SignInNeeded{URL: link, State: state}
			}
			return nil, fmt.Errorf("tailscale didn't come up in the guest after %s (state %s)", settle, state)
		}
		select {
		case <-ctx.Done():
			if link != "" { // still what to do next
				return nil, errors.Join(ctx.Err(), &SignInNeeded{URL: link, State: state})
			}
			return nil, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// isSignInURL reports whether s is a Tailscale sign-in link. The link comes from the
// guest, where untrusted code may run, and is opened on the Mac: nothing else may pass.
func isSignInURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.Host == "login.tailscale.com" && u.User == nil
}

// RestartRex restarts the guest's Rex server (the entrypoint relaunches it within two
// seconds, now with --tailscale). Enabling Tailscale on a running server doesn't always
// bring the node online; a fresh start with the same flags as every later boot does.
func (g Guest) RestartRex(ctx context.Context) error {
	_, err := g.exec(ctx, nil, "pkill", "-u", g.user(), "-f", "rex server run")
	return err
}

// Logout signs the guest's node out of the tailnet.
func (g Guest) Logout(ctx context.Context) error {
	_, err := g.exec(ctx, nil, "rex", "server", "tailscale", "logout")
	return err
}

// ErrHTTPSTimeout means the tailnet certificate wasn't issued in time.
var ErrHTTPSTimeout = errors.New("tailnet HTTPS certificate not ready")

// WaitHTTPS waits for the node's HTTPS certificate (the first one can take minutes),
// reporting state changes through progress.
func (g Guest) WaitHTTPS(ctx context.Context, timeout time.Duration, progress func(string)) (*Tailscale, error) {
	deadline := time.Now().Add(timeout)
	last := ""
	for {
		st, err := g.Status(ctx)
		if err == nil && st != nil {
			if st.HTTPS.State == "available" && st.DNSName != "" {
				return st, nil
			}
			if s := st.State + "/" + st.HTTPS.State; s != last && progress != nil {
				progress(fmt.Sprintf("tailnet %s, https %s", st.State, st.HTTPS.State))
				last = s
			}
		}
		if time.Now().After(deadline) {
			return st, ErrHTTPSTimeout
		}
		select {
		case <-ctx.Done():
			return st, ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// Version is an agent's version command result.
type Version struct {
	ID     string
	Output string // first line of output
	OK     bool
}

// Versions runs every version command in one login shell and returns the results in
// the same order. cmds maps an ID to its command.
func (g Guest) Versions(ctx context.Context, ids []string, cmds map[string]string) ([]Version, error) {
	var b strings.Builder
	for _, id := range ids {
		// One line per agent: id, tab, exit status, tab, first line of output.
		fmt.Fprintf(&b, "o=$( (%s) 2>&1 ); s=$?; printf '%%s\t%%s\t%%s\n' %s \"$s\" \"${o%%%%$'\n'*}\"\n", cmds[id], shellQuote(id))
	}
	out, err := g.Sh(ctx, b.String())
	if err != nil {
		return nil, err
	}
	return ParseVersions(out), nil
}

// ParseVersions reads the output of the Versions script.
func ParseVersions(out string) []Version {
	var vs []Version
	for _, line := range strings.Split(out, "\n") {
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) != 3 {
			continue
		}
		vs = append(vs, Version{ID: parts[0], OK: parts[1] == "0", Output: parts[2]})
	}
	return vs
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
