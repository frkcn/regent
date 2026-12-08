package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/frkcn/regent/internal/env"
	"github.com/frkcn/regent/internal/portfwd"
	"github.com/frkcn/regent/internal/store"
	"github.com/frkcn/regent/internal/ui"
)

const portsLabel = "dev.regent.ports"

func portsDir() string { return filepath.Join(store.StateRoot(), "_ports") }

// parsePorts reads a ports setting: auto, or off (stored as "").
func parsePorts(s string) (string, error) {
	switch s {
	case "auto":
		return "auto", nil
	case "off", "":
		return "", nil
	}
	return "", &ui.Problem{What: fmt.Sprintf("Unknown ports setting %q", s), Fix: "auto (forward its ports to this Mac as they open) or off"}
}

// portsFor is a new environment's ports setting: the flag, or else the saved default. A
// macOS environment can't have it; asking for it outright is an error.
func portsFor(flag string, given bool, profileBackend string) (string, error) {
	v := flag
	if !given {
		cfg, err := store.LoadConfig()
		if err != nil {
			return "", err
		}
		v = cfg.Create.Ports
	}
	p, err := parsePorts(v)
	if err != nil {
		return "", err
	}
	if p == "auto" && profileBackend == "tart" {
		if given {
			return "", &ui.Problem{What: "Automatic port forwarding is for Linux environments", Fix: "regent forward NAME PORT for a macOS one"}
		}
		return "", nil // the default is about Linux environments
	}
	return p, nil
}

// ensurePortsService runs the port watcher (a launchd agent) while an environment
// forwards its ports, and removes it when none does.
func ensurePortsService() error {
	envs, _ := store.List()
	for _, e := range envs {
		if e.Ports == "auto" {
			return ensureAgent(portsLabel, []string{"ports", "serve"}, filepath.Join(portsDir(), "ports.log"))
		}
	}
	return removeAgent(portsLabel)
}

// skipPorts is the guest ports regent itself uses in e, which aren't the user's servers.
func skipPorts(e *store.Env) func(int) bool {
	return func(p int) bool {
		// The desktop's Screen Relay and Chromium's DevTools port.
		return e.Desktop && (p == 8080 || p == 9222)
	}
}

// portSession is the watcher's connection to one environment.
type portSession struct {
	ssh    portfwd.SSH
	fw     portfwd.Forwards
	ip     string
	cancel context.CancelFunc
	done   chan struct{}
}

func (s *portSession) alive() bool {
	select {
	case <-s.done:
		return false
	default:
		return true
	}
}

func (s *portSession) stop() {
	s.cancel()
	<-s.done
	_ = os.Remove(s.ssh.Socket)
}

// portsTick is how often the watcher looks for new listeners.
const portsTick = 2 * time.Second

// portsCallTimeout bounds each look at one environment.
const portsCallTimeout = 10 * time.Second

// servePorts forwards the listening ports of every running environment with ports auto
// to this Mac, over one ssh control connection each, until ctx ends.
func (a *app) servePorts(ctx context.Context) error {
	if err := os.MkdirAll(portsDir(), 0o700); err != nil {
		return err
	}
	lg := log.New(os.Stdout, "", log.LstdFlags)
	lg.Printf("forwarding the ports of environments with ports auto")
	sessions := map[string]*portSession{}
	defer func() {
		for name, s := range sessions {
			s.stop()
			portfwd.Clear(name)
		}
	}()
	for {
		envs, _ := store.List()
		live := map[string]bool{}
		for _, e := range envs {
			if e.Ports != "auto" || e.Backend == "tart" {
				continue
			}
			ictx, cancel := context.WithTimeout(ctx, portsCallTimeout)
			info, ok, _ := a.backendFor(e).Inspect(ictx, e.ContainerName())
			cancel()
			if !ok || info.State != "running" || info.IP == "" {
				continue
			}
			live[e.Name] = true
			s := sessions[e.Name]
			if s != nil && (s.ip != info.IP || !s.alive()) {
				lg.Printf("%s: reconnecting", e.Name)
				s.stop()
				s = nil
				// Until it's connected again, nothing is forwarded.
				delete(sessions, e.Name)
				portfwd.Clear(e.Name)
			}
			if s == nil {
				if s = startSession(ctx, e, info.IP); s == nil {
					lg.Printf("%s: can't connect yet", e.Name)
					continue
				}
				sessions[e.Name] = s
			}
			name := e.Name
			// Bounded, so one environment that stalls doesn't hold up the others.
			sctx, cancel := context.WithTimeout(ctx, portsCallTimeout)
			st, err := s.fw.Sync(sctx, s.ssh, skipPorts(e), func(f string, args ...any) { lg.Printf(name+": "+f, args...) })
			cancel()
			if err != nil {
				lg.Printf("%s: %s", e.Name, firstLine(err.Error()))
				continue
			}
			if err := portfwd.Save(e.Name, st); err != nil {
				lg.Printf("%s: %v", e.Name, err)
			}
		}
		for name, s := range sessions {
			if !live[name] {
				s.stop()
				delete(sessions, name)
				portfwd.Clear(name)
				lg.Printf("%s: stopped forwarding", name)
			}
		}
		select {
		case <-ctx.Done():
			return nil // launchd stopping or restarting it
		case <-time.After(portsTick):
		}
	}
}

// portsSocket is the control socket for environment name: a short name, since ssh binds
// a temporary name about 17 characters longer and macOS limits socket paths to 104 bytes.
func portsSocket(name string) string {
	sum := sha256.Sum256([]byte(name))
	return filepath.Join(portsDir(), hex.EncodeToString(sum[:6])+".sock")
}

// startSession opens the control connection to e, or returns nil when it isn't up within
// a few seconds (the watcher tries again on its next look).
func startSession(ctx context.Context, e *store.Env, ip string) *portSession {
	sctx, cancel := context.WithCancel(ctx)
	s := &portSession{
		ssh:    portfwd.SSH{R: sys, Alias: e.ContainerName(), Socket: portsSocket(e.Name), IP: ip},
		ip:     ip,
		cancel: cancel,
		done:   make(chan struct{}),
	}
	go func() {
		defer close(s.done)
		_ = s.ssh.Master(sctx)
	}()
	for i := 0; i < 50; i++ {
		rctx, rcancel := context.WithTimeout(sctx, 2*time.Second)
		ready := s.ssh.Ready(rctx)
		rcancel()
		if ready {
			return s
		}
		if !s.alive() {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(100 * time.Millisecond):
		}
		if ctx.Err() != nil {
			break
		}
	}
	s.stop()
	return nil
}

func (a *app) portsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "ports NAME [auto|off]",
		Short: "Show or set whether an environment's ports are forwarded to this Mac as they open",
		Long: "With ports auto, a server that starts listening in the environment (on any port from\n" +
			"1024) is at http://localhost:PORT on this Mac within a couple of seconds, and goes away\n" +
			"when it stops. Only this Mac's localhost; a port this Mac already uses is skipped.\n" +
			"Linux environments only (regent forward works for any).",
		Example: "  regent ports dev auto\n  regent ports dev\n  regent create api --ports auto\n  regent config set ports auto",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) < 1 || len(args) > 2 {
				return &ui.Problem{What: "regent ports takes a name, and optionally auto or off", Fix: "regent ports NAME (show), regent ports NAME auto, or regent ports NAME off"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := store.Load(args[0])
			if errors.Is(err, store.ErrNotFound) {
				return &env.Error{Op: "ports", Env: args[0], Kind: env.NotFound}
			} else if err != nil {
				return err
			}
			t := ui.Stdout
			if len(args) == 2 {
				p, err := parsePorts(args[1])
				if err != nil {
					return err
				}
				if p == "auto" && e.Backend == "tart" {
					return &ui.Problem{What: "Automatic port forwarding is for Linux environments", Fix: "regent forward " + e.Name + " PORT"}
				}
				if err := setEnvPorts(cmd.Context(), e.Name, p); err != nil {
					return err
				}
				e.Ports = p
				if err := ensurePortsService(); err != nil {
					return err
				}
				fmt.Print(t.Paint(ui.Success, t.G(ui.GDone)) + " ")
			}
			if e.Ports != "auto" {
				fmt.Printf("%s: ports off %s\n", e.Name, t.Dim("(regent ports "+e.Name+" auto, or regent forward "+e.Name+" PORT)"))
				return nil
			}
			fmt.Printf("%s: ports auto\n", e.Name)
			if len(args) == 2 {
				return nil // the watcher picks it up within seconds
			}
			st, ok := portfwd.Load(e.Name)
			switch {
			case !ok && liveState(e) != "running":
				fmt.Println(t.Dim("  not running"))
			case !ok:
				fmt.Println(t.Dim("  waiting for the port watcher (" + filepath.Join(portsDir(), "ports.log") + ")"))
			case len(st.Forwarded) == 0 && len(st.Busy) == 0:
				fmt.Println(t.Dim("  nothing listening yet"))
			}
			for _, p := range st.Forwarded {
				fmt.Printf("  http://localhost:%d\n", p)
			}
			for _, p := range st.Busy {
				fmt.Printf("  %d %s\n", p, t.Dim("in use on this Mac: not forwarded (regent forward "+e.Name+" "+fmt.Sprint(p)+":OTHER_PORT)"))
			}
			return nil
		},
	}
	cmd.AddCommand(&cobra.Command{
		Use:    "serve",
		Short:  "Run the port watcher (launchd runs it)",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE:   func(cmd *cobra.Command, args []string) error { return a.servePorts(cmd.Context()) },
	})
	return cmd
}

// setEnvPorts saves an environment's ports setting under its lock.
func setEnvPorts(ctx context.Context, name, ports string) error {
	release, err := store.Lock(ctx, name)
	if err != nil {
		return err
	}
	defer release()
	e, err := store.Load(name)
	if err != nil {
		return err
	}
	e.Ports = ports
	if ports == "" {
		portfwd.Clear(name)
	}
	return e.Save()
}
