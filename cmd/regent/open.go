package main

import (
	"bytes"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/frkcn/regent/internal/env"
	"github.com/frkcn/regent/internal/store"
	"github.com/frkcn/regent/internal/ui"
)

func (a *app) openCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "open NAME PORT|URL",
		Short: "Open a port or a page in the environment's own browser, on its screen",
		Long: "Open a page in the environment's browser (Chromium on a Linux desktop, the default\n" +
			"browser on macOS), where you and agents see it with regent desktop and regent screen. A\n" +
			"bare port is http://localhost:PORT inside the environment. To open it on this Mac\n" +
			"instead: regent forward NAME PORT --open.",
		Example: "  regent open dev 3000\n  regent open dev localhost:5173/admin\n  regent open dev https://example.com",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := store.Load(args[0])
			if err != nil {
				return &env.Error{Op: "open", Env: args[0], Kind: env.NotFound}
			}
			u, err := openURL(args[1])
			if err != nil {
				return err
			}
			run := openArgs(e, u)
			if run == nil {
				return &ui.Problem{What: e.Name + " has no screen to open it on",
					Why: "it was made without a desktop",
					Fix: "regent forward " + e.Name + " " + portOf(u) + " --open (on this Mac), or create one with --desktop"}
			}
			argv := screenSSH(e, append([]string{"run"}, run...))
			c := exec.CommandContext(cmd.Context(), argv[0], argv[1:]...)
			var details bytes.Buffer
			c.Stderr = &details
			if err := c.Run(); err != nil {
				return &ui.Problem{What: "Couldn't open " + u + " on " + e.Name, Why: strings.TrimSpace(details.String()),
					Fix: "is it running? regent start " + e.Name}
			}
			t := ui.Stderr
			fmt.Fprintf(os.Stderr, "%s Opened %s on %s's screen %s\n", t.Paint(ui.Success, t.G(ui.GDone)), t.Bold(u), e.Name,
				t.Dim("(see it: regent desktop "+e.Name+")"))
			return nil
		},
	}
}

// openURL turns regent open's argument into a URL: a port or a path is on the
// environment's localhost. Only web pages: the browser runs with the user's session.
func openURL(arg string) (string, error) {
	bad := &ui.Problem{What: fmt.Sprintf("Can't open %q", arg), Fix: "a port (3000), host:port/path, or an http(s) URL"}
	if n, err := strconv.Atoi(arg); err == nil {
		if n < 1 || n > 65535 {
			return "", bad
		}
		return "http://localhost:" + arg, nil
	}
	if strings.HasPrefix(arg, "/") {
		arg = "localhost" + arg
	}
	if !strings.Contains(arg, "://") {
		arg = "http://" + arg
	}
	u, err := url.Parse(arg)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", bad
	}
	return arg, nil
}

// openArgs is the screen-relay run command that opens u in e's browser, or nil when e has
// no screen.
func openArgs(e *store.Env, u string) []string {
	switch {
	case e.Backend == "tart":
		return []string{"--", "open", u}
	case e.Desktop:
		return []string{"--", "chromium", u}
	}
	return nil
}

// portOf is u's port, for the forward hint.
func portOf(u string) string {
	p, err := url.Parse(u)
	if err != nil || p.Port() == "" {
		return "PORT"
	}
	return p.Port()
}
