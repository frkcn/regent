package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/charmbracelet/huh"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/frkcn/regent/internal/env"
	"github.com/frkcn/regent/internal/share"
	"github.com/frkcn/regent/internal/store"
	"github.com/frkcn/regent/internal/ui"
	"github.com/frkcn/regent/internal/vm/tart"
	"github.com/frkcn/regent/profiles"
)

func (a *app) createCmd() *cobra.Command {
	var (
		o           env.CreateOptions
		noTailscale bool
		network     string
		agents      string
		shareFlag   string
		guard       guardFlags
		idleStop    string
		file        string
		ports       string
	)
	cmd := &cobra.Command{
		Use:     "create NAME",
		Short:   "Create an environment: reachable over ssh (and Tailscale), listed in Rex and herdr when installed",
		Example: "  regent create dev\n  regent create api --agents claude,codex --mount ~/code/api:ro",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if file != "" {
				f, err := loadProject(file)
				if err != nil {
					return err
				}
				if err := applyProject(cmd, f, &o); err != nil {
					return err
				}
			}
			if _, err := profiles.Get(o.Profile); err != nil {
				return &ui.Problem{What: err.Error()}
			}
			o.Name = args[0]
			if cmd.Flags().Changed("idle-stop") {
				if _, err := parseIdle(idleStop); err != nil {
					return err
				}
			}
			if noTailscale {
				network = netSSH
			}
			var err error
			if o.Volumes, err = parseMounts(o.Mounts); err != nil {
				return err
			}
			c, err := a.chooseForCreate(cmd.Context(), cmd, &o, network, agents, shareFlag, guard.egress)
			if err != nil {
				return err
			}
			if guard.egress == "" && o.Profile == "linux" {
				guard.egress = c.egress
			}
			prof, _ := profiles.Get(o.Profile)
			if o.Ports, err = portsFor(ports, cmd.Flags().Changed("ports"), prof.Backend); err != nil {
				return err
			}
			if prof.Backend == "tart" {
				if err := ensureMac(cmd.Context(), prof); err != nil {
					return err
				}
			} else if err := ensureLinux(cmd.Context()); err != nil {
				return err
			}
			o.Tailscale, o.Agents, o.Share = c.network == netTailnet, c.agents, c.share
			{
				cfg, err := store.LoadConfig()
				if err != nil {
					return err
				}
				guarded, allow, secrets, err := guard.parse(cfg)
				if err != nil {
					return err
				}
				if guarded != nil && *guarded {
					o.Egress, o.Allow = true, *allow
					if secrets != nil {
						o.Secrets = *secrets
					}
				} else if secrets != nil || guard.allow != "" {
					return &ui.Problem{What: "--allow and --secret are for guarded environments", Fix: "add --egress guarded"}
				}
			}
			if !a.quiet {
				fmt.Fprintln(os.Stderr)
			}
			began := time.Now()
			status("working", "Creating "+o.Name)
			p, rep := a.progress()
			d := a.deps()
			if o.Egress {
				if d.Guard, err = ensureGuard(cmd.Context()); err != nil {
					p.Stop()
					return err
				}
			}
			res, err := env.Create(cmd.Context(), d, o, rep)
			if o.Egress {
				if cfg, cerr := store.LoadConfig(); cerr == nil {
					_ = syncPolicy(cfg)
				}
			}
			p.Stop()
			if err != nil && env.KindOf(err) != env.Project {
				status("error", "Creating "+o.Name+" failed: "+failure(err))
				notice("Creating "+o.Name+" failed", failure(err), "")
				return err
			}
			// A project command that failed leaves the environment running: it's set up and
			// reported like any other, then the failure is explained.
			stepErr := err
			idle, given := idleStop, cmd.Flags().Changed("idle-stop")
			if c.idleAsked {
				idle, given = c.idle, true
			}
			if err := setIdle(o.Name, idle, given); err != nil {
				fmt.Fprintf(os.Stderr, "%s idle stop: %v\n", ui.Stderr.Paint(ui.Warning, ui.Stderr.G(ui.GWarning)), err)
			}
			if o.Ports != "" {
				if err := ensurePortsService(); err != nil {
					fmt.Fprintf(os.Stderr, "%s port forwarding: %v\n", ui.Stderr.Paint(ui.Warning, ui.Stderr.G(ui.GWarning)), err)
				}
			}
			a.finishInBackground(res)
			a.printResult(res, time.Since(began))
			if stepErr != nil {
				status("error", o.Name+" runs, but "+failure(stepErr))
				notice(o.Name+" runs, but a project command failed", failure(stepErr), o.Name)
				return stepErr
			}
			if a.rexAppAdd(res) {
				status("done", o.Name+" is ready · address copied: in Rex.app, Add Remote Host… and paste (⌘V)")
				notice(o.Name+" is ready", "Address copied: in Rex.app choose Add Remote Host… and paste it (⌘V)", o.Name)
			} else {
				status("done", o.Name+" is ready · rex -S "+o.Name+" or regent ssh "+o.Name)
				notice(o.Name+" is ready", "rex -S "+o.Name+" or regent ssh "+o.Name, o.Name)
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&shareFlag, "share", "", "logins and settings to share with other environments: items separated by commas, or none (see regent share ls)")
	f.StringVar(&o.Profile, "profile", "linux", "linux, macos (macOS 27, Tart) or xcode (macOS with Xcode and the simulators)")
	f.BoolVar(&o.Desktop, "desktop", false, "add a Linux desktop (Xfce, Chromium) you open in your browser with regent desktop NAME")
	guard.add(cmd)
	f.StringVar(&idleStop, "idle-stop", "", "stop it after this long idle, e.g. 30m (off: never); default: your saved default (regent config set idle-stop)")
	f.IntVar(&o.CPUs, "cpus", 4, "virtual CPUs")
	f.StringVar(&o.Memory, "memory", "8G", "memory, e.g. 8G")
	f.StringVar(&o.DNS, "dns", "1.1.1.1", "DNS server for the guest and image builds")
	f.StringArrayVar(&o.Mounts, "mount", nil, "share a host directory: PATH[:GUEST_PATH][:ro] (agents can change a writable mount's files)")
	f.StringVar(&network, "network", "", "how you reach it: tailnet (Tailscale, ssh as backup) or ssh (this Mac only); default: your saved default, else ask")
	f.BoolVar(&noTailscale, "no-tailscale", false, "same as --network ssh")
	f.BoolVar(&o.WaitHTTPS, "wait", false, "wait for the tailnet HTTPS certificate (up to 5 minutes) instead of finishing it in the background")
	f.BoolVar(&o.Refresh, "refresh", false, "build a fresh image without the build cache: the latest system packages and agents")
	f.StringVar(&agents, "agents", "", "agents to install: IDs separated by commas, \"detected\" (those on this Mac) or \"none\"; default: your saved default, else ask (see regent agents ls)")
	f.StringVar(&ports, "ports", "", "auto: forward the ports servers open in it to this Mac's localhost as they open; off; default: your saved default (regent config set ports)")
	f.StringVarP(&file, "file", "f", "", "create what a project file (regent.toml) describes; flags given here win over it")
	f.BoolVar(&o.Protected, "protect", false, "protect it: rm, reset --wipe and snapshot restore refuse it until a person runs regent unprotect")
	return cmd
}

func (a *app) startCmd() *cobra.Command {
	var wait bool
	cmd := &cobra.Command{
		Use:   "start NAME",
		Short: "Start a stopped environment and refresh its ssh, Rex and herdr entries",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := ensureFor(cmd.Context(), args[0]); err != nil {
				return err
			}
			if !a.quiet {
				if e, err := store.Load(args[0]); err == nil {
					ui.Header("start "+e.Name, fmt.Sprintf("%s · %d CPU · %s", e.Profile, e.CPUs, e.Memory))
					fmt.Fprintln(os.Stderr)
				}
			}
			began := time.Now()
			p, rep := a.progress()
			res, err := env.Start(cmd.Context(), a.deps(), args[0], wait, rep)
			p.Stop()
			if err != nil && (env.KindOf(err) != env.Project || res == nil) {
				return err
			}
			// A failing project command leaves it running: report that, then the failure.
			a.finishInBackground(res)
			a.printResult(res, time.Since(began))
			return err
		},
	}
	cmd.Flags().BoolVar(&wait, "wait", false, "wait for the tailnet HTTPS certificate (up to 5 minutes)")
	return cmd
}

// finishInBackground starts "regent tailnet-wait NAME" detached when the tailnet
// certificate is still pending, so the https endpoint is added once it's issued.
func (a *app) finishInBackground(r *env.Result) {
	if r == nil || !r.HTTPSPending {
		return
	}
	self, err := os.Executable()
	if err != nil {
		return
	}
	logf, err := os.OpenFile(filepath.Join(store.Dir(r.Env.Name), "tailnet-wait.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer logf.Close()
	c := exec.Command(self, "tailnet-wait", r.Env.Name)
	c.Stdout, c.Stderr = logf, logf
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // outlives this terminal
	if c.Start() == nil {
		_ = c.Process.Release()
	}
}

// tailnetWaitCmd is the background half of a create or start with a pending certificate.
func (a *app) tailnetWaitCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "tailnet-wait NAME",
		Short:  "Add the tailnet endpoint once its HTTPS certificate is issued (runs in the background)",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			err := env.AwaitHTTPS(cmd.Context(), a.deps(), args[0], 15*time.Minute)
			fmt.Printf("%s tailnet-wait %s: %v\n", time.Now().Format(time.RFC3339), args[0], err)
			return err
		},
	}
}

func (a *app) stopCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "stop NAME",
		Short: "Stop an environment (its disk, Rex sessions and tailnet node are kept)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, rep := a.progress()
			defer p.Stop()
			return env.Stop(cmd.Context(), a.deps(), args[0], rep)
		},
	}
}

func (a *app) resetCmd() *cobra.Command {
	var (
		o         env.ResetOptions
		agents    string
		shareFlag string
		yes       bool
		desktop   bool
		guard     guardFlags
	)
	cmd := &cobra.Command{
		Use:   "reset NAME",
		Short: "Rebuild an environment's system from a fresh image; the home is kept",
		Long: "Rebuild an environment's system from a fresh image, with the current agents (or\n" +
			"new ones with --agents). On Linux, /home/regent is a persistent volume, so your files,\n" +
			"agent logins, history and the tailnet identity stay. --wipe replaces the home too.\n" +
			"macOS environments keep the home inside the machine, so reset needs --wipe there.",
		Example: "  regent reset dev\n  regent reset dev --refresh            # newest packages and agents\n  regent reset dev --agents claude,pi\n  regent reset dev --wipe",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := ensureFor(cmd.Context(), args[0]); err != nil {
				return err
			}
			name := args[0]
			if cmd.Flags().Changed("agents") {
				ids, err := profiles.ParseList(agents)
				if err != nil {
					return &ui.Problem{What: err.Error(), Fix: "regent agents ls"}
				}
				o.Agents = &ids
			}
			if cmd.Flags().Changed("desktop") {
				o.Desktop = &desktop
			}
			if e, err := store.Load(name); err == nil {
				// A changed regent.toml takes effect on reset, like a new image.
				if o.Steps, err = projectSteps(e); err != nil {
					return err
				}
			}
			gcfg, err := store.LoadConfig()
			if err != nil {
				return err
			}
			if o.Egress, o.Allow, o.Secrets, err = guard.parse(gcfg); err != nil {
				return err
			}
			if cmd.Flags().Changed("share") {
				ids, err := share.Parse(shareFlag)
				if err != nil {
					return &ui.Problem{What: err.Error(), Fix: "regent share ls"}
				}
				o.Share = &ids
			}
			if o.Wipe {
				if err := refuseProtected("reset", name); err != nil {
					return err
				}
			}
			if o.Wipe && !yes {
				if _, err := store.Load(name); err != nil {
					return &env.Error{Op: "reset", Env: name, Kind: env.NotFound}
				}
				if err := confirmWipe(name); err != nil {
					return err
				}
			}
			if !a.quiet {
				if e, err := store.Load(name); err == nil && (e.HomeVolume != "" || o.Wipe) {
					what := "system; home kept"
					if o.Wipe {
						what = "system and home"
					}
					ui.Header("reset "+name, what)
					fmt.Fprintln(os.Stderr)
				}
			}
			began := time.Now()
			status("working", "Resetting "+name)
			p, rep := a.progress()
			d := a.deps()
			if e, lerr := store.Load(name); lerr == nil && (e.Egress || (o.Egress != nil && *o.Egress)) && !(o.Egress != nil && !*o.Egress) {
				if d.Guard, err = ensureGuard(cmd.Context()); err != nil {
					p.Stop()
					return err
				}
			}
			res, err := env.Reset(cmd.Context(), d, name, o, rep)
			if cfg, cerr := store.LoadConfig(); cerr == nil {
				_ = syncPolicy(cfg)
			}
			p.Stop()
			if err != nil && (env.KindOf(err) != env.Project || res == nil) {
				status("error", "Resetting "+name+" failed: "+failure(err))
				notice("Resetting "+name+" failed", failure(err), "")
				return err
			}
			a.finishInBackground(res)
			a.printResult(res, time.Since(began))
			if err != nil { // a project command failed; the environment runs
				status("error", name+" is reset, but "+failure(err))
				notice(name+" is reset, but a project command failed", failure(err), name)
				return err
			}
			status("done", name+" is reset: rebuilt from a fresh image")
			notice(name+" is reset", "Rebuilt from a fresh image; the home is kept", name)
			return nil
		},
	}
	f := cmd.Flags()
	f.BoolVar(&o.Wipe, "wipe", false, "also replace the home: files, agent logins and history are lost")
	f.BoolVar(&desktop, "desktop", false, "add the Linux desktop (--desktop=false removes it)")
	guard.add(cmd)
	f.StringVar(&agents, "agents", "", "change the agents: IDs separated by commas, detected or none")
	f.StringVar(&shareFlag, "share", "", "change what it shares with other environments: items separated by commas, or none")
	f.BoolVar(&o.WaitHTTPS, "wait", false, "wait for the tailnet HTTPS certificate when it has to be issued again")
	f.BoolVar(&o.Refresh, "refresh", false, "build a fresh image without the build cache: the latest system packages and agents")
	f.BoolVarP(&yes, "yes", "y", false, "don't ask before --wipe")
	return cmd
}

// confirmWipe asks the user to type the name before a reset that deletes the home.
func confirmWipe(name string) error {
	if !interactive() {
		return &ui.Problem{What: "Wiping an environment's home needs confirmation", Fix: fmt.Sprintf("regent reset %s --wipe --yes", name)}
	}
	t := ui.Stderr
	fmt.Fprintf(os.Stderr, "%s This deletes %s's home: files, agent logins and history.\n", t.Paint(ui.Warning, t.Bold(t.G(ui.GWarning))), t.Bold(name))
	fmt.Fprintf(os.Stderr, "\nType %s to confirm: ", t.Bold(name))
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != name {
		return &ui.Problem{What: "Nothing changed", Why: "The name didn't match."}
	}
	fmt.Fprintln(os.Stderr)
	return nil
}

func (a *app) forwardCmd() *cobra.Command {
	var open bool
	cmd := &cobra.Command{
		Use:   "forward NAME PORT[:LOCAL_PORT]",
		Short: "Open a port of an environment on this Mac, until Ctrl-C",
		Long: "Forward a port the environment listens on (also on its localhost) to this Mac's\n" +
			"localhost. Through Rex when it's installed (the forward shows in Rex while it runs),\n" +
			"otherwise over ssh. --open also opens it in your browser.",
		Example: "  regent forward dev 3000\n  regent forward dev 5432:15432\n  regent forward dev 8080 --open",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			if _, err := store.Load(name); err != nil {
				return &env.Error{Op: "forward", Env: name, Kind: env.NotFound}
			}
			remote, local, _ := strings.Cut(args[1], ":")
			if local == "" {
				local = remote
			}
			for _, p := range []string{remote, local} {
				if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
					return &ui.Problem{What: fmt.Sprintf("Invalid port %q", p), Fix: "regent forward NAME PORT[:LOCAL_PORT]"}
				}
			}
			t := ui.Stderr
			if !useRex() {
				r, _ := strconv.Atoi(remote)
				l, _ := strconv.Atoi(local)
				url := "http://localhost:" + local
				fmt.Fprintf(os.Stderr, "%s %s:%s → %s %s\n", t.Paint(ui.Accent, t.G(ui.GArrow)), name, remote, t.Bold(url), t.Dim("(over ssh; Ctrl-C to stop)"))
				return forwardSSH(cmd.Context(), "regent-"+name, l, r, func() {
					if open {
						_ = exec.Command("open", url).Run()
					}
				})
			}
			if open {
				fmt.Fprintf(os.Stderr, "%s %s:%s → this Mac, opening in your browser %s\n", t.Paint(ui.Accent, t.G(ui.GArrow)), name, remote, t.Dim("(Ctrl-C to stop)"))
				return execProcess([]string{"rex", "-S", name, "forward", "open", "-s", name, "localhost:" + remote})
			}
			fmt.Fprintf(os.Stderr, "%s %s:%s → %s %s\n", t.Paint(ui.Accent, t.G(ui.GArrow)), name, remote,
				t.Bold("http://localhost:"+local), t.Dim("(Ctrl-C to stop)"))
			return execProcess([]string{"rex", "-S", name, "forward", "new", "-s", name, "-L", "127.0.0.1:" + local + ":localhost:" + remote})
		},
	}
	cmd.Flags().BoolVar(&open, "open", false, "open the forwarded port in your browser")
	return cmd
}

func (a *app) rmCmd() *cobra.Command {
	var yes, keepHome, keepImage, deleteImage bool
	cmd := &cobra.Command{
		Use:   "rm NAME",
		Short: "Delete an environment, its tailnet node, ssh config, keys and Rex/herdr entries",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			if err := refuseProtected("rm", name); err != nil {
				return err
			}
			if !yes {
				if _, err := store.Load(name); err != nil {
					return &env.Error{Op: "rm", Env: name, Kind: env.NotFound}
				}
				if err := confirmByName(name); err != nil {
					return err
				}
			}
			// The image, when this was the last thing using it: ask (in a terminal).
			if !keepImage && !deleteImage && !yes && interactive() {
				if e, err := store.Load(name); err == nil && e.Image != "" && !env.ImageInUse(e.Image, name) {
					del := true
					if err := runForm(cmd.Context(), huh.NewForm(huh.NewGroup(huh.NewConfirm().
						Title(fmt.Sprintf("Also delete its image (%s%s)?", e.Image, imageSize(cmd.Context(), e))).
						Description("No other environment or snapshot uses it. Keeping it makes the next create with the same setup faster.").
						Affirmative("Delete image").Negative("Keep it").Value(&del)))); err != nil {
						return cancelled(err)
					}
					keepImage = !del
				}
			}
			status("working", "Removing "+name)
			p, rep := a.progress()
			d := a.deps()
			d.KeepImages = keepImage
			out, err := env.Remove(cmd.Context(), d, name, keepHome, rep)
			p.Stop()
			if err != nil {
				status("error", "Removing "+name+" failed: "+failure(err))
				notice("Removing "+name+" failed", failure(err), "")
				return err
			}
			if out.Env.IdleStop != "" {
				_ = ensureIdleService() // the idle watcher goes with the last environment using it
			}
			if out.Env.Ports != "" {
				_ = ensurePortsService() // and the port watcher
			}
			if out.Env.Tailscale && !out.DeviceDeleted {
				// Without the API, signing out expires the node key but leaves the device listed.
				msg := fmt.Sprintf("The tailnet device %s is still listed", out.Env.ContainerName())
				fix := "delete it at https://login.tailscale.com/admin/machines, or set up an OAuth client so regent can (see regent tailnet --help)"
				if a.tailscaleConfig().OAuthClientID != "" {
					msg = fmt.Sprintf("Couldn't delete the tailnet device %s", out.Env.ContainerName())
					fix = "regent tailnet prune, or delete it at https://login.tailscale.com/admin/machines"
				}
				ui.Callout(ui.Warning, msg, fix)
			}
			a.rexAppRemoved(out.Env)
			if useRex() {
				status("done", name+" removed · if you added it in Rex.app, remove the host there")
				notice(name+" removed", "If you added it in Rex.app, remove the host there: Remove Host…", "")
			}
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "don't ask for confirmation (for scripts)")
	cmd.Flags().BoolVar(&keepHome, "keep-home", false, "keep the home volume; a later create with the same name reuses it")
	cmd.Flags().BoolVar(&keepImage, "keep-image", false, "keep its image even when nothing else uses it (a later create with the same setup skips the build)")
	cmd.Flags().BoolVar(&deleteImage, "delete-image", false, "delete its image when nothing else uses it, without asking (the default without a terminal)")
	return cmd
}

// confirmByName asks the user to type the environment's name before deleting it.
func confirmByName(name string) error {
	if !interactive() {
		return &ui.Problem{What: "Deleting an environment needs confirmation", Fix: fmt.Sprintf("regent rm %s --yes", name)}
	}
	t := ui.Stderr
	fmt.Fprint(os.Stderr, rmNotice(t, name, keptFor(name)))
	fmt.Fprintf(os.Stderr, "\nType %s to confirm: ", t.Bold(name))
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != name {
		return &ui.Problem{What: "Not deleted", Why: "The name didn't match."}
	}
	fmt.Fprintln(os.Stderr)
	return nil
}

// confirmRestore asks the user to type the environment's name before putting it back to
// a snapshot. Its own question and fix: rm's would tell an agent to delete the machine.
func confirmRestore(name, snap string) error {
	fix := fmt.Sprintf("regent snapshot restore %s %s --yes", name, snap)
	if !interactive() {
		return &ui.Problem{What: "Restoring a snapshot needs confirmation",
			Why: fmt.Sprintf("%s's system and home go back to %s; changes since are lost.", name, snap), Fix: fix}
	}
	t := ui.Stderr
	fmt.Fprintf(os.Stderr, "This puts %s back to snapshot %s: its system and home as they were then.\nChanges since are lost.\n",
		t.Bold(name), t.Bold(snap))
	fmt.Fprintf(os.Stderr, "\nType %s to confirm: ", t.Bold(name))
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != name {
		return &ui.Problem{What: "Not restored", Why: "The name didn't match."}
	}
	fmt.Fprintln(os.Stderr)
	return nil
}

// keptFor names what an environment uses from the Mac's shared store: its shared items
// and the git identity. rm leaves them for the other environments.
func keptFor(name string) []string {
	var kept []string
	if e, err := store.Load(name); err == nil {
		for _, id := range e.Share {
			if it, ok := share.Lookup(id); ok {
				kept = append(kept, it.Name)
			}
		}
	}
	if share.GitSet() {
		kept = append(kept, "git identity")
	}
	return kept
}

// rmNotice says what rm deletes and, when there is any, what stays on the Mac.
func rmNotice(t ui.Theme, name string, kept []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s This deletes %s: its system, home, Rex host and ssh keys.\n", t.Paint(ui.Warning, t.Bold(t.G(ui.GWarning))), t.Bold(name))
	if len(kept) == 0 {
		b.WriteString("  Files, agent logins and history in it are lost (use --keep-home to keep them).\n")
		return b.String()
	}
	b.WriteString("  Files, history and logins kept only in its home are lost (use --keep-home to keep them).\n")
	fmt.Fprintf(&b, "  %s Kept on this Mac for your other environments: %s.\n", t.Paint(ui.Success, t.G(ui.GDone)), strings.Join(kept, ", "))
	return b.String()
}

func (a *app) sshCmd() *cobra.Command {
	var detach bool
	cmd := &cobra.Command{
		Use:   "ssh NAME [-- COMMAND...]",
		Short: "Open a shell (or run a command) in an environment over ssh",
		Long: "Open a shell in the environment, or run a command there. --detach starts the command\n" +
			"in the background (a server, a watcher) and returns at once: its output goes to a log in\n" +
			"the environment, and it prints the pid (in a terminal, also the log and how to stop it).",
		Example: "  regent ssh dev\n  regent ssh dev -- make test\n" +
			"  regent ssh dev --detach -- 'cd app && python3 -m http.server 3000'",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := store.Load(args[0])
			if err != nil {
				return &env.Error{Op: "ssh", Env: args[0], Kind: env.NotFound}
			}
			if detach {
				if len(args) < 2 {
					return &ui.Problem{What: "--detach needs a command", Fix: "regent ssh " + args[0] + " --detach -- 'COMMAND'"}
				}
				log := ".local/state/regent/background/" + time.Now().Format("20060102-150405.000") + ".log"
				c := exec.CommandContext(cmd.Context(), "ssh", "-n", "-o", "BatchMode=yes", e.ContainerName(),
					detachScript(strings.Join(args[1:], " "), log))
				var errb bytes.Buffer
				c.Stderr = &errb
				out, err := c.Output()
				if err != nil {
					return &ui.Problem{What: "Couldn't start it on " + e.Name, Why: strings.TrimSpace(errb.String())}
				}
				fmt.Print(detachResult(ui.Stdout, e.Name, string(out), log))
				return nil
			}
			argv := []string{"ssh"}
			if term.IsTerminal(int(os.Stdin.Fd())) { // /dev/null is a char device, not a terminal
				argv = append(argv, "-t")
			}
			argv = append(argv, e.ContainerName())
			return execProcess(append(argv, args[1:]...))
		},
	}
	cmd.Flags().BoolVarP(&detach, "detach", "d", false, "run the command in the background and return (output to a log in the environment)")
	return cmd
}

// detachScript is the shell command that starts command in the background in the
// environment and prints its pid. A login shell, as an interactive ssh would have (PATH for
// node and the agents); its own process group (set -m), so kill -- -PID stops all of it;
// and no stdin or terminal output, so ssh returns at once. log is relative to the home.
func detachScript(command, log string) string {
	inner := "set -m; mkdir -p \"$HOME/" + filepath.Dir(log) + "\"; " +
		"nohup bash -lc " + shellQuote(command) + " >\"$HOME/" + log + "\" 2>&1 </dev/null & echo $!"
	return "bash -c " + shellQuote(inner)
}

// detachResult is what regent ssh --detach prints: the pid for scripts; in a terminal, also
// where the output goes and how to stop it.
func detachResult(t ui.Theme, name, pid, log string) string {
	pid = strings.TrimSpace(pid)
	if !t.TTY {
		return pid + "\n"
	}
	return fmt.Sprintf("%s Running in the background on %s %s\n", t.Paint(ui.Success, t.G(ui.GDone)), name, t.Dim("(pid "+pid+")")) +
		fmt.Sprintf("  %s   ~/%s  %s\n", t.Dim("log"), log, t.Dim("(regent ssh "+name+" -- tail -f "+log+")")) +
		fmt.Sprintf("  %s  regent ssh %s -- kill -- -%s\n", t.Dim("stop"), name, pid)
}

// rexAddress is what to enter in Rex.app's Add Remote Host for an environment, and a
// note when it isn't usable yet.
func rexAddress(r *env.Result) (addr, note string) {
	e := r.Env
	switch {
	case e.TailnetURL != "":
		return e.TailnetURL, ""
	case e.Tailscale && e.TailnetName != "":
		return "https://" + e.TailnetName, "works in about a minute, once its certificate is issued"
	default:
		return "ssh://" + e.ContainerName(), "this Mac only"
	}
}

// printResult writes the result to stdout: the full block (design option A) or one line
// plus the next commands (option C, --quiet). Both always say what to add in Rex.app.
func (a *app) printResult(r *env.Result, took time.Duration) {
	t, e := ui.Stdout, r.Env
	addr, note := rexAddress(r)
	if note != "" {
		note = "  " + t.Dim("("+note+")")
	}
	rex := useRex()
	if !rex {
		addr, note = "ssh "+e.ContainerName(), ""
	}
	if a.quiet {
		fmt.Printf("%s %s ready %s %s %s%s\n", t.Paint(ui.Success, t.G(ui.GDone)), t.Bold(e.Name), t.Dim("("+took.Round(100*time.Millisecond).String()+")"), t.Dim("·"), addr, note)
		if rex {
			fmt.Printf("  %s   %s\n", t.Paint(ui.Accent, "regent ssh "+e.Name), t.Dim("rex -S "+e.Name+" ls"))
		} else {
			fmt.Printf("  %s\n", t.Paint(ui.Accent, "regent ssh "+e.Name))
		}
		return
	}
	if rex {
		fmt.Printf("\n%s  %s is a Rex host\n", t.Paint(ui.Success, t.Bold("Ready")), t.Bold(e.Name))
		fmt.Printf("  %s  Add Remote Host… %s%s\n", t.Dim("Rex.app"), t.Bold(addr), note)
		fmt.Printf("  %s  %s\n", t.Dim("CLI    "), t.Paint(ui.Accent, "rex -S "+e.Name+" ls"))
	} else {
		fmt.Printf("\n%s  %s\n", t.Paint(ui.Success, t.Bold("Ready")), t.Bold(e.Name))
	}
	if useHerdr() {
		fmt.Printf("  %s  %s\n", t.Dim("herdr  "), "a saved machine: "+e.Name)
	}
	fmt.Printf("  %s  regent ssh %s  %s\n", t.Dim("Shell  "), e.Name, t.Dim("(or ssh "+e.ContainerName()+")"))
	if e.Ports == "auto" {
		fmt.Printf("  %s  %s %s\n", t.Dim("Ports  "), "servers in it show up at http://localhost:PORT", t.Dim("(regent ports "+e.Name+")"))
	}
	if len(e.Share) > 0 {
		fmt.Printf("  %s  %s\n", t.Dim("Shared "), shareNames(e.Share))
		var todo []string
		for _, id := range e.Share {
			if it, ok := share.Lookup(id); ok {
				if in, known := it.IsLoggedIn(); known && !in {
					todo = append(todo, it.Login)
				}
			}
		}
		if len(todo) > 0 {
			fmt.Printf("  %s  %s %s\n", t.Dim("Log in "), strings.Join(todo, " · "), t.Dim("(once, inside; every environment sharing it picks it up)"))
		}
	}
	if cfg, _ := store.LoadConfig(); !share.GitSet() && (cfg == nil || cfg.Create.Git != "off") {
		fmt.Printf("  %s  %s %s\n", t.Dim("git    "), "identity not set:", t.Paint(ui.Accent, "regent config set git 'Name <email>'"))
	}
	if len(r.Versions) > 0 {
		fmt.Printf("\n%s\n", t.Bold("Agents"))
		for _, v := range r.Versions {
			out := v.Output
			if !v.OK {
				out = t.Paint(ui.Error, "not working: ") + out
			}
			fmt.Printf("  %s %s\n", ui.Pad(v.Name, 16), out)
		}
	}
}

// parseMounts turns PATH[:GUEST_PATH][:ro] into backend volume specs.
func parseMounts(specs []string) ([]string, error) {
	var out []string
	for _, s := range specs {
		parts := strings.Split(s, ":")
		ro := false
		if n := len(parts); n > 1 && parts[n-1] == "ro" {
			ro, parts = true, parts[:n-1]
		}
		if len(parts) > 2 || parts[0] == "" {
			return nil, &ui.Problem{What: fmt.Sprintf("Invalid --mount %q", s), Fix: "--mount PATH[:GUEST_PATH][:ro]"}
		}
		host, err := filepath.Abs(expandHome(parts[0]))
		if err != nil {
			return nil, err
		}
		if fi, err := os.Stat(host); err != nil || !fi.IsDir() {
			return nil, &ui.Problem{What: fmt.Sprintf("--mount %q is not a directory", s)}
		}
		guest := "/home/regent/" + filepath.Base(host)
		if len(parts) == 2 {
			guest = parts[1]
		}
		if kept := coversRegent(guest); kept != "" {
			return nil, &ui.Problem{What: fmt.Sprintf("--mount %q would cover %s", s, kept),
				Why: "regent keeps the environment's ssh key and state there, so it couldn't start",
				Fix: "mount it somewhere else, such as /home/regent/" + filepath.Base(host)}
		}
		spec := host + ":" + guest
		if ro {
			spec += ":ro"
		} else {
			ui.Callout(ui.Warning, host+" is mounted read-write", "anything in the environment can change those files on your Mac; add :ro to prevent it")
		}
		out = append(out, spec)
	}
	return out, nil
}

// coversRegent returns the folder of regent's own files in a Linux guest that a mount at
// guest would cover (it or a folder above it), or "".
func coversRegent(guest string) string {
	g := path.Clean("/" + guest)
	for _, kept := range []string{"/home/regent/.ssh", "/home/regent/.config/regent"} {
		if g == kept || strings.HasPrefix(kept, strings.TrimSuffix(g, "/")+"/") {
			return kept
		}
	}
	return ""
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, strings.TrimPrefix(p, "~"))
	}
	return p
}

// failure is the one-line reason an error gives the user, as regent prints it.
func failure(err error) string {
	if p, ok := explain(err).(*ui.Problem); ok && p.What != "" {
		return p.What
	}
	return firstLine(err.Error())
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}

// ensureFor checks what an existing environment's backend needs.
func ensureFor(ctx context.Context, name string) error {
	if e, err := store.Load(name); err == nil && e.Backend == "tart" {
		return ensureTart(ctx)
	}
	return ensureLinux(ctx)
}

// imageSize is ", about N GB" for an environment's image when the backend says.
func imageSize(ctx context.Context, e *store.Env) string {
	if e.Backend == "tart" {
		out, err := exec.CommandContext(ctx, "tart", "list", "--format", "json").Output()
		if err != nil {
			return ""
		}
		vms, err := tart.ParseList(string(out))
		if err != nil {
			return ""
		}
		for _, v := range vms {
			if v.Name == e.Image && v.Size > 0 {
				return fmt.Sprintf(", about %d GB", v.Size)
			}
		}
		return ""
	}
	return ", a few GB"
}
