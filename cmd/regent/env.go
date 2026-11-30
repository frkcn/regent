package main

import (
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
	"github.com/frkcn/regent/profiles"
)

// Tag every environment's tailnet node carries. Lock it down in the tailnet policy file.
var tailnetTags = []string{"tag:regent"}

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
		Use:   "create NAME",
		Short: "Create an environment, enroll it in the tailnet and register it as a Rex host",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			name := args[0]
			if err := state.ValidName(name); err != nil {
				return err
			}
			if _, err := state.Load(name); err == nil {
				return fmt.Errorf("environment %s already exists (regent start %s, or regent rm %s)", name, name, name)
			}
			if _, exists, _ := container.Inspect(ctx, state.ContainerName(name)); exists {
				return fmt.Errorf("a container named %s already exists but regent doesn't know it; remove it with: container delete --force %s", state.ContainerName(name), state.ContainerName(name))
			}
			prof, err := profiles.Get(profile)
			if err != nil {
				return err
			}
			if !container.SystemRunning(ctx) {
				return errors.New("container services are not running; start them with: container system start")
			}

			// Fail before creating anything if Tailscale is wanted but no key is configured.
			var key authkey.Source
			if !noTailscale {
				var ok bool
				if key, ok = authkey.Find(ctx); !ok {
					return errors.New(authkey.Help)
				}
			}

			volumes, err := parseMounts(mounts)
			if err != nil {
				return err
			}

			agentIDs, err := chooseAgents(agents, cmd.Flags().Changed("agents"), name)
			if err != nil {
				return err
			}
			features, err := profiles.Resolve(agentIDs)
			if err != nil {
				return err
			}
			image, err := ensureImage(ctx, prof, features, dns)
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

			step("starting %s (%s, %d CPUs, %s)", env.ContainerName(), image, cpus, memory)
			t0 := time.Now()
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
				return err
			}
			step("started in %s", time.Since(t0).Round(100*time.Millisecond))
			if err := connect(ctx, env, key, 5*time.Minute); err != nil {
				return err
			}
			if len(agentIDs) > 0 {
				fmt.Println("\nAgents (log in to each inside the environment; regent never copies logins from your Mac):")
				agentVersions(cmd, env)
			}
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

func startCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "start NAME",
		Short: "Start a stopped environment and refresh its ssh and Rex host entries",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			env, err := state.Load(args[0])
			if err != nil {
				return err
			}
			info, ok, err := container.Inspect(ctx, env.ContainerName())
			if err != nil {
				return err
			}
			if !ok {
				return fmt.Errorf("container %s is gone; recreate with: regent rm %s && regent create %s", env.ContainerName(), env.Name, env.Name)
			}
			if info.State != "running" {
				step("starting %s", env.ContainerName())
				if err := container.Start(ctx, env.ContainerName()); err != nil {
					return err
				}
			}
			var key authkey.Source
			if env.Tailscale {
				key, _ = authkey.Find(ctx) // only needed if the guest was never enrolled
			}
			return connect(ctx, env, key, 2*time.Minute)
		},
	}
}

// connect brings an environment that is running to the point where Rex can reach it:
// fresh ssh config for its current IP, Tailscale enrollment if needed, and the Rex host.
func connect(ctx context.Context, env *state.Env, key authkey.Source, httpsTimeout time.Duration) error {
	ip, err := container.WaitIP(ctx, env.ContainerName(), 15*time.Second)
	if err != nil {
		return err
	}
	if added, err := sshx.EnsureInclude(); err != nil {
		return err
	} else if added {
		step("added %q to the top of ~/.ssh/config (backup: ~/.ssh/config.before-regent)", sshx.IncludeLine)
	}
	if err := sshx.WriteConfig(env.Name, ip); err != nil {
		return err
	}
	if err := sshx.WaitReady(ctx, env.Name, 30*time.Second); err != nil {
		return err
	}
	step("ssh ready at %s (ssh %s)", ip, env.ContainerName())

	endpoints := []string{}
	if env.Tailscale {
		if !rex.Enrolled(ctx, env.Name) {
			if key.Kind == "" {
				return errors.New("environment is not enrolled in the tailnet yet.\n" + authkey.Help)
			}
			step("joining the tailnet as %s (auth key from %s)", strings.Join(tailnetTags, ","), key.Kind)
			r, err := key.Open(ctx)
			if err != nil {
				return err
			}
			err = rex.Enroll(ctx, env.Name, env.ContainerName(), tailnetTags, r)
			if cerr := r.Close(); err == nil && cerr != nil {
				err = fmt.Errorf("reading auth key from %s: %w", key, cerr)
			}
			if err != nil {
				return err
			}
		}
		st, err := rex.WaitHTTPS(ctx, env.Name, httpsTimeout, func(s string) { step("%s", s) })
		if err != nil {
			warn("%v; Rex will use ssh until it is ready (run regent start %s again later)", err, env.Name)
		}
		if st != nil && st.DNSName != "" {
			env.TailnetURL = "https://" + st.DNSName
			if err := env.Save(); err != nil {
				return err
			}
		}
		if env.TailnetURL != "" {
			endpoints = append(endpoints, env.TailnetURL)
		}
	}
	endpoints = append(endpoints, "ssh://"+env.ContainerName())
	if err := rex.AddHost(ctx, env.Name, endpoints...); err != nil {
		return err
	}
	sid, err := rex.EnsureSession(ctx, env.Name, env.Name)
	if err != nil {
		return err
	}
	step("rex host %q -> %s", env.Name, strings.Join(endpoints, ", "))
	fmt.Printf("\nReady. Session %s on host %s.\n", sid, env.Name)
	if env.TailnetURL != "" {
		fmt.Printf("  Rex.app:  Add Remote Host… %s\n", env.TailnetURL)
	}
	fmt.Printf("  CLI:      rex -S %s ls\n  Shell:    regent ssh %s\n", env.Name, env.Name)
	return nil
}

func stopCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "stop NAME",
		Short: "Stop an environment (its disk, Rex sessions' state and tailnet node are kept)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			env, err := state.Load(args[0])
			if err != nil {
				return err
			}
			step("stopping %s", env.ContainerName())
			return container.Stop(cmd.Context(), env.ContainerName())
		},
	}
}

func rmCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "rm NAME",
		Short: "Delete an environment, its tailnet node, Rex host, ssh config and keys",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			name := args[0]
			env, err := state.Load(name)
			if err != nil {
				return err
			}
			loggedOut := !env.Tailscale
			if info, ok, _ := container.Inspect(ctx, env.ContainerName()); ok && info.State == "running" && env.Tailscale {
				if err := rex.Logout(ctx, name); err == nil {
					loggedOut = true
					step("signed %s out of the tailnet", env.ContainerName())
				}
			}
			step("deleting %s", env.ContainerName())
			if _, ok, _ := container.Inspect(ctx, env.ContainerName()); ok {
				if err := container.Delete(ctx, env.ContainerName()); err != nil {
					return err
				}
			}
			_ = rex.RemoveHost(ctx, name)
			if err := sshx.RemoveConfig(name); err != nil {
				return err
			}
			if err := state.Remove(name); err != nil {
				return err
			}
			if env.Tailscale {
				// Logging out expires the node key but leaves the device listed; deleting it
				// needs the Tailscale API (planned: OAuth client).
				if !loggedOut {
					warn("could not sign the node out")
				}
				fmt.Printf("Delete the device %s in https://login.tailscale.com/admin/machines, or a new %s will be named %s-1.\n", env.ContainerName(), name, env.ContainerName())
			}
			if env.TailnetURL != "" {
				fmt.Printf("Removed. If you added %s in Rex.app, remove that host there too.\n", env.TailnetURL)
			}
			return nil
		},
	}
}

func sshCmd() *cobra.Command {
	return &cobra.Command{
		Use:                "ssh NAME [-- COMMAND...]",
		Short:              "Open a shell (or run a command) in an environment over ssh",
		Args:               cobra.MinimumNArgs(1),
		DisableFlagParsing: false,
		RunE: func(cmd *cobra.Command, args []string) error {
			env, err := state.Load(args[0])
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
			return nil, fmt.Errorf("invalid --mount %q: want PATH[:GUEST_PATH][:ro]", s)
		}
		host, err := filepath.Abs(expandHome(parts[0]))
		if err != nil {
			return nil, err
		}
		if fi, err := os.Stat(host); err != nil || !fi.IsDir() {
			return nil, fmt.Errorf("--mount %q: not a directory", s)
		}
		guest := "/home/regent/" + filepath.Base(host)
		if len(parts) == 2 {
			guest = parts[1]
		}
		spec := host + ":" + guest
		if ro {
			spec += ":ro"
		} else {
			warn("%s is mounted read-write: anything in the environment can change those files on your Mac", host)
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

// ensureImage builds the profile's image unless an image for its current content exists.
func ensureImage(ctx context.Context, prof profiles.Profile, features []profiles.Feature, dns string) (string, error) {
	image, err := prof.Image(features)
	if err != nil {
		return "", err
	}
	if container.ImageExists(ctx, image) {
		return image, nil
	}
	_, hash, _ := strings.Cut(image, ":")
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(cache, "regent", "build", prof.Name+"-"+hash)
	if err := os.RemoveAll(dir); err != nil {
		return "", err
	}
	if err := prof.Extract(dir, features); err != nil {
		return "", err
	}
	var names []string
	for _, f := range features {
		names = append(names, f.Name)
	}
	if len(names) == 0 {
		names = []string{"no add-ons"}
	}
	step("building image %s with %s (once per selection; a few minutes)", image, strings.Join(names, ", "))
	if err := container.Build(ctx, dir, image, dns); err != nil {
		return "", err
	}
	return image, nil
}

// sshExecLogin runs a command in a login shell in the environment, so PATH includes
// user-installed tools and mise shims (as in a Rex session).
func sshExecLogin(ctx context.Context, name, command string) (string, error) {
	return sshx.Exec(ctx, name, nil, "bash -lc "+shellQuote(command))
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
