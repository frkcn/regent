package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/frkcn/regent/internal/env"
	"github.com/frkcn/regent/internal/run"
	"github.com/frkcn/regent/internal/sshconf"
	"github.com/frkcn/regent/internal/store"
	"github.com/frkcn/regent/internal/ui"
	"github.com/frkcn/regent/internal/vm/applecontainer"
	"github.com/frkcn/regent/profiles"
)

func (a *app) lsCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:     "ls",
		Aliases: []string{"list"},
		Short:   "List environments",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			rows, err := env.List(cmd.Context(), a.deps())
			if err != nil {
				return err
			}
			// On stderr, so ls --json stays parseable.
			if err := env.Unreadable(); err != nil {
				ui.Callout(ui.Warning, "Some records can't be read; those environments aren't listed", err.Error())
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
					ag = t.G(ui.GSkipped)
				}
				ip := r.IP
				if ip == "" {
					ip = t.G(ui.GSkipped)
				}
				ts := "off"
				if r.Tailscale {
					ts = strings.TrimPrefix(r.TailnetURL, "https://")
					if ts == "" {
						ts = "pending"
					}
				}
				if r.Desktop {
					if len(r.Agents) == 0 {
						ag = t.Dim("desktop")
					} else {
						ag += t.Dim(" +desktop")
					}
				}
				name := t.Bold(r.Name)
				if r.Protected {
					name += t.Dim(" protected")
				}
				table = append(table, []string{name, ui.StateText(t, r.State), ip, ag, ts, fmt.Sprint(r.CPUs), r.Memory})
			}
			ui.Table(os.Stdout, t, []string{"NAME", "STATE", "IP", "AGENTS", "TAILNET", "CPU", "MEM"}, table)
			var old []string
			for _, r := range rows {
				if r.Outdated {
					old = append(old, r.Name)
				}
			}
			if len(old) > 0 {
				ui.Callout(ui.Info, fmt.Sprintf("An older regent built the image of %s", strings.Join(old, ", ")),
					"regent reset NAME moves one to the new image (Linux keeps the home; macOS needs --wipe)")
			}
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

func (a *app) doctorCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check that everything regent needs is installed and set up",
		Long: "Check that everything regent needs is installed and set up.\n\n" +
			"Missing requirements (container, ssh) make doctor fail. The rest are warnings:\n" +
			"Rex and herdr are integrations regent uses when they're installed, and environments\n" +
			"created with --network ssh work without Tailscale.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			r := a.runner()
			vmb := applecontainer.Backend{R: r}
			var checks []checkResult
			add := func(group string, required, ok bool, label, fix string) {
				checks = append(checks, checkResult{Group: group, Label: label, OK: ok, Required: required, Fix: fix})
			}
			add("Required", true, run.Has("container"), "Apple container CLI installed", "brew install container")
			add("Required", true, vmb.Ready(ctx), "container services running", "container system start")
			add("Required", true, run.Has("ssh") && run.Has("ssh-keygen"), "ssh and ssh-keygen available", "install OpenSSH")
			add("Required", false, sshconf.Files{}.HasInclude(), "~/.ssh/config includes regent's host entries", "added automatically by the first regent create")
			add("Tailscale", false, tailscaleRunning(ctx, r), "Tailscale running on this Mac", "open Tailscale.app; until then Rex here uses the ssh endpoint")
			add("Integrations", false, useRex(), "Rex: environments are Rex hosts", "optional: install Rex from https://www.superlogical.com/rex")
			add("Integrations", false, useHerdr(), "herdr: environments are saved herdr machines", "optional: install herdr from https://herdr.dev")
			add("Integrations", false, skillInstalled(), "regent's skill installed for agents", "regent skill setup")
			if skillInstalled() && !skillCurrent() {
				add("Integrations", false, false, "regent's skill is from another regent version", "regent skill setup")
			}
			add("macOS", false, hasTart(), "Tart installed (macOS environments)", "regent setup macos")
			a.checkUpdates(ctx, add)
			if hasTart() {
				for _, n := range []string{"macos", "xcode"} {
					if p, err := profiles.Get(n); err == nil && hasImage(ctx, p.Base) {
						add("macOS", false, true, n+" image downloaded", "")
					}
				}
			}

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
							note = "  " + t.Dim("optional · skip with --network ssh")
						}
						if group == "macOS" {
							note = "  " + t.Dim("optional · only for macOS environments")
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

func tailscaleRunning(ctx context.Context, r run.Runner) bool {
	for _, bin := range []string{"tailscale", "/Applications/Tailscale.app/Contents/MacOS/Tailscale"} {
		out, err := r.Output(ctx, run.Command(bin, "status", "--json"))
		if err != nil {
			continue
		}
		var st struct{ BackendState string }
		return json.Unmarshal([]byte(out), &st) == nil && st.BackendState == "Running"
	}
	return false
}

// execProcess replaces regent with argv (used by regent ssh).
func execProcess(argv []string) error {
	path, err := exec.LookPath(argv[0])
	if err != nil {
		return err
	}
	return syscall.Exec(path, argv, os.Environ())
}

// checkUpdates adds doctor's Updates group: a newer release, and environments on an
// image an older regent built.
func (a *app) checkUpdates(ctx context.Context, add func(group string, required, ok bool, label, fix string)) {
	switch latest, err := latestRelease(ctx); {
	case version == "dev":
		add("Updates", false, true, "regent built from source (dev)", "")
	case os.Getenv("REGENT_NO_UPDATE_CHECK") != "":
		add("Updates", false, true, "regent "+version+" (update check off: REGENT_NO_UPDATE_CHECK)", "")
	case err != nil:
		add("Updates", false, false, "couldn't check for a new regent: "+err.Error(), "try again later")
	case newer(latest, version):
		add("Updates", false, false, fmt.Sprintf("regent %s is out (you have %s)", latest, version), "regent update")
	default:
		add("Updates", false, true, "regent "+version+" is the newest release", "")
	}
	envs, _ := store.List()
	var old []string
	for _, e := range envs {
		if env.ImageOutdated(e) {
			old = append(old, e.Name)
		}
	}
	if len(old) > 0 {
		add("Updates", false, false, "an older regent built the image of "+strings.Join(old, ", "),
			"regent reset NAME (Linux keeps the home; macOS needs --wipe)")
	}
}
