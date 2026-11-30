package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/charmbracelet/huh"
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
			tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "ID\tNAME\tON THIS MAC\tDEFAULT")
			for _, f := range profiles.Agents() {
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", f.ID, f.Name, yes(profiles.IsDetected(f)), yes(def[f.ID]))
			}
			if err := tw.Flush(); err != nil {
				return err
			}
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

func yes(b bool) string {
	if b {
		return "yes"
	}
	return "-"
}

// chooseAgents decides which agents a new environment gets:
// the --agents flag, else the saved default, else ask (in a terminal), else none.
func chooseAgents(flag string, flagSet bool, envName string) ([]string, error) {
	if flagSet {
		return profiles.ParseList(flag)
	}
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	if cfg.Create.Agents != nil {
		ids := *cfg.Create.Agents
		step("agents: %s (your default; change with --agents or regent agents default)", profiles.Names(ids))
		return ids, nil
	}
	if !interactive() {
		step("agents: none (no default set and no terminal to ask; use --agents or regent agents default)")
		return []string{}, nil
	}
	ids, err := promptAgents(envName)
	if err != nil {
		return nil, err
	}
	step("agents: %s", profiles.Names(ids))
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
	).WithOutput(os.Stderr)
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
