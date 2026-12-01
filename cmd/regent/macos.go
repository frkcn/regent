package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"

	"github.com/charmbracelet/huh"
	"github.com/spf13/cobra"

	"github.com/frkcn/regent/internal/ui"
)

// macImage is the image macOS environments start from: macOS 27 with Xcode, the
// simulators and the Tart guest agent (Cirrus Labs, now OpenAI).
const macImage = "ghcr.io/cirruslabs/macos-golden-gate-xcode:latest"

// macImageGB is roughly what the image takes on disk; macImageFreeGB is what regent wants
// free before downloading it (the image plus room for environments).
const (
	macImageGB     = 70
	macImageFreeGB = 120
)

// tartInstall is how Tart gets installed: its formula lives in OpenAI's Homebrew tap,
// which Homebrew installs from only once it's trusted.
var tartInstall = [][]string{
	{"brew", "trust", "openai/tools"},
	{"brew", "install", "openai/tools/tart"},
}

func (a *app) setupCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "setup",
		Short: "Install what environments need (asks first): Linux by default, or macos",
		Long: "Install what Linux environments need, asking before each step: Apple's container\n" +
			"CLI and its services (with their Linux kernel). regent create does the same the first\n" +
			"time; this does it ahead of time. regent setup macos does it for macOS environments.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := ensureLinux(cmd.Context()); err != nil {
				return err
			}
			fmt.Printf("%s Ready for Linux environments\n", ui.Stdout.Paint(ui.Success, ui.Stdout.G(ui.GDone)))
			return nil
		},
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "macos",
		Short: "Install Tart and download the macOS image with Xcode (asks first)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := ensureTart(cmd.Context()); err != nil {
				return err
			}
			if err := ensureMacImage(cmd.Context()); err != nil {
				return err
			}
			fmt.Printf("%s Ready for macOS environments  %s\n", ui.Stdout.Paint(ui.Success, ui.Stdout.G(ui.GDone)), ui.Stdout.Dim(macImage))
			return nil
		},
	})
	return cmd
}

func hasTart() bool {
	_, err := exec.LookPath("tart")
	return err == nil
}

// ensureTart installs Tart with Homebrew after asking, or says how to.
func ensureTart(ctx context.Context) error {
	return ensure(ctx, requirement{
		Name:    "Tart",
		Why:     "macOS environments need Tart (a VM tool, now maintained by OpenAI)",
		Have:    hasTart,
		Install: tartInstall,
		Note:    "brew trust lets Homebrew install from OpenAI's tap (github.com/openai/homebrew-tools).",
	})
}

// hasMacImage reports whether the image is downloaded.
func hasMacImage(ctx context.Context) bool {
	out, err := exec.CommandContext(ctx, "tart", "list", "--format", "json").Output()
	if err != nil {
		return false
	}
	var vms []struct{ Name, Source string }
	if json.Unmarshal(out, &vms) != nil {
		return false
	}
	for _, v := range vms {
		if v.Source == "OCI" && (v.Name == macImage || strings.HasPrefix(v.Name, strings.TrimSuffix(macImage, ":latest")+"@")) {
			return true
		}
	}
	return false
}

// ensureMacImage downloads the macOS image after asking, checking the disk first.
func ensureMacImage(ctx context.Context) error {
	if hasMacImage(ctx) {
		return nil
	}
	pull := "tart pull " + macImage
	free := freeGB(os.Getenv("HOME"))
	if free >= 0 && free < macImageFreeGB {
		return &ui.Problem{What: fmt.Sprintf("Not enough disk for the macOS image: %d GB free", free),
			Why: fmt.Sprintf("the image takes about %d GB, and environments need room on top", macImageGB),
			Fix: fmt.Sprintf("free up to %d GB, then: %s", macImageFreeGB, pull)}
	}
	if !interactive() {
		return &ui.Problem{What: "The macOS image isn't downloaded yet", Fix: pull}
	}
	ok := true
	if err := huh.NewForm(huh.NewGroup(huh.NewConfirm().
		Title(fmt.Sprintf("Download the macOS image with Xcode? About %d GB; it's shared by every macOS environment.", macImageGB)).
		Description(fmt.Sprintf("%s\n%d GB free on this Mac. Takes a while; Ctrl-C stops it, and a later run resumes.", pull, free)).
		Affirmative("Download").Negative("Not now").Value(&ok))).
		WithOutput(os.Stderr).WithTheme(huhTheme()).Run(); err != nil {
		return cancelled(err)
	}
	if !ok {
		return &ui.Problem{What: "The macOS image isn't downloaded yet", Fix: pull}
	}
	status("working", "Downloading the macOS image")
	if err := runShown(ctx, []string{"tart", "pull", macImage}); err != nil {
		status("error", "Downloading the macOS image failed")
		return &ui.Problem{What: "Downloading the macOS image failed", Why: err.Error(), Fix: pull}
	}
	status("done", "The macOS image is downloaded")
	return nil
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
	if !interactive() {
		return &ui.Problem{What: r.Why, Fix: cmds}
	}
	verb := r.Verb
	if verb == "" {
		verb = "Install"
	}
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
// (the first start downloads a Linux kernel), and the rex CLI.
func ensureLinux(ctx context.Context) error {
	reqs := []requirement{
		{Name: "Rex", Why: "regent needs the rex CLI, which comes with the Rex app", Have: onPath("rex"),
			Fix: "install Rex from https://www.superlogical.com/rex and open it once"},
		{Name: "Apple container", Why: "Linux environments need Apple's container CLI", Have: onPath("container"),
			Install: [][]string{{"brew", "install", "container"}}},
		{Name: "container services", Why: "Apple container's services aren't running", Verb: "Start",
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
