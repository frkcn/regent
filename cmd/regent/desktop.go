package main

import (
	"fmt"
	"net/url"
	"os"

	"github.com/spf13/cobra"

	"github.com/frkcn/regent/internal/env"
	"github.com/frkcn/regent/internal/store"
	"github.com/frkcn/regent/internal/ui"
)

// desktopPort is where the desktop add-on serves Screen Relay inside the environment.
const desktopPort = 8080

func (a *app) desktopCmd() *cobra.Command {
	var urlOnly bool
	cmd := &cobra.Command{
		Use:   "desktop NAME",
		Short: "Open an environment's desktop (Linux: in your browser; macOS: in Screen Sharing), through Rex, until Ctrl-C",
		Long: "Open an environment's desktop. Linux (created with --desktop): Screen Relay's viewer in\n" +
			"your browser, forwarded through Rex (over the tailnet or ssh, never exposed elsewhere).\n" +
			"macOS: its Screen Sharing, in the Screen Sharing app.",
		Example: "  regent create web --desktop\n  regent desktop web",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			e, err := store.Load(name)
			if err != nil {
				return &env.Error{Op: "desktop", Env: name, Kind: env.NotFound}
			}
			if !e.Desktop {
				return &ui.Problem{What: name + " has no desktop", Fix: "regent reset " + name + " --desktop"}
			}
			target := fmt.Sprintf("http://localhost:%d/", desktopPort) // Screen Relay's viewer
			if e.Backend == "tart" {
				// macOS: its own Screen Sharing, opened in the Screen Sharing app.
				target = "vnc://:" + url.PathEscape(e.VNCPassword) + "@localhost:5900"
			}
			t := ui.Stderr
			viewer := "your browser"
			if e.Backend == "tart" {
				viewer = "Screen Sharing"
			}
			fmt.Fprintf(os.Stderr, "%s %s's desktop → %s %s\n", t.Paint(ui.Accent, t.G(ui.GArrow)), name, viewer, t.Dim("(Ctrl-C to stop)"))
			argv := []string{"rex", "-S", name, "forward", "open", "-s", name}
			if urlOnly {
				argv = append(argv, "--url-only")
			}
			return execProcess(append(argv, target))
		},
	}
	cmd.Flags().BoolVar(&urlOnly, "url-only", false, "print the address instead of opening the browser")
	return cmd
}
