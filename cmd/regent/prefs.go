package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/frkcn/regent/internal/env"
	"github.com/frkcn/regent/internal/share"
	"github.com/frkcn/regent/internal/store"
	"github.com/frkcn/regent/internal/tailnet"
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

	// The machine.
	profile   string
	desktop   bool
	cpus      int
	memory    string
	egress    string // open or guarded ("": as the flags say)
	idle      string // off, 15m, ...
	idleAsked bool
}

// chooseForCreate settles the network, agents and shared items for a new environment,
// in order: flags, saved defaults, then one tabbed question screen in a terminal (which
// can save the answers as defaults). It also asks, once, for what every environment
// uses: the tailnet credentials when Tailscale is chosen, and the git identity.
func (a *app) chooseForCreate(ctx context.Context, cmd *cobra.Command, o *env.CreateOptions, networkFlag, agentsFlag, shareFlag, egressFlag string) (createChoices, error) {
	name := o.Name
	c := createChoices{profile: o.Profile, desktop: o.Desktop, cpus: o.CPUs, memory: o.Memory, egress: egressFlag, idle: "off"}
	cfg, err := store.LoadConfig()
	if err != nil {
		return c, err
	}
	connected := a.tailnetConfigured(ctx)
	netNote, agentNote, shareNote := "", "", ""
	q := createQuestions{name: name, connected: connected}

	// The machine: what the flags don't say, asked in a terminal every time (it's about
	// this environment, not a default).
	if interactive() {
		flags := cmd.Flags()
		q.kind = !flags.Changed("profile")
		q.desktop = !flags.Changed("desktop")
		q.cpus = !flags.Changed("cpus")
		q.memory = !flags.Changed("memory")
		q.egress = egressFlag == ""
		q.idle = !flags.Changed("idle-stop") && cfg.Create.IdleStop == ""
		if q.egress {
			c.egress = "open"
		}
		if !q.kind && o.Profile != "linux" { // a desktop and the internet question are Linux's
			q.desktop, q.egress = false, false
		}
	}

	// Network.
	switch {
	case networkFlag != "":
		if networkFlag != netTailnet && networkFlag != netSSH {
			return c, &ui.Problem{What: fmt.Sprintf("Unknown --network %q", networkFlag), Fix: "--network tailnet, or --network ssh"}
		}
		c.network = networkFlag
	case cfg.Create.Network != "":
		c.network, netNote = cfg.Create.Network, "your default"
	case interactive():
		q.net = true
	case connected:
		c.network = netTailnet
	default:
		return c, &ui.Problem{What: "Regent doesn't know how Rex should reach " + name,
			Fix: "--network ssh, or connect your tailnet first: regent tailnet setup"}
	}
	if !q.net && c.network == netTailnet && !connected && !interactive() {
		return c, &ui.Problem{What: "Regent isn't connected to your tailnet yet", Fix: "regent tailnet setup\nor --network ssh"}
	}
	q.setup = !connected && interactive() && (q.net || c.network == netTailnet)

	// Agents.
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
		q.agents = true
	default:
		c.agents, agentNote = []string{}, "no default and no terminal to ask; use --agents"
	}

	// The git identity every environment uses: asked once.
	q.git = interactive() && !share.GitSet() && cfg.Create.Git != "off"

	// Shared logins and settings.
	switch {
	case cmd.Flags().Changed("share"):
		ids, err := share.Parse(shareFlag)
		if err != nil {
			return c, &ui.Problem{What: err.Error(), Fix: "regent share ls"}
		}
		c.share = ids
	case cfg.Create.Share != nil:
		c.share, shareNote = *cfg.Create.Share, "your default"
	case interactive():
		q.share = true
	default:
		c.share = []string{}
	}

	if q.any() {
		if err := a.askCreate(ctx, &c, &q, cfg); err != nil {
			return c, err
		}
	}
	o.Profile, o.CPUs, o.Memory = c.profile, c.cpus, c.memory
	o.Desktop = c.desktop && c.profile == "linux" // macOS has its own (Screen Relay)
	c.idleAsked = q.idle
	if !a.quiet {
		ui.Header("create "+name, machineMeta(o))
	}
	if c.agents == nil {
		c.agents = []string{}
	}
	c.share = relevant(c.share, c.agents)

	a.choiceLine("network", networkLabel(c.network), netNote)
	a.choiceLine("agents", profiles.Names(c.agents), agentNote)
	a.choiceLine("shared", shareNames(c.share), shareNote)
	if name, email, ok := share.GitIdentity(); ok {
		a.choiceLine("git", name+" <"+email+">", "")
	} else if cfg.Create.Git == "off" {
		a.choiceLine("git", "yours to set in each environment", "")
	}
	return c, nil
}

// machineMeta sums up the machine for create's header.
func machineMeta(o *env.CreateOptions) string {
	s := fmt.Sprintf("%s · %d CPU · %s", o.Profile, o.CPUs, o.Memory)
	if o.Desktop {
		s += " · desktop"
	}
	return s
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
		Short: "Show or change regent's defaults (network, agents, sharing, git identity)",
		Example: "  regent config\n" +
			"  regent config set network ssh\n" +
			"  regent config set agents claude,codex\n" +
			"  regent config set git 'Ada Lovelace <ada@example.com>'\n" +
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
				creds = "OAuth client  " + t.Dim(tailnet.Redact(ts.OAuthClientSecret))
			case ts.AuthKey != "":
				creds = "auth key  " + t.Dim(tailnet.Redact(ts.AuthKey))
			}
			git := t.Dim("not set: regent create asks")
			if n, e, ok := share.GitIdentity(); ok {
				git = n + " <" + e + ">"
			} else if cfg.Create.Git == "off" {
				git = "off  " + t.Dim("(each environment sets its own)")
			}
			shared := unset
			if cfg.Create.Share != nil {
				shared = shareNames(*cfg.Create.Share)
			}
			rexApp := "copy  " + t.Dim("(copies the address for Rex.app after create)")
			if cfg.Rex.AppHosts == "off" {
				rexApp = "off"
			}
			ui.Table(os.Stdout, t, []string{"SETTING", "VALUE"}, [][]string{
				{t.Bold("network"), network},
				{t.Bold("agents"), agents},
				{t.Bold("share"), shared},
				{t.Bold("git"), git},
				{t.Bold("rex-app"), rexApp},
				{t.Bold("idle-stop"), orOff(cfg.Create.IdleStop)},
				{t.Bold("ports"), orOff(cfg.Create.Ports)},
				{t.Bold("tailnet"), creds},
			})
			fmt.Println(t.Dim("\n" + store.ConfigPath()))
			return nil
		},
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "set network|agents|share|git|rex-app|idle-stop|ports VALUE",
		Short: "Set a default: network tailnet|ssh, agents ID,ID|detected|none, share ITEM,ITEM|none, git 'Name <email>'|off, rex-app copy|off, idle-stop 30m|off, ports auto|off",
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
			case "git":
				if args[1] == "off" {
					if err := share.ForgetGitIdentity(); err != nil {
						return err
					}
					cfg.Create.Git = "off"
					if err := cfg.Save(); err != nil {
						return err
					}
					fmt.Printf("%s git off: new environments get no identity from regent %s\n", ui.Stdout.Paint(ui.Success, ui.Stdout.G(ui.GDone)), ui.Stdout.Dim("(regent reset NAME for existing ones)"))
					return nil
				}
				name, email, ok := parseIdentity(args[1])
				if !ok {
					return &ui.Problem{What: fmt.Sprintf("Not a git identity: %q", args[1]), Fix: "regent config set git 'Ada Lovelace <ada@example.com>'"}
				}
				if err := share.WriteGitIdentity(name, email); err != nil {
					return err
				}
				if cfg.Create.Git != "" {
					cfg.Create.Git = ""
					if err := cfg.Save(); err != nil {
						return err
					}
				}
				fmt.Printf("%s git identity: %s <%s>\n", ui.Stdout.Paint(ui.Success, ui.Stdout.G(ui.GDone)), name, email)
				return nil
			case "rex-app":
				if args[1] != "copy" && args[1] != "off" {
					return &ui.Problem{What: fmt.Sprintf("Unknown rex-app %q", args[1]), Fix: "regent config set rex-app copy, or off"}
				}
				cfg.Rex.AppHosts = args[1]
			case "idle-stop":
				if cfg.Create.IdleStop, err = parseIdle(args[1]); err != nil {
					return err
				}
			case "ports":
				if cfg.Create.Ports, err = parsePorts(args[1]); err != nil {
					return err
				}
			default:
				return &ui.Problem{What: fmt.Sprintf("Unknown setting %q", args[0]), Fix: "network, agents, share, git, rex-app, idle-stop or ports (tailnet credentials: regent tailnet setup)"}
			}
			if err := cfg.Save(); err != nil {
				return err
			}
			fmt.Printf("%s %s set\n", ui.Stdout.Paint(ui.Success, ui.Stdout.G(ui.GDone)), args[0])
			return nil
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "unset network|agents|share|git|rex-app|idle-stop|ports",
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
			case "git":
				if err := share.ForgetGitIdentity(); err != nil {
					return err
				}
				cfg.Create.Git = ""
			case "rex-app":
				cfg.Rex.AppHosts = "" // copy, the default
			case "idle-stop":
				cfg.Create.IdleStop = ""
			case "ports":
				cfg.Create.Ports = ""
			default:
				return &ui.Problem{What: fmt.Sprintf("Unknown setting %q", args[0]), Fix: "network, agents, share, git, rex-app, idle-stop or ports"}
			}
			if err := cfg.Save(); err != nil {
				return err
			}
			what := "regent create will ask"
			switch strings.ToLower(args[0]) {
			case "rex-app":
				what = "back to copy"
			case "idle-stop":
				what = "new environments don't stop when idle"
			case "ports":
				what = "new environments don't forward their ports"
			}
			fmt.Printf("%s %s unset; %s\n", ui.Stdout.Paint(ui.Success, ui.Stdout.G(ui.GDone)), args[0], what)
			return nil
		},
	})
	return cmd
}

// parseIdentity reads "Name <email>".
func parseIdentity(s string) (name, email string, ok bool) {
	i, j := strings.LastIndex(s, "<"), strings.LastIndex(s, ">")
	if i < 1 || j < i+2 {
		return "", "", false
	}
	name, email = strings.TrimSpace(s[:i]), strings.TrimSpace(s[i+1:j])
	return name, email, name != "" && strings.Contains(email, "@")
}
