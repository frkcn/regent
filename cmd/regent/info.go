package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/frkcn/regent/internal/authkey"
	"github.com/frkcn/regent/internal/container"
	"github.com/frkcn/regent/internal/execx"
	"github.com/frkcn/regent/internal/sshx"
	"github.com/frkcn/regent/internal/state"
)

func lsCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "ls",
		Aliases: []string{"list"},
		Short:   "List environments",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			envs, err := state.List()
			if err != nil {
				return err
			}
			if len(envs) == 0 {
				fmt.Println("No environments. Create one with: regent create NAME")
				return nil
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "NAME\tSTATE\tIP\tTAILNET\tAGENTS\tCPUS\tMEMORY")
			for _, e := range envs {
				st, ip := "missing", "-"
				if info, ok, _ := container.Inspect(cmd.Context(), e.ContainerName()); ok {
					st = info.State
					if info.IP != "" {
						ip = info.IP
					}
				}
				ts := "off"
				if e.Tailscale {
					ts = e.TailnetURL
					if ts == "" {
						ts = "pending"
					}
				}
				ag := strings.Join(e.Agents, ",")
				if ag == "" {
					ag = "-"
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%d\t%s\n", e.Name, st, ip, ts, ag, e.CPUs, e.Memory)
			}
			return tw.Flush()
		},
	}
}

func doctorCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check that everything regent needs is installed and set up",
		Long: `Check that everything regent needs is installed and set up.

Missing requirements (container, rex, ssh) make doctor fail. Tailscale checks are
warnings, because environments created with --no-tailscale work without them.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			failed, warned := 0, 0
			check := func(ok bool, label, fix string) {
				if ok {
					fmt.Printf("  \033[32m✓\033[0m %s\n", label)
					return
				}
				failed++
				fmt.Printf("  \033[31m✗\033[0m %s\n      %s\n", label, fix)
			}
			advise := func(ok bool, label, fix string) {
				if ok {
					fmt.Printf("  \033[32m✓\033[0m %s\n", label)
					return
				}
				warned++
				fmt.Printf("  \033[33m!\033[0m %s\n      %s\n", label, strings.ReplaceAll(fix, "\n", "\n      "))
			}

			fmt.Println("Required")
			check(execx.Has("container"), "Apple container CLI installed", "brew install container")
			check(container.SystemRunning(ctx), "container services running", "container system start")
			check(execx.Has("rex"), "rex CLI installed", "install Rex from https://www.superlogical.com/rex")
			check(execx.Has("ssh") && execx.Has("ssh-keygen"), "ssh and ssh-keygen available", "install OpenSSH")
			advise(sshx.HasInclude(), "~/.ssh/config includes regent's host entries", "added automatically by the first regent create")

			fmt.Println("Tailscale (optional; skip with regent create --no-tailscale)")
			if src, ok := authkey.Find(ctx); ok {
				advise(true, "auth key from "+src.String(), "")
				if src.Kind == "1password" {
					advise(opWorks(ctx), "1Password CLI can reach the 1Password app",
						"turn on 1Password → Settings → Developer → Integrate with 1Password CLI,\n"+
							"allow your terminal app to access 1Password's data (Privacy & Security),\n"+
							"and set OP_ACCOUNT if you have several accounts")
				}
			} else {
				advise(false, "no auth key configured", strings.TrimPrefix(authkey.Help, "No Tailscale auth key is configured. "))
			}
			advise(tailscaleRunning(ctx), "Tailscale running on this Mac", "install and log in to Tailscale; until then Rex here uses the ssh endpoint")

			switch {
			case failed > 0:
				return fmt.Errorf("%d required check(s) failed", failed)
			case warned > 0:
				fmt.Printf("Ready, with %d warning(s).\n", warned)
			default:
				fmt.Println("All good.")
			}
			return nil
		},
	}
}

func opWorks(ctx context.Context) bool {
	return execx.Run(ctx, "op", "whoami") == nil || execx.Run(ctx, "op", "vault", "list") == nil
}

func tailscaleRunning(ctx context.Context) bool {
	for _, bin := range []string{"tailscale", "/Applications/Tailscale.app/Contents/MacOS/Tailscale"} {
		out, err := execx.Output(ctx, bin, "status", "--json")
		if err != nil {
			continue
		}
		var st struct{ BackendState string }
		return json.Unmarshal([]byte(out), &st) == nil && st.BackendState == "Running"
	}
	return false
}

func lookPath(name string) (string, error) { return exec.LookPath(name) }

func syscallExec(path string, argv []string) error { return syscall.Exec(path, argv, os.Environ()) }
