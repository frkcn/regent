package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/charmbracelet/huh"
	"github.com/spf13/cobra"

	"github.com/frkcn/regent/internal/share"
	"github.com/frkcn/regent/internal/store"
	"github.com/frkcn/regent/internal/ui"
	"github.com/frkcn/regent/profiles"
)

// Network choices for new environments.
const (
	netTailnet = "tailnet" // Tailscale first, ssh as the backup
	netSSH     = "ssh"     // ssh only: reachable from this Mac
)

func networkLabel(n string) string {
	if n == netSSH {
		return "ssh only (this Mac)"
	}
	return "Tailscale, with ssh as backup"
}

// createChoices are the answers create needs before it starts.
type createChoices struct {
	network  string
	agents   []string
	share    []string
	remember bool // the user asked to keep the answers as defaults
}

// chooseForCreate settles the network and agents for a new environment, in order:
// flags, saved defaults, then one question screen in a terminal (which can save the
// answers as defaults). Choosing Tailscale before regent is connected runs the setup.
func (a *app) chooseForCreate(ctx context.Context, cmd *cobra.Command, name, networkFlag, agentsFlag, shareFlag string) (createChoices, error) {
	var c createChoices
	cfg, err := store.LoadConfig()
	if err != nil {
		return c, err
	}
	connected := a.tailnetConfigured(ctx)
	netNote, agentNote := "", ""

	// Network.
	askNet := false
	switch {
	case networkFlag != "":
		if networkFlag != netTailnet && networkFlag != netSSH {
			return c, &ui.Problem{What: fmt.Sprintf("Unknown --network %q", networkFlag), Fix: "--network tailnet, or --network ssh"}
		}
		c.network = networkFlag
	case cfg.Create.Network != "":
		c.network, netNote = cfg.Create.Network, "your default"
	case interactive():
		askNet = true
	case connected:
		c.network = netTailnet
	default:
		return c, &ui.Problem{What: "Regent doesn't know how Rex should reach " + name,
			Fix: "--network ssh, or connect your tailnet first: regent tailnet setup"}
	}

	// Agents.
	askAgents := false
	switch {
	case cmd.Flags().Changed("agents"):
		ids, err := profiles.ParseList(agentsFlag)
		if err != nil {
			return c, &ui.Problem{What: err.Error(), Fix: "regent agents ls"}
		}
		c.agents = ids
	case cfg.Create.Agents != nil:
		c.agents, agentNote = *cfg.Create.Agents, "your default"
	case interactive():
		askAgents = true
	default:
		c.agents, agentNote = []string{}, "no default and no terminal to ask; use --agents"
	}

	if askNet || askAgents {
		if err := a.askCreate(name, &c, askNet, askAgents, connected, cfg); err != nil {
			return c, err
		}
	}

	// Tailscale chosen but not connected: connect now, then carry on.
	if c.network == netTailnet && !connected {
		if !interactive() {
			return c, &ui.Problem{What: "Regent isn't connected to your tailnet yet", Fix: "regent tailnet setup\nor --network ssh"}
		}
		fmt.Fprintf(os.Stderr, "\n%s Connect regent to your tailnet (once).\n\n", ui.Stderr.Paint(ui.Accent, ui.Stderr.G(ui.GArrow)))
		var in setupInput
		if err := askSetup(ctx, &in); err != nil {
			return c, err
		}
		if err := checkSetup(ctx, in); err != nil {
			return c, err
		}
		if err := saveSetup(in, true); err != nil {
			return c, err
		}
		fmt.Fprintln(os.Stderr)
	}

	// Shared logins and settings.
	shareNote := ""
	switch {
	case cmd.Flags().Changed("share"):
		ids, err := share.Parse(shareFlag)
		if err != nil {
			return c, &ui.Problem{What: err.Error(), Fix: "regent share ls"}
		}
		c.share = ids
	case cfg.Create.Share != nil:
		c.share, shareNote = relevant(*cfg.Create.Share, c.agents), "your default"
	case interactive():
		if err := askShare(name, &c); err != nil {
			return c, err
		}
		if c.remember || !(askNet || askAgents) {
			ids := c.share
			cfg.Create.Share = &ids
			if err := cfg.Save(); err != nil {
				return c, err
			}
		}
	default:
		c.share = []string{}
	}
	if interactive() {
		if err := setupShared(ctx, c.share); err != nil {
			return c, err
		}
	}

	a.choiceLine("network", networkLabel(c.network), netNote)
	a.choiceLine("agents", profiles.Names(c.agents), agentNote)
	a.choiceLine("shared", shareNames(c.share), shareNote)
	return c, nil
}

// relevant keeps the shared items that apply to these agents (plus gh and git).
func relevant(ids, agents []string) []string {
	ok := map[string]bool{}
	for _, it := range share.For(agents) {
		ok[it.ID] = true
	}
	out := []string{}
	for _, id := range ids {
		if ok[id] {
			out = append(out, id)
		}
	}
	return out
}

func shareNames(ids []string) string {
	if len(ids) == 0 {
		return "nothing"
	}
	var names []string
	for _, id := range ids {
		if it, ok := share.Lookup(id); ok {
			names = append(names, it.Name)
		}
	}
	return strings.Join(names, ", ")
}

// askShare asks which logins and settings to share with the user's other environments.
func askShare(name string, c *createChoices) error {
	items := share.For(c.agents)
	var opts []huh.Option[string]
	c.share = []string{}
	for _, it := range items {
		opts = append(opts, huh.NewOption(it.Name, it.ID))
		c.share = append(c.share, it.ID)
	}
	return cancelled(huh.NewForm(huh.NewGroup(huh.NewMultiSelect[string]().
		Title("Share logins and settings with your other environments?").
		Description("Log in once in any environment and every environment sharing it is logged in too.\n" +
			"Anything running in " + name + " can read what it shares. Space toggles; enter confirms.").
		Options(opts...).Value(&c.share))).WithOutput(os.Stderr).WithTheme(huhTheme()).Run())
}

// setupShared fills items that are still empty in the store, asking first: the git
// identity, this Mac's GitHub login, and agent settings from this Mac.
func setupShared(ctx context.Context, ids []string) error {
	has := map[string]bool{}
	for _, id := range ids {
		has[id] = true
	}
	var fields []huh.Field
	var gitName, gitEmail string
	if has["git"] && share.Empty("git") {
		gitName, gitEmail = share.MacGitIdentity(ctx)
		fields = append(fields,
			huh.NewNote().Title("git identity for your environments").Description("Commits made in them use this. Your Mac's global identity is filled in."),
			huh.NewInput().Title("Name").Value(&gitName).Validate(nonEmpty),
			huh.NewInput().Title("Email").Value(&gitEmail).Validate(nonEmpty))
	}
	copyGH := false
	if has["gh"] && share.Empty("gh") {
		if user, err := exec.CommandContext(ctx, "gh", "api", "user", "--jq", ".login").Output(); err == nil {
			fields = append(fields, huh.NewConfirm().
				Title("Copy this Mac's GitHub login ("+strings.TrimSpace(string(user))+")?").
				Description("Its token can push to your repositories, from any environment sharing it.\n"+
					"No: log in once inside an environment with gh auth login.").
				Affirmative("Copy it").Negative("No, I'll log in inside").Value(&copyGH))
		}
	}
	var imports []string
	var importOpts []huh.Option[string]
	for _, id := range ids {
		it, _ := share.Lookup(id)
		if share.CanImportSettings(id) && share.Empty(id) && it.OnMac() {
			importOpts = append(importOpts, huh.NewOption(it.Name, id))
			imports = append(imports, id)
		}
	}
	if len(importOpts) > 0 {
		fields = append(fields, huh.NewMultiSelect[string]().
			Title("Copy agent settings from this Mac?").
			Description("Settings, instructions and skills only: not logins or history.").
			Options(importOpts...).Value(&imports))
	}
	if len(fields) == 0 {
		return nil
	}
	if err := huh.NewForm(huh.NewGroup(fields...)).WithOutput(os.Stderr).WithTheme(huhTheme()).Run(); err != nil {
		return cancelled(err)
	}
	if has["git"] && share.Empty("git") {
		if err := share.WriteGitIdentity(strings.TrimSpace(gitName), strings.TrimSpace(gitEmail)); err != nil {
			return err
		}
	}
	if copyGH {
		if _, err := share.ImportGH(ctx); err != nil {
			return &ui.Problem{What: "Couldn't copy the GitHub login", Why: err.Error()}
		}
	}
	for _, id := range imports {
		if _, err := share.ImportSettings(id); err != nil {
			return &ui.Problem{What: "Couldn't copy settings", Why: err.Error()}
		}
	}
	return nil
}

// askCreate shows one screen with the unanswered questions and an offer to remember them.
func (a *app) askCreate(name string, c *createChoices, askNet, askAgents, connected bool, cfg *store.Config) error {
	var fields []huh.Field
	if askNet {
		c.network = netTailnet
		netDesc := "Tailscale lets you open it from any of your devices; ssh works from this Mac only."
		if !connected {
			netDesc += " Tailscale needs a one-time setup, which comes next."
		}
		fields = append(fields, huh.NewSelect[string]().
			Title("How should Rex reach "+name+"?").
			Description(netDesc).
			Options(
				huh.NewOption("Tailscale, with ssh as backup (recommended)", netTailnet),
				huh.NewOption("ssh only: this Mac", netSSH),
			).Value(&c.network))
	}
	if askAgents {
		var options []huh.Option[string]
		c.agents = []string{}
		for _, f := range profiles.Agents() {
			label := f.Name
			if profiles.IsDetected(f) {
				label += "  (on this Mac)"
				c.agents = append(c.agents, f.ID)
			}
			options = append(options, huh.NewOption(label, f.ID))
		}
		fields = append(fields, huh.NewMultiSelect[string]().
			Title("Agents to install in "+name).
			Description("↑/↓ move · space toggle · ctrl+a all · enter confirm. Agents found on this Mac are pre-selected.").
			Options(options...).Value(&c.agents))
	}
	remember := true
	fields = append(fields, huh.NewConfirm().
		Title("Remember these as your defaults?").
		Description("regent create won't ask again. Change them any time: regent config").
		Affirmative("Yes").Negative("No, just this once").Value(&remember))

	if err := huh.NewForm(huh.NewGroup(fields...)).WithOutput(os.Stderr).WithTheme(huhTheme()).Run(); err != nil {
		return cancelled(err)
	}
	if c.agents == nil {
		c.agents = []string{}
	}
	c.remember = remember
	if remember {
		if askNet {
			cfg.Create.Network = c.network
		}
		if askAgents {
			ids := c.agents
			cfg.Create.Agents = &ids
		}
		if err := cfg.Save(); err != nil {
			return err
		}
	}
	return nil
}

// tailnetConfigured reports whether credentials for the tailnet are set up.
func (a *app) tailnetConfigured(ctx context.Context) bool {
	_, ok := a.deps().FindKey(ctx)
	return ok
}

// choiceLine reports a choice under the header.
func (a *app) choiceLine(label, value, note string) {
	t := ui.Stderr
	if note != "" {
		note = "  " + t.Dim("("+note+")")
	}
	if a.quiet {
		fmt.Fprintf(os.Stderr, "%s %s: %s%s\n", t.Paint(ui.Success, t.G(ui.GDone)), label, value, note)
		return
	}
	fmt.Fprintf(os.Stderr, "  %s  %s%s\n", t.Dim(ui.Pad(label, 7)), value, note)
}

// configCmd shows and changes the defaults regent create uses.
func (a *app) configCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Show or change regent's defaults (network, agents, tailnet credentials)",
		Example: "  regent config\n" +
			"  regent config set network ssh\n" +
			"  regent config set agents claude,codex\n" +
			"  regent config unset network      # regent create asks again",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := store.LoadConfig()
			if err != nil {
				return err
			}
			t := ui.Stdout
			unset := t.Dim("not set: regent create asks")
			network := unset
			if cfg.Create.Network != "" {
				network = cfg.Create.Network + "  " + t.Dim("("+networkLabel(cfg.Create.Network)+")")
			}
			agents := unset
			if cfg.Create.Agents != nil {
				agents = profiles.Names(*cfg.Create.Agents)
			}
			ts := a.tailscaleConfig()
			creds := t.Dim("not connected: regent tailnet setup")
			switch {
			case ts.OAuthClientID != "":
				creds = "OAuth client  " + t.Dim(ts.OAuthClientSecret)
			case ts.AuthKey != "":
				creds = "auth key  " + t.Dim(ts.AuthKey)
			}
			shared := unset
			if cfg.Create.Share != nil {
				shared = shareNames(*cfg.Create.Share)
			}
			rexApp := "assist  " + t.Dim("(opens Add/Remove Host in Rex.app)")
			if cfg.Rex.AppHosts == "off" {
				rexApp = "off"
			}
			ui.Table(os.Stdout, t, []string{"SETTING", "VALUE"}, [][]string{
				{t.Bold("network"), network},
				{t.Bold("agents"), agents},
				{t.Bold("share"), shared},
				{t.Bold("rex-app"), rexApp},
				{t.Bold("tailnet"), creds},
			})
			fmt.Println(t.Dim("\n" + store.ConfigPath()))
			return nil
		},
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "set network|agents|share|rex-app VALUE",
		Short: "Set a default: network tailnet|ssh, agents ID,ID|detected|none, share ITEM,ITEM|none, rex-app assist|off",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := store.LoadConfig()
			if err != nil {
				return err
			}
			switch args[0] {
			case "network":
				if args[1] != netTailnet && args[1] != netSSH {
					return &ui.Problem{What: fmt.Sprintf("Unknown network %q", args[1]), Fix: "regent config set network tailnet, or ssh"}
				}
				cfg.Create.Network = args[1]
			case "agents":
				ids, err := profiles.ParseList(args[1])
				if err != nil {
					return &ui.Problem{What: err.Error(), Fix: "regent agents ls"}
				}
				cfg.Create.Agents = &ids
			case "share":
				ids, err := share.Parse(args[1])
				if err != nil {
					return &ui.Problem{What: err.Error(), Fix: "regent share ls"}
				}
				cfg.Create.Share = &ids
			case "rex-app":
				if args[1] != "assist" && args[1] != "off" {
					return &ui.Problem{What: fmt.Sprintf("Unknown rex-app %q", args[1]), Fix: "regent config set rex-app assist, or off"}
				}
				cfg.Rex.AppHosts = args[1]
			default:
				return &ui.Problem{What: fmt.Sprintf("Unknown setting %q", args[0]), Fix: "network or agents (tailnet credentials: regent tailnet setup)"}
			}
			if err := cfg.Save(); err != nil {
				return err
			}
			fmt.Printf("%s %s set\n", ui.Stdout.Paint(ui.Success, ui.Stdout.G(ui.GDone)), args[0])
			return nil
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "unset network|agents|share",
		Short: "Forget a default, so regent create asks again",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := store.LoadConfig()
			if err != nil {
				return err
			}
			switch strings.ToLower(args[0]) {
			case "network":
				cfg.Create.Network = ""
			case "agents":
				cfg.Create.Agents = nil
			case "share":
				cfg.Create.Share = nil
			default:
				return &ui.Problem{What: fmt.Sprintf("Unknown setting %q", args[0]), Fix: "network or agents"}
			}
			if err := cfg.Save(); err != nil {
				return err
			}
			fmt.Printf("%s %s unset; regent create will ask\n", ui.Stdout.Paint(ui.Success, ui.Stdout.G(ui.GDone)), args[0])
			return nil
		},
	})
	return cmd
}
