// Command regent creates isolated Linux environments on Apple `container` and registers
// each one as a Rex host, reachable over Tailscale (default) with ssh as the backup.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/frkcn/regent/internal/execx"
)

var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	root := &cobra.Command{
		Use:           "regent",
		Short:         "Disposable Linux environments on your Mac, each one a Rex host",
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.PersistentFlags().BoolVarP(&execx.Verbose, "verbose", "v", false, "print every command regent runs")
	root.AddCommand(createCmd(), startCmd(), stopCmd(), rmCmd(), lsCmd(), sshCmd(), agentsCmd(), doctorCmd())

	if err := root.ExecuteContext(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

var colorStderr = term.IsTerminal(int(os.Stderr.Fd())) && os.Getenv("NO_COLOR") == ""

func step(format string, a ...any) {
	prefix := "==> "
	if colorStderr {
		prefix = "\033[1m==>\033[0m "
	}
	fmt.Fprintf(os.Stderr, prefix+format+"\n", a...)
}

func warn(format string, a ...any) {
	prefix := "warning: "
	if colorStderr {
		prefix = "\033[33mwarning:\033[0m "
	}
	fmt.Fprintf(os.Stderr, prefix+format+"\n", a...)
}
