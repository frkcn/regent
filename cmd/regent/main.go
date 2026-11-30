// Command regent creates isolated Linux environments on Apple container and registers
// each one as a Rex host, reachable over Tailscale (default) with ssh as the backup.
//
// This package only reads flags, calls internal/env and prints results; see
// docs/adr/0001-package-structure.md.
package main

import (
	"context"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/frkcn/regent/internal/env"
	"github.com/frkcn/regent/internal/progress"
	"github.com/frkcn/regent/internal/rexhost"
	"github.com/frkcn/regent/internal/run"
	"github.com/frkcn/regent/internal/sshconf"
	"github.com/frkcn/regent/internal/tui"
	"github.com/frkcn/regent/internal/ui"
	"github.com/frkcn/regent/internal/vm/applecontainer"
)

var version = "dev"

// app holds what the commands share: flags and the trace of this run.
type app struct {
	quiet   bool
	verbose bool
	trace   *run.Trace
}

func (a *app) runner() run.Runner { return run.OS{Verbose: a.verbose, Trace: a.trace} }

func (a *app) deps() env.Deps {
	r := a.runner()
	cache, err := os.UserCacheDir()
	if err != nil {
		cache = os.TempDir()
	}
	return env.Deps{
		VM:       applecontainer.Backend{R: r},
		Rex:      rexhost.CLI{R: r},
		SSH:      sshconf.Manager{R: r},
		FindKey:  env.FindKey,
		CacheDir: filepath.Join(cache, "regent", "build"),
	}
}

// progress starts the terminal display: every step (design option A) or one live line
// per phase with --quiet (option C). Steps are traced when REGENT_TRACE is set.
func (a *app) progress() (*ui.Progress, progress.Reporter) {
	mode := ui.Full
	if a.quiet {
		mode = ui.Quiet
	}
	p := ui.New(mode)
	return p, traced(p, a.trace)
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	a := &app{}
	if os.Getenv("REGENT_TRACE") != "" {
		a.trace = run.NewTrace()
	}
	root := &cobra.Command{
		Use:   "regent",
		Short: "Disposable Linux environments on your Mac, each one a Rex host",
		Long: "Disposable Linux environments on your Mac, each one a Rex host.\n\n" +
			"Run regent with no arguments in a terminal to open the dashboard.",
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !interactive() {
				return cmd.Help()
			}
			d := a.deps()
			return tui.Run(cmd.Context(), func(ctx context.Context) ([]env.Row, error) { return env.List(ctx, d) })
		},
	}
	root.PersistentFlags().BoolVarP(&a.verbose, "verbose", "v", false, "print every command regent runs")
	root.PersistentFlags().BoolVarP(&a.quiet, "quiet", "q", false, "one live line instead of every step")
	root.AddCommand(a.createCmd(), a.startCmd(), a.stopCmd(), a.rmCmd(), a.lsCmd(), a.sshCmd(),
		a.agentsCmd(), a.doctorCmd(), a.traceCmd(), a.tailnetWaitCmd())

	err := root.ExecuteContext(ctx)
	if a.trace != nil {
		saveTrace(a.trace, strings.Join(os.Args[1:], " "))
	}
	if err != nil {
		ui.PrintError(explain(err))
		os.Exit(1)
	}
}

// interactive reports whether a person is at the terminal (stdin and stderr are TTYs).
func interactive() bool {
	return term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stderr.Fd()))
}
