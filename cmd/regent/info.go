package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/frkcn/regent/internal/authkey"
	"github.com/frkcn/regent/internal/container"
	"github.com/frkcn/regent/internal/execx"
	"github.com/frkcn/regent/internal/sshx"
	"github.com/frkcn/regent/internal/state"
	"github.com/frkcn/regent/internal/ui"
)

// envRow is an environment plus its live container state: what ls, ls --json and the
// dashboard show.
type envRow struct {
	Name       string    `json:"name"`
	State      string    `json:"state"`
	IP         string    `json:"ip,omitempty"`
	Profile    string    `json:"profile"`
	Agents     []string  `json:"agents"`
	Tailscale  bool      `json:"tailscale"`
	TailnetURL string    `json:"tailnet_url,omitempty"`
	CPUs       int       `json:"cpus"`
	Memory     string    `json:"memory"`
	Image      string    `json:"image"`
	Mounts     []string  `json:"mounts"`
	Created    time.Time `json:"created"`
}

func listRows(ctx context.Context) ([]envRow, error) {
	envs, err := state.List()
	if err != nil {
		return nil, err
	}
	rows := []envRow{}
	for _, e := range envs {
		r := envRow{Name: e.Name, State: "missing", Profile: e.Profile, Agents: e.Agents, Tailscale: e.Tailscale,
			TailnetURL: e.TailnetURL, CPUs: e.CPUs, Memory: e.Memory, Image: e.Image, Mounts: e.Mounts, Created: e.Created}
		if r.Agents == nil {
			r.Agents = []string{}
		}
		if r.Mounts == nil {
			r.Mounts = []string{}
		}
		if info, ok, _ := container.Inspect(ctx, e.ContainerName()); ok {
			r.State, r.IP = info.State, info.IP
		}
		rows = append(rows, r)
	}
	return rows, nil
}

func stateText(t ui.Theme, s string) string {
	switch s {
	case "running":
		return t.Paint(ui.Success, "● running")
	case "missing":
		return t.Paint(ui.Error, t.G(ui.GFailed)+" missing")
	default:
		return t.Dim("○ " + s)
	}
}

func lsCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:     "ls",
		Aliases: []string{"list"},
		Short:   "List environments",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			rows, err := listRows(cmd.Context())
			if err != nil {
				return err
			}
			if asJSON {
				enc := json.NewEncoder(os.Stdout)
				enc.SetIndent("", "  ")
				return enc.Encode(rows)
			}
			t := ui.Stdout
			if len(rows) == 0 {
				fmt.Println("No environments.")
				ui.Callout(ui.Info, "Create one with "+ui.Stderr.Paint(ui.Accent, "regent create NAME"), "")
				return nil
			}
			var table [][]string
			for _, r := range rows {
				ag := strings.Join(r.Agents, ",")
				if ag == "" {
					ag = "–"
				}
				ip := r.IP
				if ip == "" {
					ip = "–"
				}
				ts := "off"
				if r.Tailscale {
					ts = strings.TrimPrefix(r.TailnetURL, "https://")
					if ts == "" {
						ts = "pending"
					}
				}
				table = append(table, []string{t.Bold(r.Name), stateText(t, r.State), ip, ag, ts, fmt.Sprint(r.CPUs), r.Memory})
			}
			ui.Table(os.Stdout, t, []string{"NAME", "STATE", "IP", "AGENTS", "TAILNET", "CPU", "MEM"}, table)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON (stable schema) for scripts and agents")
	return cmd
}

type checkResult struct {
	Group    string `json:"group"`
	Label    string `json:"label"`
	OK       bool   `json:"ok"`
	Required bool   `json:"required"`
	Fix      string `json:"fix,omitempty"`
}

func doctorCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check that everything regent needs is installed and set up",
		Long: "Check that everything regent needs is installed and set up.\n\n" +
			"Missing requirements (container, rex, ssh) make doctor fail. Tailscale checks are\n" +
			"warnings, because environments created with --no-tailscale work without them.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			var checks []checkResult
			add := func(group string, required, ok bool, label, fix string) {
				checks = append(checks, checkResult{Group: group, Label: label, OK: ok, Required: required, Fix: fix})
			}
			add("Required", true, execx.Has("container"), "Apple container CLI installed", "brew install container")
			add("Required", true, container.SystemRunning(ctx), "container services running", "container system start")
			add("Required", true, execx.Has("rex"), "rex CLI installed", "install Rex from https://www.superlogical.com/rex")
			add("Required", true, execx.Has("ssh") && execx.Has("ssh-keygen"), "ssh and ssh-keygen available", "install OpenSSH")
			add("Required", false, sshx.HasInclude(), "~/.ssh/config includes regent's host entries", "added automatically by the first regent create")
			if src, ok := authkey.Find(ctx); ok {
				add("Tailscale", false, true, "auth key from "+src.String(), "")
				if src.Kind == "1password" {
					add("Tailscale", false, opWorks(ctx), "1Password CLI can reach the 1Password app",
						"turn on 1Password › Settings › Developer › Integrate with 1Password CLI, let your terminal app access 1Password's data (Privacy & Security), and set OP_ACCOUNT if you have several accounts")
				}
			} else {
				add("Tailscale", false, false, "no auth key configured", "see regent create --help, or use --no-tailscale")
			}
			add("Tailscale", false, tailscaleRunning(ctx), "Tailscale running on this Mac", "open Tailscale.app; until then Rex here uses the ssh endpoint")

			failed, warned := 0, 0
			for _, c := range checks {
				if !c.OK && c.Required {
					failed++
				} else if !c.OK {
					warned++
				}
			}
			if asJSON {
				enc := json.NewEncoder(os.Stdout)
				enc.SetIndent("", "  ")
				if err := enc.Encode(map[string]any{"ok": failed == 0, "warnings": warned, "checks": checks}); err != nil {
					return err
				}
			} else {
				t := ui.Stdout
				group := ""
				for _, c := range checks {
					if c.Group != group {
						group = c.Group
						note := ""
						if group == "Tailscale" {
							note = "  " + t.Dim("optional · skip with --no-tailscale")
						}
						if group != "Required" {
							fmt.Println()
						}
						fmt.Printf("%s%s\n", t.Bold(group), note)
					}
					switch {
					case c.OK:
						fmt.Printf("  %s %s\n", t.Paint(ui.Success, t.G(ui.GDone)), c.Label)
					case c.Required:
						fmt.Printf("  %s %s\n    %s %s\n", t.Paint(ui.Error, t.G(ui.GFailed)), c.Label, t.Dim(t.G(ui.GArrow)), t.Dim(c.Fix))
					default:
						fmt.Printf("  %s %s\n    %s %s\n", t.Paint(ui.Warning, t.Bold(t.G(ui.GWarning))), c.Label, t.Dim(t.G(ui.GArrow)), t.Dim(c.Fix))
					}
				}
				fmt.Println()
				switch {
				case failed > 0:
				case warned > 0:
					fmt.Printf("%s, with %d warning(s).\n", t.Paint(ui.Success, t.Bold("Ready")), warned)
				default:
					fmt.Printf("%s. All checks passed.\n", t.Paint(ui.Success, t.Bold("Ready")))
				}
			}
			if failed > 0 {
				return &ui.Problem{What: fmt.Sprintf("%d required check(s) failed", failed), Fix: "fix the items marked " + ui.Stderr.G(ui.GFailed) + " above, then run regent doctor again"}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON for scripts and agents")
	return cmd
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
