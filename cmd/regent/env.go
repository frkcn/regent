package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/frkcn/regent/internal/authkey"
	"github.com/frkcn/regent/internal/container"
	"github.com/frkcn/regent/internal/rex"
	"github.com/frkcn/regent/internal/sshx"
	"github.com/frkcn/regent/internal/state"
	"github.com/frkcn/regent/internal/ui"
	"github.com/frkcn/regent/profiles"
)

// Tag every environment's tailnet node carries. Lock it down in the tailnet policy file.
var tailnetTags = []string{"tag:regent"}

// loadEnv loads an environment or explains how to find one.
func loadEnv(name string) (*state.Env, error) {
	env, err := state.Load(name)
	if errors.Is(err, state.ErrNotFound) {
		return nil, &ui.Problem{What: fmt.Sprintf("No environment named %s", name), Fix: "regent ls"}
	}
	return env, err
}

func createCmd() *cobra.Command {
	var (
		profile     string
		cpus        int
		memory      string
		dns         string
		mounts      []string
		noTailscale bool
		agents      string
	)
	cmd := &cobra.Command{
		Use:     "create NAME",
		Short:   "Create an environment, enroll it in the tailnet and register it as a Rex host",
		Example: "  regent create dev\n  regent create api --agents claude,codex --mount ~/code/api:ro",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			name := args[0]
			if err := state.ValidName(name); err != nil {
				return &ui.Problem{What: err.Error()}
			}
			if _, err := state.Load(name); err == nil {
				return &ui.Problem{What: fmt.Sprintf("Environment %s already exists", name), Fix: fmt.Sprintf("regent start %s, or regent rm %s", name, name)}
			}
			if _, exists, _ := container.Inspect(ctx, state.ContainerName(name)); exists {
				return &ui.Problem{What: fmt.Sprintf("A container named %s exists, but regent doesn't know it", state.ContainerName(name)),
					Fix: "container delete --force " + state.ContainerName(name)}
			}
			prof, err := profiles.Get(profile)
			if err != nil {
				return &ui.Problem{What: err.Error()}
			}
			if !container.SystemRunning(ctx) {
				return &ui.Problem{What: "Apple container services aren't running", Fix: "container system start"}
			}

			// Fail before creating anything if Tailscale is wanted but no key is configured.
			var key authkey.Source
			if !noTailscale {
				var ok bool
				if key, ok = authkey.Find(ctx); !ok {
					return noAuthKeyProblem()
				}
			}

			volumes, err := parseMounts(mounts)
			if err != nil {
				return err
			}

			if !quiet {
				ui.Header("create "+name, fmt.Sprintf("%s · %d CPU · %s", prof.Name, cpus, memory))
			}
			agentIDs, err := chooseAgents(agents, cmd.Flags().Changed("agents"), name)
			if err != nil {
				return err
			}
			features, err := profiles.Resolve(agentIDs)
			if err != nil {
				return err
			}
			if !quiet {
				fmt.Fprintln(os.Stderr)
			}
			started := time.Now()
			p := ui.New(progressMode())
			defer p.Stop()
			image, err := ensureImage(ctx, p, prof, features, dns)
			if err != nil {
				return err
			}

			env := &state.Env{
				Name: name, Profile: prof.Name, Backend: prof.Backend, Image: image,
				CPUs: cpus, Memory: memory, DNS: dns, Mounts: mounts, Agents: agentIDs,
				Tailscale: !noTailscale, Created: time.Now().UTC(),
			}
			pub, err := sshx.Keygen(ctx, name)
			if err != nil {
				return err
			}
			if err := env.Save(); err != nil {
				return err
			}
			sshx.ResetKnownHost(name)

			eg := p.Group("Environment", "Environment ready", false)
			t := eg.Add(fmt.Sprintf("Start %s", env.ContainerName())).Start()
			err = container.Run(ctx, container.RunOptions{
				Name: env.ContainerName(), Image: image, CPUs: cpus, Memory: memory, DNS: dns,
				// The default MTU (1280) is below what Tailscale's WireGuard packets need (1360).
				MTU: 1500,
				Env: map[string]string{
					"REGENT_AUTHORIZED_KEY": pub,
					"REGENT_TS_HOSTNAME":    env.ContainerName(),
					"REGENT_TS_TAGS":        strings.Join(tailnetTags, " "),
				},
				Labels:  map[string]string{"dev.regent.name": name, "dev.regent.profile": prof.Name},
				Volumes: volumes,
			})
			if err != nil {
				t.Fail("")
				return err
			}
			t.Done("")
			res, err := connect(ctx, p, eg, env, key, 5*time.Minute)
			if err != nil {
				return err
			}
			versions := checkAgents(ctx, p, env)
			p.Stop()
			res.print(env, time.Since(started), versions)
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&profile, "profile", "linux", "environment profile")
	f.IntVar(&cpus, "cpus", 4, "virtual CPUs")
	f.StringVar(&memory, "memory", "8G", "memory, e.g. 8G")
	f.StringVar(&dns, "dns", "1.1.1.1", "DNS server for the guest and image builds")
	f.StringArrayVar(&mounts, "mount", nil, "share a host directory: PATH[:GUEST_PATH][:ro] (agents can change a writable mount's files)")
	f.BoolVar(&noTailscale, "no-tailscale", false, "don't join the tailnet; reach the environment over ssh only")
	f.StringVar(&agents, "agents", "", "agents to install: IDs separated by commas, \"detected\" (those on this Mac) or \"none\"; default: your saved default, else ask (see regent agents ls)")
	return cmd
}

func noAuthKeyProblem() *ui.Problem {
	return &ui.Problem{
		What: "No Tailscale auth key is configured",
		Why:  "Create a reusable auth key tagged tag:regent at https://login.tailscale.com/admin/settings/keys, then store it one of these ways.",
		Fix: "export REGENT_TS_AUTHKEY_REF='op://Vault/Item/field'   (1Password; set OP_ACCOUNT if you have several)\n" +
			"export REGENT_TS_AUTHKEY_FILE=/path/to/key\n" +
			"security add-generic-password -s regent -a tailscale-authkey -w   (macOS Keychain)\n" +
			"or pass --no-tailscale for an ssh-only environment",
	}
}

func startCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "start NAME",
		Short: "Start a stopped environment and refresh its ssh and Rex host entries",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			env, err := loadEnv(args[0])
			if err != nil {
				return err
			}
			info, ok, err := container.Inspect(ctx, env.ContainerName())
			if err != nil {
				return err
			}
			if !ok {
				return &ui.Problem{What: fmt.Sprintf("The container %s is gone", env.ContainerName()),
					Fix: fmt.Sprintf("regent rm %s --yes && regent create %s", env.Name, env.Name)}
			}
			if !quiet {
				ui.Header("start "+env.Name, fmt.Sprintf("%s · %d CPU · %s", env.Profile, env.CPUs, env.Memory))
				fmt.Fprintln(os.Stderr)
			}
			started := time.Now()
			p := ui.New(progressMode())
			defer p.Stop()
			eg := p.Group("Environment", "Environment ready", false)
			if info.State != "running" {
				t := eg.Add("Start " + env.ContainerName()).Start()
				if err := container.Start(ctx, env.ContainerName()); err != nil {
					t.Fail("")
					return err
				}
				t.Done("")
			}
			var key authkey.Source
			if env.Tailscale {
				key, _ = authkey.Find(ctx) // only needed if the guest was never enrolled
			}
			res, err := connect(ctx, p, eg, env, key, 2*time.Minute)
			if err != nil {
				return err
			}
			p.Stop()
			res.print(env, time.Since(started), nil)
			return nil
		},
	}
}

type connectResult struct {
	sessionID string
	endpoints []string
}

// print writes the result summary to stdout: the full block (design option A) or one
// line plus the next commands (option C, --quiet).
func (r connectResult) print(env *state.Env, took time.Duration, versions [][2]string) {
	t := ui.Stdout
	if quiet {
		where := ""
		if env.TailnetURL != "" {
			where = " " + t.Dim("·") + " " + env.TailnetURL
		}
		fmt.Printf("%s %s ready %s%s\n", t.Paint(ui.Success, t.G(ui.GDone)), t.Bold(env.Name), t.Dim("("+took.Round(100*time.Millisecond).String()+")"), where)
		fmt.Printf("  %s   %s\n", t.Paint(ui.Accent, "regent ssh "+env.Name), t.Dim("rex -S "+env.Name+" ls"))
		return
	}
	fmt.Printf("\n%s  %s is a Rex host\n", t.Paint(ui.Success, t.Bold("Ready")), t.Bold(env.Name))
	if env.TailnetURL != "" {
		fmt.Printf("  %s  Add Remote Host… %s\n", t.Dim("Rex.app"), env.TailnetURL)
	}
	fmt.Printf("  %s  %s\n", t.Dim("CLI    "), t.Paint(ui.Accent, "rex -S "+env.Name+" ls"))
	fmt.Printf("  %s  regent ssh %s\n", t.Dim("Shell  "), env.Name)
	if len(versions) > 0 {
		fmt.Printf("\n%s  %s\n", t.Bold("Agents"), t.Dim("log in inside the environment; regent never copies logins from your Mac"))
		for _, v := range versions {
			fmt.Printf("  %-16s %s\n", v[0], v[1])
		}
	}
}

// connect brings an environment that is running to the point where Rex can reach it:
// fresh ssh config for its current IP, Tailscale enrollment if needed, and the Rex host.
// The ssh step joins eg (the Environment group); the rest form the Network group.
func connect(ctx context.Context, p *ui.Progress, eg *ui.Group, env *state.Env, key authkey.Source, httpsTimeout time.Duration) (connectResult, error) {
	var res connectResult
	t := eg.Add("Connect over ssh").Start()
	ip, err := container.WaitIP(ctx, env.ContainerName(), 15*time.Second)
	if err != nil {
		t.Fail("")
		return res, err
	}
	if added, err := sshx.EnsureInclude(); err != nil {
		t.Fail("")
		return res, err
	} else if added {
		p.Logf("Added %q to the top of ~/.ssh/config (backup: ~/.ssh/config.before-regent)", sshx.IncludeLine)
	}
	if err := sshx.WriteConfig(env.Name, ip); err != nil {
		t.Fail("")
		return res, err
	}
	t.Detail("waiting for sshd at " + ip)
	if err := sshx.WaitReady(ctx, env.Name, 30*time.Second); err != nil {
		t.Fail("")
		return res, err
	}
	t.Done(ip)

	ng := p.Group("Network", "Reachable from Rex", false)
	if env.Tailscale {
		t := ng.Add("Join tailnet").Start()
		if rex.Enrolled(ctx, env.Name) {
			t.Done("already joined")
		} else {
			if key.Kind == "" {
				t.Fail("no auth key")
				return res, noAuthKeyProblem()
			}
			t.Detail("auth key from " + key.Kind)
			r, err := key.Open(ctx)
			if err != nil {
				t.Fail("")
				return res, err
			}
			err = rex.Enroll(ctx, env.Name, env.ContainerName(), tailnetTags, r)
			if cerr := r.Close(); err == nil && cerr != nil {
				err = fmt.Errorf("reading the auth key from %s: %w", key, cerr)
			}
			if err != nil {
				t.Fail("")
				return res, &ui.Problem{
					What: "Tailscale enrollment failed",
					Why:  err.Error() + "\nThe environment is running and reachable over ssh.",
					Fix:  fmt.Sprintf("check the key is valid, reusable and tagged %s, then: regent start %s", strings.Join(tailnetTags, ","), env.Name),
				}
			}
			t.Done(strings.Join(tailnetTags, ","))
		}

		t = ng.Add("Tailnet HTTPS certificate").Start()
		st, err := rex.WaitHTTPS(ctx, env.Name, httpsTimeout, func(s string) { t.Detail(s) })
		if err != nil {
			t.Skip("not ready yet; Rex uses ssh until it is")
		} else {
			t.Done(st.DNSName)
		}
		if st != nil && st.DNSName != "" {
			env.TailnetURL = "https://" + st.DNSName
			if err := env.Save(); err != nil {
				return res, err
			}
		}
		if env.TailnetURL != "" {
			res.endpoints = append(res.endpoints, env.TailnetURL)
		}
	}
	res.endpoints = append(res.endpoints, "ssh://"+env.ContainerName())

	t = ng.Add("Register Rex host").Start()
	if err := rex.AddHost(ctx, env.Name, res.endpoints...); err != nil {
		t.Fail("")
		return res, err
	}
	sid, err := rex.EnsureSession(ctx, env.Name, env.Name)
	if err != nil {
		t.Fail("")
		return res, err
	}
	t.Done(env.Name)
	res.sessionID = sid
	return res, nil
}

func stopCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "stop NAME",
		Short: "Stop an environment (its disk, Rex sessions and tailnet node are kept)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			env, err := loadEnv(args[0])
			if err != nil {
				return err
			}
			p := ui.New(progressMode())
			defer p.Stop()
			t := p.Add("Stop " + env.ContainerName()).Start()
			if err := container.Stop(cmd.Context(), env.ContainerName()); err != nil {
				t.Fail("")
				return err
			}
			t.Done("")
			return nil
		},
	}
}

func rmCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "rm NAME",
		Short: "Delete an environment, its tailnet node, Rex host, ssh config and keys",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			name := args[0]
			env, err := loadEnv(name)
			if err != nil {
				return err
			}
			if !yes {
				if err := confirmByName(env); err != nil {
					return err
				}
			}
			p := ui.New(progressMode())
			defer p.Stop()
			loggedOut := !env.Tailscale
			if env.Tailscale {
				t := p.Add("Sign out of the tailnet").Start()
				if info, ok, _ := container.Inspect(ctx, env.ContainerName()); ok && info.State == "running" && rex.Logout(ctx, name) == nil {
					loggedOut = true
					t.Done("")
				} else {
					t.Skip("not running")
				}
			}
			t := p.Add("Delete " + env.ContainerName()).Start()
			if _, ok, _ := container.Inspect(ctx, env.ContainerName()); ok {
				if err := container.Delete(ctx, env.ContainerName()); err != nil {
					t.Fail("")
					return err
				}
			}
			t.Done("")
			t = p.Add("Remove Rex host, ssh config and keys").Start()
			_ = rex.RemoveHost(ctx, name)
			if err := sshx.RemoveConfig(name); err != nil {
				t.Fail("")
				return err
			}
			if err := state.Remove(name); err != nil {
				t.Fail("")
				return err
			}
			t.Done("")
			p.Stop()
			if env.Tailscale {
				// Logging out expires the node key but leaves the device listed; deleting it
				// needs the Tailscale API (planned: OAuth client).
				msg := fmt.Sprintf("The tailnet device %s is still listed", env.ContainerName())
				if !loggedOut {
					msg = fmt.Sprintf("Couldn't sign %s out of the tailnet", env.ContainerName())
				}
				ui.Callout(ui.Warning, msg, "delete it at https://login.tailscale.com/admin/machines, or a new "+name+" gets a -1 suffix")
			}
			if env.TailnetURL != "" {
				ui.Callout(ui.Info, "If you added "+env.TailnetURL+" in Rex.app, remove that host there too.", "")
			}
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "don't ask for confirmation (for scripts)")
	return cmd
}

// confirmByName asks the user to type the environment's name before deleting it.
func confirmByName(env *state.Env) error {
	if !interactive() {
		return &ui.Problem{What: "Deleting an environment needs confirmation", Fix: fmt.Sprintf("regent rm %s --yes", env.Name)}
	}
	t := ui.Stderr
	fmt.Fprintf(os.Stderr, "%s This deletes %s: its disk, Rex host and ssh keys.\n", t.Paint(ui.Warning, t.Bold(t.G(ui.GWarning))), t.Bold(env.Name))
	fmt.Fprintln(os.Stderr, "  Agent logins inside it are lost.")
	fmt.Fprintf(os.Stderr, "\nType %s to confirm: ", t.Bold(env.Name))
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != env.Name {
		return &ui.Problem{What: "Not deleted", Why: "The name didn't match."}
	}
	fmt.Fprintln(os.Stderr)
	return nil
}

func sshCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "ssh NAME [-- COMMAND...]",
		Short: "Open a shell (or run a command) in an environment over ssh",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			env, err := loadEnv(args[0])
			if err != nil {
				return err
			}
			sshPath, err := lookPath("ssh")
			if err != nil {
				return err
			}
			argv := []string{"ssh"}
			if fi, err := os.Stdin.Stat(); err == nil && fi.Mode()&os.ModeCharDevice != 0 {
				argv = append(argv, "-t")
			}
			argv = append(argv, env.ContainerName())
			argv = append(argv, args[1:]...)
			return syscallExec(sshPath, argv)
		},
	}
}

// parseMounts turns PATH[:GUEST_PATH][:ro] into container -v specs.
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

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, strings.TrimPrefix(p, "~"))
	}
	return p
}

// sshExecLogin runs a command in a login shell in the environment, so PATH includes
// user-installed tools and mise shims (as in a Rex session).
func sshExecLogin(ctx context.Context, name, command string) (string, error) {
	return sshx.Exec(ctx, name, nil, "bash -lc "+shellQuote(command))
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
