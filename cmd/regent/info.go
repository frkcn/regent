package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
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
			fmt.Fprintln(tw, "NAME\tSTATE\tIP\tTAILNET\tPROFILE\tCPUS\tMEMORY")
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
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%d\t%s\n", e.Name, st, ip, ts, e.Profile, e.CPUs, e.Memory)
			}
			return tw.Flush()
		},
	}
}

func doctorCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check that everything regent needs is installed and set up",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			bad := 0
			check := func(ok bool, label, fix string) {
				if ok {
					fmt.Printf("  \033[32m✓\033[0m %s\n", label)
					return
				}
				bad++
				fmt.Printf("  \033[31m✗\033[0m %s\n      %s\n", label, fix)
			}
			check(execx.Has("container"), "Apple container CLI installed", "brew install container")
			check(container.SystemRunning(ctx), "container services running", "container system start")
			check(execx.Has("rex"), "rex CLI installed", "install Rex from https://www.superlogical.com/rex")
			check(execx.Has("ssh") && execx.Has("ssh-keygen"), "ssh and ssh-keygen available", "install OpenSSH")
			check(sshx.HasInclude(), "~/.ssh/config includes regent's host entries", "added automatically on the first regent create")

			src, ok := authkey.Find(ctx)
			check(ok, "Tailscale auth key configured: "+src.String(), "see: regent create --help (or use --no-tailscale)")
			if ok && src.Kind == "1password" {
				check(opWorks(ctx), "1Password CLI can reach the 1Password app", "turn on Settings → Developer → Integrate with 1Password CLI; the terminal app needs access to 1Password's data (Privacy & Security); set OP_ACCOUNT if you have several accounts")
			}
			check(tailscaleRunning(ctx), "Tailscale running on this Mac", "install and log in to Tailscale, or Rex here will use the ssh endpoint")

			if bad > 0 {
				return fmt.Errorf("%d check(s) failed", bad)
			}
			fmt.Println("All good.")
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
