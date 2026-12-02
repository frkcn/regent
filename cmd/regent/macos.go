package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/charmbracelet/huh"
	"github.com/spf13/cobra"

	"github.com/frkcn/regent/internal/ui"
	"github.com/frkcn/regent/profiles"
)

// macImageFreeGB is how much free disk regent wants beyond a macOS image before
// downloading it: room for the environments' own changes.
const macImageFreeGB = 50

// setupYes is regent setup --yes: install what's missing without asking (for agents and
// scripts, which have no terminal to ask in).
var setupYes bool

// macSetupCmd is the regent setup command that installs what profile p needs.
func macSetupCmd(p profiles.Profile) string {
	if p.Name == "xcode" {
		return "regent setup macos --xcode --yes"
	}
	return "regent setup macos --yes"
}

// tartInstall is how Tart gets installed: its formula lives in OpenAI's Homebrew tap,
// which Homebrew installs from only once it's trusted.
var tartInstall = [][]string{
	{"brew", "trust", "openai/tools"},
	{"brew", "install", "openai/tools/tart"},
}

func (a *app) setupCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "setup",
		Short: "Install what environments need (asks first; --yes doesn't): Linux by default, or macos",
		Long: "Install what Linux environments need, asking before each step: Apple's container\n" +
			"CLI and its services (with their Linux kernel). regent create does the same the first\n" +
			"time; this does it ahead of time. regent setup macos does it for macOS environments.\n" +
			"--yes installs without asking, for agents and scripts. Installing Apple container and\n" +
			"Tart needs Homebrew (brew.sh).",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := ensureLinux(cmd.Context()); err != nil {
				return err
			}
			fmt.Printf("%s Ready for Linux environments\n", ui.Stdout.Paint(ui.Success, ui.Stdout.G(ui.GDone)))
			return nil
		},
	}
	var xcode bool
	mac := &cobra.Command{
		Use:   "macos",
		Short: "Install Tart and download the macOS image (asks first); --xcode for the one with Xcode",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			name := "macos"
			if xcode {
				name = "xcode"
			}
			p, _ := profiles.Get(name)
			if err := ensureMac(cmd.Context(), p); err != nil {
				return err
			}
			fmt.Printf("%s Ready for %s environments: regent create NAME --profile %s\n", ui.Stdout.Paint(ui.Success, ui.Stdout.G(ui.GDone)), name, name)
			return nil
		},
	}
	cmd.PersistentFlags().BoolVarP(&setupYes, "yes", "y", false, "install and download what's missing without asking")
	mac.Flags().BoolVar(&xcode, "xcode", false, "the image with Xcode and the simulators (about 70 GB) instead of plain macOS (about 30 GB)")
	cmd.AddCommand(mac)
	return cmd
}

func hasTart() bool {
	_, err := exec.LookPath("tart")
	return err == nil
}

// ensureTart installs Tart with Homebrew after asking, or says how to.
func ensureTart(ctx context.Context) error {
	return ensure(ctx, requirement{
		Name:     "Tart",
		SetupCmd: "regent setup macos --yes",
		Why:      "macOS environments need Tart (a VM tool, now maintained by OpenAI)",
		Have:     hasTart,
		Install:  tartInstall,
		Note:     "brew trust lets Homebrew install from OpenAI's tap (github.com/openai/homebrew-tools).",
	})
}

// hasImage reports whether tart has the OCI image ref.
func hasImage(ctx context.Context, ref string) bool {
	// Tart's cache on disk (TART_HOME, else ~/.tart): cache/OCIs/HOST/REPO/TAG-or-DIGEST.
	// tart list would say the same but sizes every cached image first (about 2 s).
	home := os.Getenv("TART_HOME")
	if home == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		home = filepath.Join(h, ".tart")
	}
	repo, tag := ref, "latest"
	if i := strings.LastIndex(ref, "@"); i >= 0 {
		repo, tag = ref[:i], ref[i+1:]
	} else if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
		repo, tag = ref[:i], ref[i+1:]
	}
	_, err := os.Stat(filepath.Join(home, "cache", "OCIs", filepath.FromSlash(repo), tag))
	return err == nil
}

// ensureMacImage downloads a macOS profile's base image after asking, checking the disk
// first.
func ensureMacImage(ctx context.Context, p profiles.Profile) error {
	if hasImage(ctx, p.Base) {
		return nil
	}
	pull := "tart pull " + p.Base
	free := freeGB(os.Getenv("HOME"))
	need := p.BaseGB + macImageFreeGB
	if free >= 0 && free < need {
		return &ui.Problem{What: fmt.Sprintf("Not enough disk for the %s image: %d GB free", p.Name, free),
			Why: fmt.Sprintf("the image takes about %d GB, and environments need room on top", p.BaseGB),
			Fix: fmt.Sprintf("free up to %d GB, then: %s", need, pull)}
	}
	ok := true
	if setupYes {
		fmt.Fprintf(os.Stderr, "Downloading the %s image (about %d GB; %d GB free) (--yes)\n", p.Name, p.BaseGB, free)
	} else if !interactive() {
		return &ui.Problem{What: "The " + p.Name + " image isn't downloaded yet", Fix: pull + "\n(or " + macSetupCmd(p) + ")"}
	} else if err := huh.NewForm(huh.NewGroup(huh.NewConfirm().
		Title(fmt.Sprintf("Download the %s image (%s)? About %d GB; every %s environment shares it.", p.Name, p.Summary, p.BaseGB, p.Name)).
		Description(fmt.Sprintf("%s\n%d GB free on this Mac. At 100 Mbit/s that's about %s; Ctrl-C stops it, and a later run resumes.", pull, free, downloadTime(p.BaseGB, 100))).
		Affirmative("Download").Negative("Not now").Value(&ok))).
		WithOutput(os.Stderr).WithTheme(huhTheme()).Run(); err != nil {
		return cancelled(err)
	}
	if !ok {
		return &ui.Problem{What: "The " + p.Name + " image isn't downloaded yet", Fix: pull}
	}
	status("working", "Downloading the "+p.Name+" image")
	if err := runShown(ctx, []string{"tart", "pull", p.Base}); err != nil {
		status("error", "Downloading the "+p.Name+" image failed")
		return &ui.Problem{What: "Downloading the " + p.Name + " image failed", Why: err.Error(), Fix: pull}
	}
	status("done", "The "+p.Name+" image is downloaded")
	return nil
}

// downloadTime estimates how long gb takes at mbit Mbit/s (compressed images are a bit
// smaller than their size on disk; this errs long).
func downloadTime(gb, mbit int) string {
	min := gb * 8 * 1000 / mbit / 60
	if min < 90 {
		return fmt.Sprintf("%d minutes", min)
	}
	return fmt.Sprintf("%.1f hours", float64(min)/60)
}

// ensureMac makes sure a macOS profile can run: Tart, its image, and the Rex app to copy
// into the guest.
func ensureMac(ctx context.Context, p profiles.Profile) error {
	if err := ensureTart(ctx); err != nil {
		return err
	}
	if rexServerApp() == "" {
		return &ui.Problem{What: "macOS environments need the Rex app on this Mac (regent copies its server into them)",
			Fix: "install Rex from https://www.superlogical.com/rex and open it once"}
	}
	return ensureMacImage(ctx, p)
}

// rexServerApp finds this Mac's "Rex Server.app" (where the rex CLI lives).
func rexServerApp() string {
	candidates := []string{}
	if d := os.Getenv("REX_BIN_DIR"); d != "" {
		candidates = append(candidates, filepath.Join(d, "rex"))
	}
	if p, err := exec.LookPath("rex"); err == nil {
		candidates = append(candidates, p)
	}
	for _, c := range candidates {
		if real, err := filepath.EvalSymlinks(c); err == nil {
			c = real
		}
		// .../Rex Server.app/Contents/MacOS/rex
		app := filepath.Dir(filepath.Dir(filepath.Dir(c)))
		if strings.HasSuffix(app, ".app") {
			if _, err := os.Stat(app); err == nil {
				return app
			}
		}
	}
	return ""
}

// runShown runs argv with its output on the terminal, after printing it.
func runShown(ctx context.Context, argv []string) error {
	t := ui.Stderr
	fmt.Fprintf(os.Stderr, "%s %s\n", t.Paint(ui.Accent, t.G(ui.GArrow)), strings.Join(argv, " "))
	c := exec.CommandContext(ctx, argv[0], argv[1:]...)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stderr, os.Stderr
	return c.Run()
}

func joinCmds(cmds [][]string) string {
	var lines []string
	for _, c := range cmds {
		lines = append(lines, strings.Join(c, " "))
	}
	return strings.Join(lines, "\n")
}

// freeGB is the free space on the volume holding path, or -1 if unknown.
func freeGB(path string) int {
	var s syscall.Statfs_t
	if syscall.Statfs(path, &s) != nil {
		return -1
	}
	return int(s.Bavail * uint64(s.Bsize) / (1 << 30))
}

// requirement is something regent needs on this Mac, and how to get it.
type requirement struct {
	Name    string
	Why     string // the question's subject: "Linux environments need ..."
	Have    func() bool
	Install [][]string // commands that install it; none means the user must (Fix says how)
	Note    string     // shown under the commands
	Fix     string     // for things regent can't install
	Verb    string     // "Install" by default
	// SetupCmd is the regent setup command that installs it without asking (--yes).
	SetupCmd string
}

// ensure makes sure r is there: asks, shows the commands, runs them and checks again.
// Without a terminal, or when declined, it says what to run.
func ensure(ctx context.Context, r requirement) error {
	if r.Have() {
		return nil
	}
	if len(r.Install) == 0 {
		return &ui.Problem{What: r.Why, Fix: r.Fix}
	}
	cmds := joinCmds(r.Install)
	if r.Install[0][0] == "brew" {
		if _, err := exec.LookPath("brew"); err != nil {
			return &ui.Problem{What: r.Why + ", and installing it needs Homebrew",
				Fix: "install Homebrew from https://brew.sh, then: " + strings.ReplaceAll(cmds, "\n", " && ")}
		}
	}
	verb := r.Verb
	if verb == "" {
		verb = "Install"
	}
	switch {
	case setupYes:
		fmt.Fprintf(os.Stderr, "%s. %s it now (--yes):\n", r.Why, verb)
	case !interactive():
		fix := cmds
		if r.SetupCmd != "" {
			fix += "\n(or " + r.SetupCmd + ", which runs them)"
		}
		return &ui.Problem{What: r.Why, Fix: fix}
	default:
		desc := cmds
		if r.Note != "" {
			desc += "\n\n" + r.Note
		}
		ok := true
		if err := huh.NewForm(huh.NewGroup(huh.NewConfirm().
			Title(r.Why + ". " + verb + " it now?").Description(desc).
			Affirmative(verb).Negative("Not now").Value(&ok))).
			WithOutput(os.Stderr).WithTheme(huhTheme()).Run(); err != nil {
			return cancelled(err)
		}
		if !ok {
			return &ui.Problem{What: r.Name + " isn't set up", Fix: cmds}
		}
	}
	for _, argv := range r.Install {
		if err := runShown(ctx, argv); err != nil {
			return &ui.Problem{What: verb + " " + r.Name + " failed", Why: err.Error(), Fix: cmds}
		}
	}
	if !r.Have() {
		return &ui.Problem{What: r.Name + " still isn't ready", Fix: "open a new terminal, then: regent doctor"}
	}
	fmt.Fprintln(os.Stderr)
	return nil
}

func onPath(bin string) func() bool {
	return func() bool { _, err := exec.LookPath(bin); return err == nil }
}

// ensureLinux makes sure Linux environments can run: the container CLI, its services
// (the first start downloads a Linux kernel). Rex is optional.
func ensureLinux(ctx context.Context) error {
	reqs := []requirement{
		{Name: "Apple container", SetupCmd: "regent setup --yes", Why: "Linux environments need Apple's container CLI", Have: onPath("container"),
			Install: [][]string{{"brew", "install", "container"}}},
		{Name: "container services", SetupCmd: "regent setup --yes", Why: "Apple container's services aren't running", Verb: "Start",
			Have:    func() bool { return exec.CommandContext(ctx, "container", "system", "status").Run() == nil },
			Install: [][]string{{"container", "system", "start", "--enable-kernel-install"}},
			Note:    "The first start downloads the Linux kernel the environments boot."},
	}
	for _, r := range reqs {
		if err := ensure(ctx, r); err != nil {
			return err
		}
	}
	return nil
}
