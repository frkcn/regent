package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/huh"
	"github.com/spf13/cobra"

	"github.com/frkcn/regent/internal/rexlua"
	"github.com/frkcn/regent/internal/ui"
)

func (a *app) rexCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "rex",
		Short: "Put regent's commands in Rex's command palette",
		Long: "regent rex install adds Rex actions for your environments: New, Open, Start, Stop,\n" +
			"Reset, Remove and the dashboard, in Rex's command palette (and for key bindings).\n" +
			"It writes " + rexlua.ScriptPath() + " and adds one line to\n" +
			rexlua.InitPath() + " that loads it.",
	}
	var yes bool
	install := &cobra.Command{
		Use:   "install",
		Short: "Add regent's actions to Rex (writes regent.lua, adds one line to init.lua)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			self, err := os.Executable()
			if err != nil {
				return err
			}
			if p, err := filepath.EvalSymlinks(self); err == nil {
				self = p
			}
			if !rexlua.Installed() && !yes {
				if !interactive() {
					return &ui.Problem{What: "Changing init.lua needs confirmation", Fix: "regent rex install --yes"}
				}
				ok := true
				if err := huh.NewForm(huh.NewGroup(huh.NewConfirm().
					Title("Add this line to " + rexlua.InitPath() + "?").
					Description(rexlua.Line()).
					Affirmative("Add it").Negative("Cancel").Value(&ok))).
					WithOutput(os.Stderr).WithTheme(huhTheme()).Run(); err != nil || !ok {
					return &ui.Problem{What: "Nothing changed"}
				}
			}
			previous, hadPrevious := os.ReadFile(rexlua.ScriptPath())
			wasInstalled := rexlua.Installed()
			if err := rexlua.WriteScript(self); err != nil {
				return err
			}
			if err := rexlua.AddLine(); err != nil {
				return err
			}
			t := ui.Stdout
			if out, err := exec.Command("rex", "config", "check").CombinedOutput(); err != nil {
				// Put things back as they were, so Rex's next reload still works.
				if hadPrevious == nil {
					_ = os.WriteFile(rexlua.ScriptPath(), previous, 0o644)
				} else if !wasInstalled {
					_ = rexlua.Remove()
				}
				return &ui.Problem{What: "Rex doesn't accept regent's actions; nothing changed", Why: strings.TrimSpace(string(out)), Fix: "report it"}
			}
			reload := exec.Command("rex", "config", "reload").Run()
			fmt.Printf("%s Rex actions installed  %s\n", t.Paint(ui.Success, t.G(ui.GDone)), t.Dim(rexlua.ScriptPath()))
			if reload != nil {
				fmt.Printf("  %s\n", t.Dim("reload Rex's config to use them: rex config reload"))
			}
			fmt.Println("  In Rex's command palette: Regent: New Environment, Open Environment…, Start…, Stop…,")
			fmt.Println("  Reset…, Remove…, Dashboard. To bind a key, add to init.lua for example:")
			fmt.Printf("    %s\n", t.Paint(ui.Accent, `rex.bind("cmd+;>e", "regent_open")`))
			return nil
		},
	}
	install.Flags().BoolVarP(&yes, "yes", "y", false, "don't ask before changing init.lua")
	uninstall := &cobra.Command{
		Use:   "uninstall",
		Short: "Remove regent's actions from Rex",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := rexlua.Remove(); err != nil {
				return err
			}
			_ = exec.Command("rex", "config", "reload").Run()
			fmt.Printf("%s Rex actions removed\n", ui.Stdout.Paint(ui.Success, ui.Stdout.G(ui.GDone)))
			return nil
		},
	}
	cmd.AddCommand(install, uninstall)
	return cmd
}
