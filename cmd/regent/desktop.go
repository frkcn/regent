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

// desktopPort is where the desktop add-on serves noVNC inside the environment.
const desktopPort = 6080

func (a *app) desktopCmd() *cobra.Command {
	var urlOnly bool
	cmd := &cobra.Command{
		Use:   "desktop NAME",
		Short: "Open an environment's desktop (Linux: in your browser; macOS: in Screen Sharing), through Rex, until Ctrl-C",
		Long: "Open the desktop of an environment created with --desktop: regent forwards its noVNC\n" +
			"port through Rex (over the tailnet or ssh, never exposed elsewhere) to a free port on\n" +
			"this Mac and opens it in your browser, signed in with the environment's VNC password.",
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
			q := url.Values{"autoconnect": {"1"}, "resize": {"remote"}, "reconnect": {"1"}, "password": {e.VNCPassword}}
			target := fmt.Sprintf("http://localhost:%d/vnc.html?%s", desktopPort, q.Encode())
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
