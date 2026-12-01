package main

import (
	"fmt"
	"os"

	"github.com/charmbracelet/huh"
	"github.com/charmbracelet/lipgloss"
	"github.com/spf13/cobra"

	"github.com/frkcn/regent/internal/store"
	"github.com/frkcn/regent/internal/ui"
	"github.com/frkcn/regent/profiles"
)

func (a *app) agentsCmd() *cobra.Command {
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
			cfg, err := store.LoadConfig()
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
				fmt.Println("\nNo default yet: regent create will ask. Set one with: regent config set agents ID,ID|detected|none")
			}
			return nil
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "default [ID,ID... | detected | none]",
		Short: "Show or set the agents installed in new environments",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := store.LoadConfig()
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
			fmt.Printf("Default agents: %s (saved in %s)\n", profiles.Names(ids), store.ConfigPath())
			return nil
		},
	})
	return cmd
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
	th.Focused.SelectedPrefix = th.Focused.SelectedPrefix.Foreground(success).SetString("[✓] ")
	th.Focused.UnselectedPrefix = th.Focused.UnselectedPrefix.Foreground(muted).SetString("[ ] ")
	// As in the design: every option in normal text; only the box says what's chosen.
	th.Focused.UnselectedOption = th.Focused.UnselectedOption.UnsetForeground()
	th.Focused.SelectedOption = th.Focused.SelectedOption.UnsetForeground()
	th.Focused.FocusedButton = th.Focused.FocusedButton.Background(accent).Foreground(lipgloss.Color("0"))
	th.Focused.BlurredButton = th.Focused.BlurredButton.Foreground(muted)
	th.Blurred = th.Focused
	th.Blurred.Base = th.Blurred.Base.BorderForeground(muted)
	th.Blurred.Title = th.Blurred.Title.Foreground(muted)
	th.Help.ShortKey = th.Help.ShortKey.Foreground(muted)
	th.Help.ShortDesc = th.Help.ShortDesc.Foreground(muted)
	return th
}
