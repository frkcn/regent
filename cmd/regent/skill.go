package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/frkcn/regent/internal/skill"
	"github.com/frkcn/regent/internal/ui"
)

// skillInstalled reports whether every agent family has regent's skill.
func skillInstalled() bool {
	for _, t := range skill.Targets() {
		if !t.Installed() {
			return false
		}
	}
	return true
}

// skillCurrent reports whether every agent's skill file is this regent's.
func skillCurrent() bool {
	for _, t := range skill.Targets() {
		if t.Installed() && !t.Current() {
			return false
		}
	}
	return true
}

func (a *app) skillCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "skill",
		Short: "Teach coding agents (Claude Code, Codex, OpenCode, Pi) to use regent",
		Long: "regent's skill tells agents when and how to use regent. It's a small file in each\n" +
			"agent's skills folder that runs regent skill show, so upgrading regent also updates\n" +
			"what agents are told. Run regent skill setup once.",
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "show",
		Short: "Print the guide regent's skill gives agents",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			fmt.Print(skill.Guide)
			return nil
		},
	}, &cobra.Command{
		Use:   "setup",
		Short: "Install regent's skill for Claude Code (~/.claude/skills) and Codex, OpenCode, Pi (~/.agents/skills)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			t := ui.Stdout
			var failed error
			for _, tg := range skill.Targets() {
				if err := tg.Install(); err != nil {
					var fe *skill.ForeignError
					if errors.As(err, &fe) {
						fmt.Printf("%s %s  %s\n", t.Paint(ui.Warning, t.G(ui.GWarning)), tg.Agents, t.Dim(err.Error()))
						continue
					}
					failed = err
					fmt.Printf("%s %s  %s\n", t.Paint(ui.Error, t.G(ui.GFailed)), tg.Agents, err)
					continue
				}
				fmt.Printf("%s %s  %s\n", t.Paint(ui.Success, t.G(ui.GDone)), tg.Agents, t.Dim(tg.Dir))
			}
			return failed
		},
	}, &cobra.Command{
		Use:   "status",
		Short: "Show where regent's skill is installed",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			t := ui.Stdout
			for _, tg := range skill.Targets() {
				state := t.Paint(ui.Success, "current")
				switch {
				case !tg.Installed():
					state = t.Dim("not installed")
				case !tg.Current():
					state = t.Paint(ui.Warning, "outdated (regent skill setup)")
				}
				fmt.Printf("%-22s %s  %s\n", tg.Agents, state, t.Dim(tg.Dir))
			}
			return nil
		},
	}, &cobra.Command{
		Use:   "remove",
		Short: "Remove regent's skill from agents",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			for _, tg := range skill.Targets() {
				if err := tg.Remove(); err != nil {
					return err
				}
			}
			fmt.Fprintln(os.Stderr, "regent's skill removed")
			return nil
		},
	})
	return cmd
}
