// Command regent creates isolated Linux environments on Apple `container` and registers
// each one as a Rex host, reachable over Tailscale (default) with ssh as the backup.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/frkcn/regent/internal/execx"
	"github.com/frkcn/regent/internal/ui"
)

var version = "dev"

// quiet selects the one-line progress (design option C) instead of the full list (A).
var quiet bool

func progressMode() ui.Mode {
	if quiet {
		return ui.Quiet
	}
	return ui.Full
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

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
			return runDashboard(cmd.Context())
		},
	}
	root.PersistentFlags().BoolVarP(&execx.Verbose, "verbose", "v", false, "print every command regent runs")
	root.PersistentFlags().BoolVarP(&quiet, "quiet", "q", false, "one live line instead of every step")
	root.AddCommand(createCmd(), startCmd(), stopCmd(), rmCmd(), lsCmd(), sshCmd(), agentsCmd(), doctorCmd())

	if err := root.ExecuteContext(ctx); err != nil {
		ui.PrintError(err)
		os.Exit(1)
	}
}
