package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/frkcn/regent/internal/env"
	"github.com/frkcn/regent/internal/guest"
	"github.com/frkcn/regent/internal/progress"
	"github.com/frkcn/regent/internal/sshconf"
	"github.com/frkcn/regent/internal/store"
	"github.com/frkcn/regent/internal/ui"
	"github.com/frkcn/regent/internal/vm"
)

func init() {
	// Every environment's ssh entry goes through regent ssh-proxy, which wakes a stopped
	// environment and always reaches its current address.
	sshconf.ProxyFor = func(name string) string {
		self, err := selfPath()
		if err != nil {
			return ""
		}
		return fmt.Sprintf("%q ssh-proxy %s", self, name)
	}
}

func (a *app) backendFor(e *store.Env) vm.Backend {
	d := a.deps()
	if e.Backend == "tart" && d.Mac != nil {
		return d.Mac
	}
	return d.VM
}

// sshProxyCmd is the ssh ProxyCommand: start the environment if it's stopped, then
// connect stdin and stdout to its sshd.
func (a *app) sshProxyCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "ssh-proxy NAME",
		Short:  "ssh ProxyCommand: wake an environment and connect to it",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			e, err := store.Load(args[0])
			if err != nil {
				return err
			}
			b := a.backendFor(e)
			info, ok, _ := b.Inspect(ctx, e.ContainerName())
			if !ok {
				return fmt.Errorf("%s has no machine", e.Name)
			}
			if info.State != "running" {
				// One waker at a time; the others wait for it.
				if lock, err := os.OpenFile(filepath.Join(store.Dir(e.Name), "wake.lock"), os.O_CREATE|os.O_RDWR, 0o600); err == nil {
					defer lock.Close()
					_ = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX)
				}
				if info, _, _ = b.Inspect(ctx, e.ContainerName()); info.State != "running" {
					fmt.Fprintf(os.Stderr, "regent: waking %s…\n", e.Name)
					if _, err := env.Wake(ctx, a.deps(), e.Name); err != nil {
						if !env.Runs(err) {
							return err
						}
						// The machine runs: connect, and say what failed in it, or that it isn't in the
						// tailnet (its sign-in expired).
						fmt.Fprintf(os.Stderr, "regent: %s: %s\n", e.Name, failure(err))
					}
					info, _, _ = b.Inspect(ctx, e.ContainerName())
				}
			}
			for i := 0; i < 120 && info.IP == ""; i++ {
				if info, _, _ = b.Inspect(ctx, e.ContainerName()); info.IP == "" {
					time.Sleep(500 * time.Millisecond)
				}
			}
			if info.IP == "" {
				return fmt.Errorf("%s has no address", e.Name)
			}
			// The connection is Apple's nc's, not regent's own. macOS's Local Network privacy
			// lets an app reach the VM network only once it's allowed, and the programs an app
			// starts count as that app: run from an app that hasn't asked (Claude's desktop app,
			// say), regent's own connection gets "no route to host". Apple's tools are exempt,
			// which is why ssh itself always worked.
			addr := []string{info.IP, "22"}
			for i := 0; ; i++ {
				if exec.CommandContext(ctx, "/usr/bin/nc", append([]string{"-z", "-G", "2"}, addr...)...).Run() == nil {
					break
				}
				if i == 120 {
					return fmt.Errorf("%s: nothing answers on %s port 22", e.Name, info.IP)
				}
				time.Sleep(500 * time.Millisecond)
			}
			return syscall.Exec("/usr/bin/nc", append([]string{"nc"}, addr...), os.Environ())
		},
	}
}

// activity is what an environment shows of use: Rex apps attached, programs reporting
// they're working (Claude Code does), terminal ssh sessions, and CPU load.
type activity struct {
	Clients int
	Busy    []string
	SSH     int
	Load    float64
}

func (x activity) active() (bool, string) {
	switch {
	case x.Clients > 0:
		return true, fmt.Sprintf("%d Rex app(s) attached", x.Clients)
	case len(x.Busy) > 0:
		return true, strings.Join(x.Busy, ", ") + " working"
	case x.SSH > 0:
		return true, "an ssh session"
	case x.Load > 0.5:
		return true, fmt.Sprintf("load %.1f", x.Load)
	}
	return false, ""
}

const sep = "@@regent@@"

// probe asks a running environment what's using it.
func probe(ctx context.Context, g guest.Guest) (activity, error) {
	var x activity
	out, err := g.Sh(ctx, "rex client ls --json; echo "+sep+"; rex block ls --json; echo "+sep+
		"; (pgrep -fl 'sshd.*@(pts|tty)' || true) | wc -l; echo "+sep+"; cat /proc/loadavg 2>/dev/null || sysctl -n vm.loadavg")
	if err != nil {
		return x, err
	}
	parts := strings.Split(out, sep)
	if len(parts) != 4 {
		return x, fmt.Errorf("unexpected probe output")
	}
	var clients struct {
		Clients []struct {
			Info struct {
				Kind string `json:"kind"`
			} `json:"info"`
		} `json:"clients"`
	}
	if err := json.Unmarshal([]byte(parts[0]), &clients); err != nil {
		return x, err
	}
	for _, c := range clients.Clients {
		if c.Info.Kind != "cli" {
			x.Clients++
		}
	}
	var blocks struct {
		Blocks []struct {
			ID      string `json:"block_id"`
			Creator string `json:"creator_name"`
			Label   string `json:"label"`
		} `json:"blocks"`
	}
	_ = json.Unmarshal([]byte(parts[1]), &blocks)
	var calls, labels []string
	for _, b := range blocks.Blocks {
		if b.Creator == "com.superlogical.terminal" {
			calls = append(calls, "rex block call -b "+b.ID+" program_status 2>/dev/null")
			labels = append(labels, b.Label)
		}
	}
	if len(calls) > 0 {
		st, _ := g.Sh(ctx, strings.Join(calls, "; echo "+sep+"; "))
		for i, s := range strings.Split(st, sep) {
			var r struct {
				Records []map[string]any `json:"records"`
			}
			if json.Unmarshal([]byte(s), &r) != nil {
				continue
			}
			for _, rec := range r.Records {
				if state, _ := rec["state"].(string); state == "working" || state == "blocked" {
					app, _ := rec["app"].(string)
					if app == "" && i < len(labels) {
						app = labels[i]
					}
					x.Busy = append(x.Busy, app)
				}
			}
		}
	}
	x.SSH, _ = strconv.Atoi(strings.TrimSpace(parts[2]))
	if load := strings.Fields(strings.Trim(strings.TrimSpace(parts[3]), "{} ")); len(load) > 0 {
		x.Load, _ = strconv.ParseFloat(load[0], 64)
	}
	return x, nil
}

func idleDir() string { return filepath.Join(store.StateRoot(), "_idle") }

// serveIdle checks every minute and stops environments idle longer than their idle stop.
func (a *app) serveIdle(ctx context.Context) error {
	if err := os.MkdirAll(idleDir(), 0o700); err != nil {
		return err
	}
	lg := log.New(os.Stdout, "", log.LstdFlags)
	lg.Printf("watching environments with an idle stop")
	last := map[string]time.Time{}
	why := map[string]string{}
	for {
		envs, _ := store.List()
		watched := map[string]bool{}
		for _, e := range envs {
			limit, err := time.ParseDuration(e.IdleStop)
			if err != nil || limit <= 0 {
				continue
			}
			b := a.backendFor(e)
			info, ok, _ := b.Inspect(ctx, e.ContainerName())
			if !ok || info.State != "running" {
				continue
			}
			watched[e.Name] = true
			pctx, cancel := context.WithTimeout(ctx, 45*time.Second)
			x, err := probe(pctx, guest.Guest{VM: b, Name: e.ContainerName(), User: e.GuestUser()})
			cancel()
			busy, reason := x.active()
			if err != nil {
				busy, reason = true, "couldn't ask ("+firstLine(err.Error())+")"
			}
			if busy || last[e.Name].IsZero() {
				if busy && reason != why[e.Name] {
					lg.Printf("%s: active: %s", e.Name, reason)
				}
				last[e.Name] = time.Now()
				if busy {
					why[e.Name] = reason
				}
				continue
			}
			if idle := time.Since(last[e.Name]); idle >= limit {
				lg.Printf("%s: idle for %s (last activity: %s); stopping", e.Name, idle.Round(time.Second), noneSeen(why[e.Name]))
				if err := env.Stop(ctx, a.deps(), e.Name, progress.Nop{}); err != nil {
					lg.Printf("%s: stop failed: %v", e.Name, err)
					continue
				}
				delete(last, e.Name)
				delete(why, e.Name)
			}
		}
		for n := range last {
			if !watched[n] {
				delete(last, n)
				delete(why, n)
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(idleTick):
		}
	}
}

// idleTick is how often the watcher looks (REGENT_IDLE_TICK overrides it, for tests).
var idleTick = func() time.Duration {
	if d, err := time.ParseDuration(os.Getenv("REGENT_IDLE_TICK")); err == nil && d > 0 {
		return d
	}
	return time.Minute
}()

func noneSeen(s string) string {
	if s == "" {
		return "none seen"
	}
	return s
}

func orOff(s string) string {
	if s == "" {
		return "off"
	}
	return s
}

// setIdle sets an environment's idle stop from a flag, or else the saved default, and
// makes sure the watcher runs.
func setIdle(name, flag string, given bool) error {
	v := flag
	if !given {
		cfg, err := store.LoadConfig()
		if err != nil {
			return err
		}
		v = cfg.Create.IdleStop
	}
	if v == "" {
		return nil
	}
	e, err := store.Load(name)
	if err != nil {
		return err
	}
	if e.IdleStop, err = parseIdle(v); err != nil {
		return err
	}
	if err := e.Save(); err != nil {
		return err
	}
	return ensureIdleService()
}

// ensureIdleService runs the idle watcher (a launchd agent) when an environment has an
// idle stop.
func ensureIdleService() error {
	envs, _ := store.List()
	refreshSSH(envs)
	for _, e := range envs {
		if e.IdleStop != "" {
			return ensureAgent("dev.regent.idle", []string{"idle", "serve"}, filepath.Join(idleDir(), "idle.log"))
		}
	}
	return removeAgent("dev.regent.idle") // nothing to watch
}

// parseIdle reads an idle stop: a duration of a minute or more (30m, 2h), or off.
func parseIdle(s string) (string, error) {
	switch s {
	case "off", "never", "0", "":
		return "", nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < time.Minute {
		return "", &ui.Problem{What: fmt.Sprintf("Invalid idle stop %q", s), Fix: "a duration of a minute or more, such as 30m or 2h, or off"}
	}
	return strings.TrimSuffix(strings.TrimSuffix(d.String(), "0s"), "0m"), nil
}

func (a *app) idleCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "idle NAME [DURATION|off]",
		Short: "Show or set how long an environment may sit idle before regent stops it",
		Long: "With an idle stop, regent stops an environment once nothing has used it for that long:\n" +
			"no Rex app attached, no program reporting it's working (Claude Code does), no ssh\n" +
			"terminal and a quiet CPU. Connecting to it again (regent ssh, Rex, ssh) starts it.",
		Example: "  regent idle dev 30m\n  regent idle dev off\n  regent create api --idle-stop 1h\n  regent config set idle-stop 30m",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) < 1 || len(args) > 2 {
				return &ui.Problem{What: "regent idle takes a name, and optionally a duration", Fix: "regent idle NAME (show), regent idle NAME 30m, or regent idle NAME off"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := store.Load(args[0])
			if err != nil {
				return &env.Error{Op: "idle", Env: args[0], Kind: env.NotFound}
			}
			if len(args) == 2 {
				if e.IdleStop, err = parseIdle(args[1]); err != nil {
					return err
				}
				if err := e.Save(); err != nil {
					return err
				}
				if err := ensureIdleService(); err != nil {
					return err
				}
				fmt.Print(ui.Stdout.Paint(ui.Success, ui.Stdout.G(ui.GDone)) + " ")
			}
			fmt.Printf("%s: idle stop %s\n", e.Name, orOff(e.IdleStop))
			return nil
		},
	}
	cmd.ValidArgsFunction = func(c *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
		switch len(args) {
		case 0:
			return envNames(nil), noFiles
		case 1:
			return []string{"15m", "30m", "1h", "2h", "off"}, noFiles
		}
		return nil, noFiles
	}
	cmd.AddCommand(&cobra.Command{
		Use:    "serve",
		Short:  "Run the idle watcher (launchd runs it)",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE:   func(cmd *cobra.Command, args []string) error { return a.serveIdle(cmd.Context()) },
	})
	return cmd
}

// refreshSSH rewrites the ssh entries of running environments, so ones made before
// regent's ssh-proxy wake on connect too.
func refreshSSH(envs []*store.Env) {
	a := &app{}
	for _, e := range envs {
		if info, ok, _ := a.backendFor(e).Inspect(context.Background(), e.ContainerName()); ok && info.State == "running" && info.IP != "" {
			_ = sshconf.Files{}.Write(e, info.IP)
		}
	}
}
