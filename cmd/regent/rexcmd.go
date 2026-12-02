package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/huh"
	"github.com/spf13/cobra"

	"github.com/frkcn/regent/internal/rexlua"
	"github.com/frkcn/regent/internal/share"
	"github.com/frkcn/regent/internal/store"
	"github.com/frkcn/regent/internal/ui"
	"github.com/frkcn/regent/profiles"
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
	cmd.AddCommand(install, uninstall, a.rexChoicesCmd())
	return cmd
}

// rexChoices is what Rex's New Environment action needs to ask create's open questions
// in Rex's own prompts.
type rexChoices struct {
	Profiles []rexOption `json:"profiles"`
	Network  struct {
		Default   string `json:"default"`
		Connected bool   `json:"connected"`
	} `json:"network"`
	Agents struct {
		Default *[]string   `json:"default"`
		All     []rexOption `json:"all"`
	} `json:"agents"`
	Share struct {
		Default *[]string   `json:"default"`
		Items   []rexOption `json:"items"`
	} `json:"share"`
	Git struct {
		Ask    bool        `json:"ask"`
		Name   string      `json:"name"`
		Emails []rexOption `json:"emails"`
	} `json:"git"`
	// The machine: CPUs and memory to offer (and the defaults), and the idle stop, asked
	// when there's no saved default.
	CPUs struct {
		Options []int `json:"options"`
		Default int   `json:"default"`
	} `json:"cpus"`
	Memory struct {
		Options []string `json:"options"`
		Default string   `json:"default"`
		Host    int      `json:"host_gb"`
	} `json:"memory"`
	Idle struct {
		Ask     bool        `json:"ask"`
		Options []rexOption `json:"options"`
	} `json:"idle"`
}

type rexOption struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Note     string `json:"note,omitempty"`
	Agent    string `json:"agent,omitempty"`
	Selected bool   `json:"selected,omitempty"`
}

func (a *app) rexChoicesCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "choices",
		Short:  "Print, as JSON, what Rex's New Environment action asks about",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			cfg, err := store.LoadConfig()
			if err != nil {
				return err
			}
			var c rexChoices
			c.Profiles = profileOptions(ctx)
			c.CPUs.Options, c.CPUs.Default = cpuChoices(), 4
			c.Memory.Options, c.Memory.Default, c.Memory.Host = memoryChoices(), "8G", hostMemoryGB()
			c.Idle.Ask, c.Idle.Options = cfg.Create.IdleStop == "", idleChoices
			c.Network.Default = cfg.Create.Network
			c.Network.Connected = a.tailnetConfigured(ctx)
			c.Agents.Default = cfg.Create.Agents
			for _, f := range profiles.Agents() {
				o := rexOption{ID: f.ID, Name: f.Name, Selected: profiles.IsDetected(f)}
				if o.Selected {
					o.Note = "on this Mac"
				}
				c.Agents.All = append(c.Agents.All, o)
			}
			c.Share.Default = cfg.Create.Share
			for _, it := range share.Items {
				o := rexOption{ID: it.ID, Name: it.Name, Agent: it.Agent, Selected: true}
				if in, known := it.IsLoggedIn(); known && in {
					o.Note = "logged in"
				}
				c.Share.Items = append(c.Share.Items, o)
			}
			if !share.GitSet() && cfg.Create.Git != "off" {
				c.Git.Ask = true
				name, emails := share.EmailChoices(ctx)
				c.Git.Name = name
				for _, e := range emails {
					c.Git.Emails = append(c.Git.Emails, rexOption{ID: e.Email, Name: e.Email, Note: e.Source})
				}
			}
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(c)
		},
	}
}
