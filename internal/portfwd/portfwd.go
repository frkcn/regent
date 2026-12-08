// Package portfwd forwards an environment's listening ports to the same ports on this
// Mac's localhost, as they open and close, the way Lima does: a server an agent starts in
// the environment is at http://localhost:PORT without anyone running regent forward.
//
// It only binds 127.0.0.1 on the Mac and never takes a port that's in use there: a busy
// port is skipped, and tried again later.
package portfwd

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/frkcn/regent/internal/run"
	"github.com/frkcn/regent/internal/store"
)

// Listener is a TCP socket listening in the guest.
type Listener struct {
	Addr netip.Addr
	Port int
}

// ParseProcNet reads Linux's /proc/net/tcp and /proc/net/tcp6 (any number of them,
// concatenated) and returns the listening sockets.
func ParseProcNet(text string) []Listener {
	var out []Listener
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		// sl local_address rem_address st ...; 0A is TCP_LISTEN.
		if len(f) < 4 || f[3] != "0A" {
			continue
		}
		hexAddr, hexPort, ok := strings.Cut(f[1], ":")
		if !ok {
			continue
		}
		port, err := strconv.ParseUint(hexPort, 16, 16)
		if err != nil {
			continue
		}
		addr, ok := procAddr(hexAddr)
		if !ok {
			continue
		}
		out = append(out, Listener{Addr: addr, Port: int(port)})
	}
	return out
}

// procAddr decodes an address as /proc/net/tcp* writes it: 32-bit words in host byte
// order (little-endian on arm64).
func procAddr(s string) (netip.Addr, bool) {
	b, err := hex.DecodeString(s)
	if err != nil || (len(b) != 4 && len(b) != 16) {
		return netip.Addr{}, false
	}
	for i := 0; i < len(b); i += 4 {
		b[i], b[i+1], b[i+2], b[i+3] = b[i+3], b[i+2], b[i+1], b[i]
	}
	if len(b) == 4 {
		return netip.AddrFrom4([4]byte(b)), true
	}
	return netip.AddrFrom16([16]byte(b)).Unmap(), true
}

// Target is where in the guest a forwarded connection goes for a listener: its own
// address, or the loopback one for a wildcard.
func Target(a netip.Addr) string {
	switch {
	case a.IsUnspecified() && a.Is4():
		return "127.0.0.1"
	case a.IsUnspecified():
		return "localhost" // either stack: let the guest's resolver pick
	}
	return a.String()
}

// MinPort is the lowest port forwarded: below it are the guest's system services (sshd),
// and binding them on the Mac would need root anyway.
const MinPort = 1024

// Wanted is the ports to forward: each listener's port at or above MinPort, unless skip
// says otherwise, with the guest address its connections go to.
func Wanted(ls []Listener, skip func(port int) bool) map[int]string {
	want := map[int]string{}
	for _, l := range ls {
		if l.Port < MinPort || (skip != nil && skip(l.Port)) {
			continue
		}
		t := Target(l.Addr)
		// A port open on both stacks, or on loopback and a wildcard: one forward. Loopback
		// works for any of them except a socket bound to one other address.
		if old, ok := want[l.Port]; ok && old != t {
			if old == "127.0.0.1" || old == "::1" || old == "localhost" {
				continue
			}
		}
		want[l.Port] = t
	}
	return want
}

// Session is a connection to one environment that lists its listeners and forwards
// ports from this Mac's localhost into it.
type Session interface {
	Listeners(ctx context.Context) ([]Listener, error)
	Forward(ctx context.Context, port int, target string) error
	Cancel(ctx context.Context, port int, target string) error
}

// State is what is forwarded for an environment, for regent ls and regent ports.
type State struct {
	Forwarded []int     `json:"forwarded"`
	Busy      []int     `json:"busy,omitempty"` // in use on this Mac: not forwarded
	Updated   time.Time `json:"updated"`
}

// Forwards keeps one environment's forwards in step with its listeners.
type Forwards struct {
	active map[int]string // port → guest target
	busy   map[int]bool
}

// Sync lists the guest's listeners and adds and cancels forwards to match. logf hears
// about each change.
func (f *Forwards) Sync(ctx context.Context, s Session, skip func(int) bool, logf func(string, ...any)) (State, error) {
	if f.active == nil {
		f.active, f.busy = map[int]string{}, map[int]bool{}
	}
	ls, err := s.Listeners(ctx)
	if err != nil {
		return f.state(), err
	}
	want := Wanted(ls, skip)
	for port, target := range f.active {
		if want[port] == target {
			continue
		}
		if err := s.Cancel(ctx, port, target); err != nil {
			logf("port %d: stop forwarding: %v", port, err)
		} else {
			logf("port %d: closed", port)
		}
		delete(f.active, port)
	}
	for port := range f.busy {
		if _, ok := want[port]; !ok {
			delete(f.busy, port)
		}
	}
	for _, port := range sortedKeys(want) {
		if _, ok := f.active[port]; ok {
			continue
		}
		if err := s.Forward(ctx, port, want[port]); err != nil {
			if !f.busy[port] {
				logf("port %d: not forwarded (in use on this Mac?): %v", port, err)
			}
			f.busy[port] = true
			continue
		}
		delete(f.busy, port)
		f.active[port] = want[port]
		logf("port %d: forwarded to http://localhost:%d", port, port)
	}
	return f.state(), nil
}

func (f *Forwards) state() State {
	st := State{Forwarded: sortedKeys(f.active), Updated: time.Now().UTC()}
	for p := range f.busy {
		st.Busy = append(st.Busy, p)
	}
	slices.Sort(st.Busy)
	return st
}

func sortedKeys[V any](m map[int]V) []int {
	out := make([]int, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// StatePath is where an environment's forwarding state is kept.
func StatePath(name string) string { return filepath.Join(store.Dir(name), "ports.json") }

// Save writes st for environment name.
func Save(name string, st State) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return store.WriteFile(StatePath(name), b, 0o600)
}

// Fresh is how recent a saved state must be to count: the watcher writes it every few
// seconds while it runs.
const Fresh = 30 * time.Second

// Load reads environment name's forwarding state; ok is false when there's none, or it
// is too old to be true (the watcher isn't running).
func Load(name string) (st State, ok bool) {
	b, err := os.ReadFile(StatePath(name))
	if err != nil || json.Unmarshal(b, &st) != nil || time.Since(st.Updated) > Fresh {
		return State{}, false
	}
	return st, true
}

// Clear deletes environment name's state (it stopped, or forwarding was turned off).
func Clear(name string) { _ = os.Remove(StatePath(name)) }

// SSH is a Session over an ssh control master: one connection per environment, which
// forwards are added to and taken off (ssh -O forward, -O cancel).
type SSH struct {
	R      run.Runner
	Alias  string // the environment's ssh host (regent-NAME)
	Socket string // the control socket
	// IP, when set, is the address to connect to, which the ssh Host entry may not have
	// caught up with yet (the machine was started some other way).
	IP string
}

// base is the options every command uses: the control socket, and never regent's
// ssh-proxy, which would wake a stopped environment.
func (s SSH) base(extra ...string) []string {
	args := []string{"-S", s.Socket, "-o", "BatchMode=yes", "-o", "ProxyCommand=none"}
	if s.IP != "" {
		args = append(args, "-o", "HostName="+s.IP)
	}
	return append(args, extra...)
}

// Master runs the control connection until ctx ends or it drops.
func (s SSH) Master(ctx context.Context) error {
	_ = os.Remove(s.Socket) // a socket left by a master that was killed
	args := s.base("-M", "-N", "-o", "ControlPersist=no", "-o", "ExitOnForwardFailure=no",
		"-o", "ServerAliveInterval=10", "-o", "ServerAliveCountMax=3", "-o", "ConnectTimeout=5", s.Alias)
	return s.R.Stream(ctx, run.Command("ssh", args...), func(string) {})
}

// Ready reports whether the control connection is up.
func (s SSH) Ready(ctx context.Context) bool {
	_, err := s.R.Output(ctx, run.Command("ssh", s.base("-O", "check", s.Alias)...))
	return err == nil
}

// Listeners implements Session.
func (s SSH) Listeners(ctx context.Context) ([]Listener, error) {
	// Without IPv6 there's no tcp6: that's not a failure.
	out, err := s.R.Output(ctx, run.Command("ssh", s.base(s.Alias, "cat /proc/net/tcp && { cat /proc/net/tcp6 2>/dev/null || true; }")...))
	if err != nil {
		return nil, sshError(err)
	}
	return ParseProcNet(out), nil
}

func spec(port int, target string) string {
	if strings.Contains(target, ":") {
		target = "[" + target + "]"
	}
	return fmt.Sprintf("127.0.0.1:%d:%s:%d", port, target, port)
}

// Forward implements Session.
func (s SSH) Forward(ctx context.Context, port int, target string) error {
	_, err := s.R.Output(ctx, run.Command("ssh", s.base("-O", "forward", "-L", spec(port, target), s.Alias)...))
	return sshError(err)
}

// Cancel implements Session.
func (s SSH) Cancel(ctx context.Context, port int, target string) error {
	_, err := s.R.Output(ctx, run.Command("ssh", s.base("-O", "cancel", "-L", spec(port, target), s.Alias)...))
	return sshError(err)
}

// sshError is ssh's own message ("Port forwarding failed"), without the command line.
func sshError(err error) error {
	var re *run.Error
	if !errors.As(err, &re) || re.Stderr == "" {
		return err
	}
	first, _, _ := strings.Cut(re.Stderr, "\n")
	if _, msg, ok := strings.Cut(first, ": "); ok && strings.HasPrefix(first, "mux_client") {
		first = msg
	}
	return errors.New(first)
}
