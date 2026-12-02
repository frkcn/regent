package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/frkcn/regent/internal/env"
	"github.com/frkcn/regent/internal/store"
	"github.com/frkcn/regent/internal/ui"
)

// screenCmd runs Screen Relay's client commands in an environment over ssh: what an agent
// needs to see and use a desktop (Linux with --desktop, and macOS) without a viewer.
func (a *app) screenCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "screen NAME COMMAND [ARGS...]",
		Short: "See and control an environment's screen: screenshot, click, type, key (for agents)",
		Long: "Run a Screen Relay command in the environment, for agents and scripts: screenshot,\n" +
			"click, move, scroll, key, type, input, clipboard, status (regent screen NAME help).\n" +
			"Coordinates are fractions of the screen, from 0 to 1. A screenshot is saved on this\n" +
			"Mac: regent screen NAME screenshot FILE (default NAME-screen.png; - for stdout).",
		Example: "  regent screen web screenshot shot.png\n  regent screen web click 0.5 0.25\n" +
			"  regent screen web type 'hello'\n  regent screen web key ctrl+l",
		DisableFlagParsing: true, // flags belong to screen-relay
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
				return cmd.Help()
			}
			if len(args) < 2 {
				return &ui.Problem{What: "regent screen needs a command after the name", Fix: "regent screen " + args[0] + " screenshot (or: regent screen " + args[0] + " help)"}
			}
			name, sub, rest := args[0], args[1], args[2:]
			e, err := store.Load(name)
			if err != nil {
				return &env.Error{Op: "screen", Env: name, Kind: env.NotFound}
			}
			if !e.Desktop && e.Backend != "tart" {
				return &ui.Problem{What: name + " has no desktop", Fix: "regent reset " + name + " --desktop"}
			}
			if sub == "run" {
				return screenRun(cmd.Context(), e, rest)
			}
			if sub != "screenshot" {
				return execProcess(screenSSH(e, append([]string{sub}, rest...)))
			}
			// screenshot [FILE] [flags]: the PNG comes over ssh's stdout into FILE here.
			file, flags := name+"-screen.png", rest
			if len(rest) > 0 && !strings.HasPrefix(rest[0], "--") {
				file, flags = rest[0], rest[1:]
			}
			argv := screenSSH(e, append([]string{"screenshot", "-"}, flags...))
			c := exec.CommandContext(cmd.Context(), argv[0], argv[1:]...)
			var png, errb bytes.Buffer
			c.Stdout, c.Stderr = &png, &errb
			if err := c.Run(); err != nil {
				return &ui.Problem{What: "No screenshot of " + name, Why: strings.TrimSpace(errb.String())}
			}
			if file == "-" {
				_, err := os.Stdout.Write(png.Bytes())
				return err
			}
			if err := os.WriteFile(file, png.Bytes(), 0o644); err != nil {
				return err
			}
			fmt.Println(file)
			return nil
		},
	}
	return cmd
}

// screenRun starts an app on the environment's screen. Screen Relay prints its pid on
// stdout and a block of details on stderr; scripts still get the pid alone, and a
// terminal gets one line instead of the block.
func screenRun(ctx context.Context, e *store.Env, args []string) error {
	argv := screenSSH(e, append([]string{"run"}, args...))
	c := exec.CommandContext(ctx, argv[0], argv[1:]...)
	var out, details bytes.Buffer
	c.Stdout, c.Stderr = &out, &details
	if err := c.Run(); err != nil {
		return &ui.Problem{What: "Nothing started on " + e.Name + "'s screen", Why: strings.TrimSpace(details.String())}
	}
	fmt.Print(screenRunResult(ui.Stdout, e.Name, out.String(), details.String(), args))
	return nil
}

// screenRunResult is what regent screen NAME run prints: the pid for scripts, or one line
// naming the app (from Screen Relay's "Started APP", else the command after --).
func screenRunResult(t ui.Theme, name, pid, details string, args []string) string {
	pid = strings.TrimSpace(pid)
	if !t.TTY {
		return pid + "\n"
	}
	app := ""
	if first, _, _ := strings.Cut(details, "\n"); strings.HasPrefix(first, "Started ") {
		app = strings.TrimSpace(strings.TrimPrefix(first, "Started "))
	}
	if app == "" {
		for i, a := range args {
			if a == "--" && i+1 < len(args) {
				app = filepath.Base(args[i+1])
				break
			}
		}
	}
	return fmt.Sprintf("%s Started %s on %s %s %s\n", t.Paint(ui.Success, t.G(ui.GDone)), t.Bold(app), name,
		t.Dim("(pid "+pid+")"), t.Dim("· output: regent screen "+name+" logs apps"))
}

// screenSSH is the ssh command that runs screen-relay with args in e, in a login shell (it
// sets PATH, and on macOS the engine's address and token).
func screenSSH(e *store.Env, args []string) []string {
	q := make([]string, len(args))
	for i, a := range args {
		q[i] = shellQuote(a)
	}
	return []string{"ssh", "-o", "BatchMode=yes", e.ContainerName(), "bash -lc " + shellQuote("screen-relay "+strings.Join(q, " "))}
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
