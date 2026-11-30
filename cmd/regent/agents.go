package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/charmbracelet/huh"
	"github.com/charmbracelet/lipgloss"
	"github.com/spf13/cobra"

	"github.com/frkcn/regent/internal/config"
	"github.com/frkcn/regent/internal/state"
	"github.com/frkcn/regent/internal/ui"
	"github.com/frkcn/regent/profiles"
)

func agentsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "agents",
		Short: "List the agents regent can install, and set the default selection",
		Long: `Agents are optional add-ons installed into an environment's image: Claude Code,
Codex, opencode, pi, Antigravity CLI. Each selection is built into an image once and reused.

Regent never copies agent logins or API keys from your Mac. Log in inside the
environment (claude, codex login, ...).`,
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "ls",
		Short: "List available agents, which are on this Mac, and the default selection",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return err
			}
			def := map[string]bool{}
			if cfg.Create.Agents != nil {
				for _, id := range *cfg.Create.Agents {
					def[id] = true
				}
			}
			t := ui.Stdout
			var rows [][]string
			for _, f := range profiles.Agents() {
				on, d := t.Dim("–"), t.Dim("–")
				if profiles.IsDetected(f) {
					on = t.Paint(ui.Success, t.G(ui.GDone))
				}
				if def[f.ID] {
					d = t.Paint(ui.Success, t.G(ui.GDone))
				}
				rows = append(rows, []string{t.Bold(f.ID), f.Name, on, d})
			}
			ui.Table(os.Stdout, t, []string{"ID", "NAME", "ON THIS MAC", "DEFAULT"}, rows)
			if cfg.Create.Agents == nil {
				fmt.Println("\nNo default yet: regent create will ask. Set one with: regent agents default ID,ID|detected|none")
			}
			return nil
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "default [ID,ID... | detected | none]",
		Short: "Show or set the agents installed in new environments",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return err
			}
			if len(args) == 0 {
				if cfg.Create.Agents == nil {
					fmt.Println("not set (regent create will ask)")
				} else {
					fmt.Println(profiles.Names(*cfg.Create.Agents))
				}
				return nil
			}
			ids, err := profiles.ParseList(args[0])
			if err != nil {
				return err
			}
			cfg.Create.Agents = &ids
			if err := cfg.Save(); err != nil {
				return err
			}
			fmt.Printf("Default agents: %s (saved in %s)\n", profiles.Names(ids), config.Path())
			return nil
		},
	})
	return cmd
}

// chooseAgents decides which agents a new environment gets:
// the --agents flag, else the saved default, else ask (in a terminal), else none.
func chooseAgents(flag string, flagSet bool, envName string) ([]string, error) {
	if flagSet {
		ids, err := profiles.ParseList(flag)
		if err != nil {
			return nil, &ui.Problem{What: err.Error(), Fix: "regent agents ls"}
		}
		agentsLine(ids, "")
		return ids, nil
	}
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	if cfg.Create.Agents != nil {
		ids := *cfg.Create.Agents
		agentsLine(ids, "your default")
		return ids, nil
	}
	if !interactive() {
		agentsLine(nil, "no default and no terminal to ask; use --agents")
		return []string{}, nil
	}
	ids, err := promptAgents(envName)
	if err != nil {
		return nil, err
	}
	agentsLine(ids, "")
	return ids, nil
}

func interactive() bool {
	for _, f := range []*os.File{os.Stdin, os.Stderr} {
		fi, err := f.Stat()
		if err != nil || fi.Mode()&os.ModeCharDevice == 0 {
			return false
		}
	}
	return true
}

// promptAgents shows a checklist: arrows (or j/k) move, space toggles, enter confirms.
func promptAgents(envName string) ([]string, error) {
	var options []huh.Option[string]
	selected := []string{}
	for _, f := range profiles.Agents() {
		label := f.Name
		if profiles.IsDetected(f) {
			label += "  (on this Mac)"
			selected = append(selected, f.ID)
		}
		options = append(options, huh.NewOption(label, f.ID))
	}
	remember := true
	form := huh.NewForm(
		huh.NewGroup(
			huh.NewMultiSelect[string]().
				Title("Agents to install in "+envName).
				Description("↑/↓ move · space toggle · ctrl+a all · enter confirm. Agents found on this Mac are pre-selected.").
				Options(options...).
				Value(&selected),
			huh.NewConfirm().
				Title("Use this selection for future environments?").
				Description("Saved in "+config.Path()+"; change it later with: regent agents default").
				Affirmative("Yes").
				Negative("No, just this once").
				Value(&remember),
		),
	).WithOutput(os.Stderr).WithTheme(huhTheme())
	if err := form.Run(); err != nil {
		if errors.Is(err, huh.ErrUserAborted) {
			return nil, errors.New("cancelled")
		}
		return nil, err
	}
	if selected == nil {
		selected = []string{}
	}
	if remember {
		cfg, err := config.Load()
		if err != nil {
			return nil, err
		}
		cfg.Create.Agents = &selected
		if err := cfg.Save(); err != nil {
			return nil, err
		}
	}
	return selected, nil
}

// checkAgents runs each installed agent's version command in the environment, as one
// progress task, and returns (name, version) pairs.
func checkAgents(ctx context.Context, p *ui.Progress, env *state.Env) [][2]string {
	feats, err := profiles.Resolve(env.Agents)
	if err != nil || len(env.Agents) == 0 {
		return nil
	}
	t := p.Add("Check agents").Start()
	var out [][2]string
	bad := 0
	for _, f := range feats {
		if f.Hidden {
			continue
		}
		t.Detail(f.Name)
		v, err := sshExecLogin(ctx, env.Name, f.Version)
		if err != nil {
			bad++
			v = "not working: " + firstLine(err.Error())
		}
		out = append(out, [2]string{f.Name, firstLine(v)})
	}
	if bad > 0 {
		t.Fail(fmt.Sprintf("%d not working", bad))
	} else {
		t.Done(fmt.Sprintf("%d ready", len(out)))
	}
	return out
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	return s
}

// agentsLine reports the agent selection under the header.
func agentsLine(ids []string, note string) {
	t := ui.Stderr
	if note != "" {
		note = "  " + t.Dim("("+note+")")
	}
	if quiet {
		fmt.Fprintf(os.Stderr, "%s agents: %s%s\n", t.Paint(ui.Success, t.G(ui.GDone)), profiles.Names(ids), note)
		return
	}
	fmt.Fprintf(os.Stderr, "  %s  %s%s\n", t.Dim("agents"), profiles.Names(ids), note)
}

// huhTheme styles the picker with Regent's roles (ANSI indexes, so it follows the
// terminal's palette like the rest of the output).
func huhTheme() *huh.Theme {
	th := huh.ThemeBase()
	accent := lipgloss.Color(ui.ANSIIndex(ui.Accent))
	success := lipgloss.Color(ui.ANSIIndex(ui.Success))
	muted := lipgloss.Color(ui.ANSIIndex(ui.Muted))
	th.Focused.Base = th.Focused.Base.BorderForeground(accent)
	th.Focused.Title = th.Focused.Title.Foreground(accent).Bold(true)
	th.Focused.Description = th.Focused.Description.Foreground(muted)
	th.Focused.MultiSelectSelector = th.Focused.MultiSelectSelector.Foreground(accent).SetString("› ")
	th.Focused.SelectSelector = th.Focused.SelectSelector.Foreground(accent).SetString("› ")
	th.Focused.SelectedPrefix = th.Focused.SelectedPrefix.Foreground(success).SetString("✓ ")
	th.Focused.UnselectedPrefix = th.Focused.UnselectedPrefix.Foreground(muted).SetString("○ ")
	th.Focused.UnselectedOption = th.Focused.UnselectedOption.Foreground(muted)
	th.Focused.FocusedButton = th.Focused.FocusedButton.Background(accent).Foreground(lipgloss.Color("0"))
	th.Focused.BlurredButton = th.Focused.BlurredButton.Foreground(muted)
	th.Blurred = th.Focused
	th.Blurred.Base = th.Blurred.Base.BorderForeground(muted)
	th.Blurred.Title = th.Blurred.Title.Foreground(muted)
	th.Help.ShortKey = th.Help.ShortKey.Foreground(muted)
	th.Help.ShortDesc = th.Help.ShortDesc.Foreground(muted)
	return th
}
