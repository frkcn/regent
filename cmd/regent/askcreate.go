package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/huh"
	"github.com/charmbracelet/lipgloss"
	"golang.org/x/term"

	"github.com/frkcn/regent/internal/share"
	"github.com/frkcn/regent/internal/store"
	"github.com/frkcn/regent/internal/ui"
	"github.com/frkcn/regent/profiles"
)

// createQuestions says which of create's questions are still open.
type createQuestions struct {
	name      string
	connected bool // regent already has tailnet credentials
	net       bool // how Rex reaches the environment
	setup     bool // the one-time tailnet setup, when Tailscale is (or may be) chosen
	agents    bool
	git       bool // the git identity every environment uses
	share     bool

	// The machine (asked every time, unless flags say).
	kind, desktop, cpus, memory, egress, idle bool
}

func (q *createQuestions) machine() bool {
	return q.kind || q.desktop || q.cpus || q.memory || q.egress || q.idle
}

func (q *createQuestions) any() bool {
	return q.net || q.setup || q.agents || q.git || q.share || q.machine()
}

// defaults reports whether some answers can be kept as defaults.
func (q *createQuestions) defaults() bool { return q.net || q.agents || q.idle }

// otherEmail is the email choice that asks for an address to type.
const otherEmail = "\x00other"

// noGit is the email choice that leaves git to each environment.
const noGit = "\x00none"

// tab is one page of the question screen: related questions, one under the other.
type tab struct {
	name   string
	fields []huh.Field
}

// askCreate shows the open questions as tabs (Connection, Agents, Sharing, Review).
// Enter on a tab's last question moves to the next tab; shift+tab goes back. With one
// tab, there is no tab bar.
func (a *app) askCreate(ctx context.Context, c *createChoices, q *createQuestions, cfg *store.Config) error {
	var tabs []tab
	tailnetChosen := func() bool { return c.network == netTailnet }

	// Machine: the kind of environment, a desktop for Linux, its size, and how it may use
	// the internet and when it stops.
	if q.machine() {
		var fields []huh.Field
		isLinux := func() bool { return c.profile == "linux" }
		if q.kind {
			var opts []huh.Option[string]
			for _, p := range profileOptions(ctx) {
				label := kindLabel(p.ID)
				if p.Note != "" {
					label += "  " + ui.Stderr.Dim("("+p.Note+")")
				}
				opts = append(opts, huh.NewOption(label, p.ID))
			}
			fields = append(fields, huh.NewSelect[string]().
				Title("What kind of environment is "+q.name+"?").
				Options(opts...).Value(&c.profile))
		}
		if q.desktop {
			fields = append(fields, showWhen(huh.NewSelect[bool]().Inline(true).
				Title("Desktop").
				DescriptionFunc(func() string {
					if c.desktop {
						return "Xfce and Chromium in your browser (o in the dashboard); agents can drive it"
					}
					return "terminal only"
				}, &c.desktop).
				Options(huh.NewOption("No", false), huh.NewOption("Yes", true)).Value(&c.desktop), isLinux))
		}
		if len(fields) > 0 {
			tabs = append(tabs, tab{"Kind", fields})
			fields = nil
		}
		if q.cpus {
			var opts []huh.Option[int]
			for _, n := range cpuChoices() {
				opts = append(opts, huh.NewOption(fmt.Sprintf("%d CPUs", n), n))
			}
			fields = append(fields, huh.NewSelect[int]().Inline(true).
				Title("CPUs").
				Description(fmt.Sprintf("this Mac has %d, shared by all environments", hostCPUs())).
				Options(opts...).Value(&c.cpus))
		}
		if q.memory {
			var opts []huh.Option[string]
			for _, m := range memoryChoices() {
				opts = append(opts, huh.NewOption(memLabel(m), m))
			}
			fields = append(fields, huh.NewSelect[string]().Inline(true).
				Title("Memory").
				Description(fmt.Sprintf("this Mac has %d GB", hostMemoryGB())).
				Options(opts...).Value(&c.memory))
		}
		if q.egress {
			fields = append(fields, showWhen(huh.NewSelect[string]().Inline(true).
				Title("Internet").
				DescriptionFunc(func() string {
					if c.egress == "guarded" {
						return "only allowed hosts, through regent's proxy (regent egress)"
					}
					return "direct"
				}, &c.egress).
				Options(huh.NewOption("Open", "open"), huh.NewOption("Guarded", "guarded")).
				Value(&c.egress), isLinux))
		}
		if q.idle {
			var opts []huh.Option[string]
			for _, o := range idleChoices {
				opts = append(opts, huh.NewOption(o.Name, o.ID))
			}
			fields = append(fields, huh.NewSelect[string]().Inline(true).
				Title("Idle stop").
				Description("when no agent or terminal is busy; connecting starts it again").
				Options(opts...).Value(&c.idle))
		}
		if len(fields) > 0 {
			tabs = append(tabs, tab{"Machine", fields})
		}
	}

	// Connection, with the one-time tailnet setup under it.
	var in setupInput
	where := "1password"
	if q.net || q.setup {
		var fields []huh.Field
		if q.net {
			c.network = netTailnet
			desc := "Tailscale lets you open it from any of your devices; ssh works from this Mac only."
			fields = append(fields, huh.NewSelect[string]().
				Title("How should you reach "+q.name+"?").
				Description(desc).
				Options(
					huh.NewOption("Tailscale, with ssh as backup (recommended)", netTailnet),
					huh.NewOption("ssh only: this Mac", netSSH),
				).Value(&c.network))
		}
		if q.setup {
			for _, f := range setupFields(&in, &where) {
				fields = append(fields, showWhen(f, tailnetChosen))
			}
		}
		tabs = append(tabs, tab{"Connection", fields})
	}

	// Agents.
	if q.agents {
		var options []huh.Option[string]
		c.agents = []string{}
		for _, f := range profiles.Agents() {
			label := f.Name
			if profiles.IsDetected(f) {
				label += "  " + ui.Stderr.Dim("(on this Mac)")
				c.agents = append(c.agents, f.ID)
			}
			options = append(options, huh.NewOption(label, f.ID))
		}
		tabs = append(tabs, tab{"Agents", []huh.Field{huh.NewMultiSelect[string]().
			Title("Agents to install in " + q.name).
			Description("Agents found on this Mac are pre-selected. ctrl+a selects all.").
			Options(options...).Value(&c.agents)}})
	}

	// Sharing: the items depend on the agents chosen above. Under them, once, the git
	// identity every environment uses (not a per-environment choice).
	var sharing []huh.Field
	if q.share {
		c.share = []string{}
		for _, it := range share.Items {
			c.share = append(c.share, it.ID)
		}
		sharing = append(sharing, huh.NewMultiSelect[string]().
			Title("Share logins and settings with your other environments?").
			Description("Log in once anywhere; all sharing environments are logged in and can read it.").
			OptionsFunc(func() []huh.Option[string] {
				var opts []huh.Option[string]
				for _, it := range share.For(c.agents) {
					label := it.Name
					if in, known := it.IsLoggedIn(); known && in {
						label += "  " + ui.Stderr.Dim("logged in")
					}
					opts = append(opts, huh.NewOption(label, it.ID).Selected(true))
				}
				return opts
			}, &c.agents).Height(len(share.Items)+2).Value(&c.share))
	}
	var gitName, gitEmail, gitOther string
	if q.git {
		var choices []share.EmailChoice
		gitName, choices = share.EmailChoices(ctx)
		var opts []huh.Option[string]
		for _, ch := range choices {
			opts = append(opts, huh.NewOption(ch.Email+"  ("+ch.Source+")", ch.Email))
		}
		opts = append(opts,
			huh.NewOption("Another address…", otherEmail),
			huh.NewOption("None: I'll set git up in each environment myself", noGit))
		gitEmail = otherEmail
		if len(choices) > 0 {
			gitEmail = choices[0].Email
		}
		gitWanted := func() bool { return gitEmail != noGit }
		sharing = append(sharing,
			huh.NewSelect[string]().Title("git identity for every environment  (later: regent config set git)").
				Options(opts...).Value(&gitEmail),
			showWhen(huh.NewInput().Title("Email").Placeholder("you@example.com").Value(&gitOther).
				Validate(func(s string) error {
					if gitEmail == otherEmail && !strings.Contains(s, "@") {
						return fmt.Errorf("an email address, like you@example.com")
					}
					return nil
				}), func() bool { return gitEmail == otherEmail }),
			showWhen(huh.NewInput().Title("Name").Value(&gitName).
				Validate(func(s string) error {
					if gitWanted() {
						return nonEmpty(s)
					}
					return nil
				}), gitWanted),
		)
	}
	if len(sharing) > 0 {
		tabs = append(tabs, tab{"Sharing", sharing})
	}
	email := func() string {
		if gitEmail == otherEmail {
			return strings.TrimSpace(gitOther)
		}
		return gitEmail
	}

	// Review, with the offer to remember the answers, when there are defaults to save.
	var remember bool
	if q.defaults() || q.machine() {
		review := []huh.Field{
			huh.NewNote().Title(q.name+" will be created with").Height(reviewLines(q)+2).
				DescriptionFunc(func() string { return reviewText(c, q, &in, gitName, email()) },
					[]any{&c.network, &c.agents, &c.share, &in.method, &gitName, &gitEmail, &gitOther,
						&c.profile, &c.desktop, &c.cpus, &c.memory, &c.egress, &c.idle}),
		}
		if q.defaults() {
			review = append(review, rememberField(&remember))
		}
		tabs = append(tabs, tab{"Review", review})
	}

	// The design's spacing (a blank line, the tab bar, a rule, a blank line) unless the
	// terminal is too short for the tallest tab: then the bar alone.
	roomy := true
	if _, rows, err := term.GetSize(int(os.Stderr.Fd())); err == nil && rows < 28 {
		roomy = false
	}
	groups := make([]*huh.Group, len(tabs))
	for i, t := range tabs {
		groups[i] = huh.NewGroup(t.fields...)
		if len(tabs) > 1 {
			groups[i] = groups[i].Title(tabHeader(tabs, i, roomy))
		} else if roomy {
			groups[i] = groups[i].Title(" ")
		}
	}
	if err := runForm(ctx, huh.NewForm(groups...)); err != nil {
		return cancelled(err)
	}

	c.remember = remember && q.defaults()
	changed := false
	if q.git {
		if gitEmail == noGit {
			cfg.Create.Git = "off"
		} else {
			if err := share.WriteGitIdentity(strings.TrimSpace(gitName), email()); err != nil {
				return err
			}
			cfg.Create.Git = ""
		}
		changed = true
	}
	if c.remember {
		if q.net {
			cfg.Create.Network = c.network
		}
		if q.agents {
			ids := c.agents
			cfg.Create.Agents = &ids
		}
		if q.idle {
			cfg.Create.IdleStop = c.idle
		}
		changed = true
	}
	if q.share && (c.remember || !q.defaults()) {
		ids := relevant(c.share, c.agents)
		cfg.Create.Share = &ids
		changed = true
	}
	if changed {
		if err := cfg.Save(); err != nil {
			return err
		}
	}

	// The rest of the tailnet setup needs answers from 1Password or the Keychain, so it
	// follows the screen.
	if q.setup && c.network == netTailnet {
		fmt.Fprintf(os.Stderr, "\n%s Connect regent to your tailnet (once).\n\n", ui.Stderr.Paint(ui.Accent, ui.Stderr.G(ui.GArrow)))
		if err := finishSetup(ctx, &in, where); err != nil {
			return err
		}
		if err := checkSetup(ctx, in); err != nil {
			return err
		}
		if err := saveSetup(in, true); err != nil {
			return err
		}
		fmt.Fprintln(os.Stderr)
	}
	return nil
}

// rememberField offers to keep the answers as defaults. It starts on "No, just this once":
// pressing Enter through the questions shouldn't change what every later create does.
func rememberField(remember *bool) *huh.Confirm {
	*remember = false
	return huh.NewConfirm().
		Title("Remember these as your defaults?").
		Description("regent create won't ask again (the kind, size and internet access are asked each time). Change them any time: regent config").
		Affirmative("Yes").Negative("No, just this once").Value(remember)
}

// tabHeader is the tab bar, with the design's spacing and rule when roomy.
func tabHeader(tabs []tab, active int, roomy bool) string {
	bar := tabBar(tabs, active)
	if !roomy {
		return bar
	}
	rule := ui.Stderr.Paint(ui.Muted, strings.Repeat("─", lipgloss.Width(bar)))
	return "\n" + bar + "\n" + rule + "\n"
}

// tabBar renders the tabs with tab i active: done ones checked, later ones dimmed.
func tabBar(tabs []tab, active int) string {
	t := ui.Stderr
	var parts []string
	for i, tb := range tabs {
		switch {
		case i < active:
			parts = append(parts, t.Paint(ui.Success, t.G(ui.GDone)+" "+tb.name))
		case i == active:
			parts = append(parts, t.Paint(ui.Accent, t.Bold("▸ "+tb.name)))
		default:
			parts = append(parts, t.Dim("  "+tb.name))
		}
	}
	return strings.Join(parts, "   ") + "   " + t.Dim(fmt.Sprintf("%d/%d", active+1, len(tabs)))
}

// reviewLines is how many lines reviewText writes, so the Review tab is sized for all of
// them (its text is filled in after the form starts).
func reviewLines(q *createQuestions) int {
	n := 2 // network, agents
	if q.machine() {
		n += 3 // machine, internet, idle
	}
	if q.setup {
		n++ // tailnet (when Tailscale is chosen)
	}
	if q.git {
		n++
	}
	if q.share {
		n++
	}
	return n
}

// reviewText sums up the answers on the Review tab.
func reviewText(c *createChoices, q *createQuestions, in *setupInput, gitName, gitEmail string) string {
	var b strings.Builder
	line := func(label, value string) { fmt.Fprintf(&b, "%-8s %s\n", label, value) }
	if q.machine() {
		m := fmt.Sprintf("%s · %d CPUs · %s", kindLabel(c.profile), c.cpus, memLabel(c.memory))
		if c.profile == "linux" && c.desktop {
			m += " · desktop"
		}
		line("machine", m)
		if c.profile == "linux" {
			line("internet", accessLabel(c.egress))
		}
		line("idle", idleLabel(c.idle))
	}
	line("network", networkLabel(c.network))
	if q.setup && c.network == netTailnet {
		how := "OAuth client"
		if in.method == "authkey" {
			how = "reusable auth key"
		}
		line("tailnet", how+", set up next")
	}
	line("agents", profiles.Names(c.agents))
	if q.git {
		if gitEmail == noGit {
			line("git", "not set by regent: each environment sets its own")
		} else {
			line("git", strings.TrimSpace(gitName)+" <"+strings.TrimSpace(gitEmail)+">")
		}
	}
	if q.share {
		line("shared", shareNames(relevant(c.share, c.agents)))
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// conditional is a field shown only while show() is true; hidden, it takes no space
// and focus skips it.
type conditional struct {
	huh.Field
	show func() bool
}

func showWhen(f huh.Field, show func() bool) huh.Field { return &conditional{f, show} }

func (c *conditional) Skip() bool { return !c.show() || c.Field.Skip() }

func (c *conditional) View() string {
	if !c.show() {
		return ""
	}
	return c.Field.View()
}

func (c *conditional) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	m, cmd := c.Field.Update(msg)
	if f, ok := m.(huh.Field); ok {
		c.Field = f
	}
	return c, cmd
}

func (c *conditional) WithTheme(t *huh.Theme) huh.Field { c.Field = c.Field.WithTheme(t); return c }
func (c *conditional) WithKeyMap(k *huh.KeyMap) huh.Field {
	c.Field = c.Field.WithKeyMap(k)
	return c
}

//lint:ignore SA1019 huh.Field still requires it
func (c *conditional) WithAccessible(v bool) huh.Field { c.Field = c.Field.WithAccessible(v); return c }
func (c *conditional) WithWidth(w int) huh.Field       { c.Field = c.Field.WithWidth(w); return c }
func (c *conditional) WithHeight(h int) huh.Field      { c.Field = c.Field.WithHeight(h); return c }
func (c *conditional) WithPosition(p huh.FieldPosition) huh.Field {
	c.Field = c.Field.WithPosition(p)
	return c
}
