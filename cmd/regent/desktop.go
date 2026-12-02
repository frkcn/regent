package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"time"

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
			"macOS: the same, signed in with the environment's token.",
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
			if e.Backend == "tart" && e.DesktopToken == "" {
				return &ui.Problem{What: name + " predates Screen Relay on macOS", Fix: "regent reset " + name + " --wipe"}
			}
			t := ui.Stderr
			// One forward per desktop: if one is open (another regent desktop, a Rex tab, the
			// dashboard), show that one again.
			if u := existingDesktop(cmd.Context(), e); u != "" {
				if urlOnly {
					fmt.Println(u)
					return nil
				}
				fmt.Fprintf(os.Stderr, "%s %s's desktop is already open; showing it again %s\n", t.Paint(ui.Accent, t.G(ui.GArrow)), name, t.Dim(u))
				return exec.Command("open", u).Run()
			}
			target := fmt.Sprintf("http://localhost:%d/", desktopPort) + desktopFragment(e) // Screen Relay's viewer
			viewer := "your browser"
			fmt.Fprintf(os.Stderr, "%s %s's desktop → %s %s\n", t.Paint(ui.Accent, t.G(ui.GArrow)), name, viewer, t.Dim("(Ctrl-C to stop)"))
			port, err := desktopLocalPort(e)
			if err != nil {
				return err
			}
			if !useRex() {
				url := fmt.Sprintf("http://localhost:%d/", port) + desktopFragment(e)
				return forwardSSH(cmd.Context(), e.ContainerName(), port, desktopPort, func() {
					if urlOnly {
						fmt.Println(url)
						return
					}
					_ = exec.Command("open", url).Run()
				})
			}
			argv := []string{"rex", "-S", name, "forward", "open", "-s", name, "--port", fmt.Sprint(port)}
			if urlOnly {
				argv = append(argv, "--url-only")
			}
			return execProcess(append(argv, target))
		},
	}
	cmd.Flags().BoolVar(&urlOnly, "url-only", false, "print the address instead of opening the browser")
	return cmd
}

// desktopFragment signs the viewer in on macOS: Screen Relay needs its token there, and the
// viewer reads it from the fragment (on a localhost page only), so it never reaches a server.
func desktopFragment(e *store.Env) string {
	if e.Backend == "tart" && e.DesktopToken != "" {
		return "#token=" + e.DesktopToken
	}
	return ""
}

// existingDesktop returns the address of a desktop forward already open for the
// environment (Rex lists the forwards in its session), or "".
func existingDesktop(ctx context.Context, e *store.Env) string {
	if !useRex() {
		// Without Rex, a desktop is open when its forward holds the environment's port.
		if e.DesktopPort != 0 && !portFree(e.DesktopPort) {
			return fmt.Sprintf("http://localhost:%d/", e.DesktopPort) + desktopFragment(e)
		}
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "rex", "-S", e.Name, "forward", "ls", "-s", e.Name, "--json").Output()
	if err != nil {
		return ""
	}
	return desktopFromForwards(out, e)
}

func desktopFromForwards(out []byte, e *store.Env) string {
	var v struct {
		Forwards []struct {
			State   string `json:"state"`
			Listen  string `json:"listen"`
			Connect string `json:"connect"`
		} `json:"forwards"`
	}
	if json.Unmarshal(out, &v) != nil {
		return ""
	}
	for _, f := range v.Forwards {
		if f.State != "active" || f.Connect != fmt.Sprintf("localhost:%d", desktopPort) {
			continue
		}
		if _, port, err := net.SplitHostPort(f.Listen); err == nil {
			return "http://localhost:" + port + "/" + desktopFragment(e)
		}
	}
	return ""
}

// desktopLocalPort is the environment's own local port for its desktop: chosen once and
// kept, so the viewer's address (and the settings it keeps for it) stays the same. If
// something else has taken it, the environment gets a new one.
func desktopLocalPort(e *store.Env) (int, error) {
	if e.DesktopPort != 0 {
		if l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", e.DesktopPort)); err == nil {
			l.Close()
			return e.DesktopPort, nil
		}
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	e.DesktopPort = port
	return port, e.Save()
}

// portFree reports whether nothing listens on 127.0.0.1:port.
func portFree(port int) bool {
	l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return false
	}
	l.Close()
	return true
}

// forwardSSH forwards 127.0.0.1:local on this Mac to the environment's localhost:remote over
// ssh (regent's host entry alias), for when Rex isn't here. ready runs once the port
// answers; then it runs until ssh ends or Ctrl-C.
func forwardSSH(ctx context.Context, alias string, local, remote int, ready func()) error {
	c := exec.CommandContext(ctx, "ssh", "-N", "-o", "BatchMode=yes", "-o", "ExitOnForwardFailure=yes",
		"-L", fmt.Sprintf("127.0.0.1:%d:localhost:%d", local, remote), alias)
	c.Stdout, c.Stderr = os.Stderr, os.Stderr
	if err := c.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	deadline := time.Now().Add(20 * time.Second)
	for {
		select {
		case err := <-done:
			if err == nil {
				err = errors.New("ssh ended")
			}
			return fmt.Errorf("forward over ssh to %s: %w", alias, err)
		case <-time.After(100 * time.Millisecond):
		}
		if conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", local), 200*time.Millisecond); err == nil {
			conn.Close()
			ready()
			break
		}
		if time.Now().After(deadline) {
			_ = c.Process.Kill()
			return fmt.Errorf("forward over ssh to %s: port %d didn't open", alias, local)
		}
	}
	if err := <-done; err != nil && ctx.Err() == nil {
		return fmt.Errorf("forward over ssh to %s: %w", alias, err)
	}
	return nil
}
