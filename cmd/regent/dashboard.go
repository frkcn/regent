package main

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"runtime"
	"runtime/debug"
	"strings"

	"github.com/spf13/cobra"

	"github.com/frkcn/regent/internal/env"
	"github.com/frkcn/regent/internal/store"
	"github.com/frkcn/regent/internal/tui"
	"github.com/frkcn/regent/internal/ui"
)

// dashboardCmd is the full-screen list of environments. It's a command of its own, not
// what bare regent does: an agent's shell can be a terminal too, and a bare regent
// should never take it over.
func (a *app) dashboardCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "dashboard",
		Aliases: []string{"dash"},
		Short:   "Open the dashboard: your environments, live, with keys to open, start, stop, reset, delete",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !interactive() {
				return &ui.Problem{What: "The dashboard needs a terminal", Fix: "regent ls (or regent ls --json)"}
			}
			d := a.deps()
			saved, _ := env.Saved()
			return tui.Run(cmd.Context(), saved, func(ctx context.Context) ([]env.Row, error) { return env.List(ctx, d) },
				func(ctx context.Context, name string) string {
					if e, err := store.Load(name); err == nil {
						return existingDesktop(ctx, e)
					}
					return ""
				})
		},
	}
}

// buildInfo is what this binary was built from.
type buildInfo struct {
	Version   string `json:"version"`
	Commit    string `json:"commit,omitempty"`
	Committed string `json:"committed,omitempty"` // the commit's time
	Modified  bool   `json:"modified,omitempty"`  // built from a tree with uncommitted changes
	Go        string `json:"go"`
}

// releaseVersion is a tagged module version: v0.1.0, v0.2.0-rc.1.
var releaseVersion = regexp.MustCompile(`^v\d+\.\d+\.\d+(-[0-9A-Za-z.]+)?$`)

func readBuildInfo() buildInfo {
	b := buildInfo{Version: version, Go: runtime.Version()}
	if bi, ok := debug.ReadBuildInfo(); ok {
		// go install github.com/frkcn/regent/cmd/regent@v0.1.0 records the module's version;
		// release builds set version with -ldflags "-X main.version=0.1.0". A build from a
		// checkout gets a pseudo-version (v0.0.0-20261202150711-84e24f1721c2+dirty): that
		// stays dev.
		if b.Version == "dev" && releaseVersion.MatchString(bi.Main.Version) {
			b.Version = strings.TrimPrefix(bi.Main.Version, "v")
		}
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				b.Commit = s.Value
			case "vcs.time":
				b.Committed = s.Value
			case "vcs.modified":
				b.Modified = s.Value == "true"
			}
		}
	}
	return b
}

func versionText() string {
	b := readBuildInfo()
	s := "regent " + b.Version
	if b.Commit != "" {
		s += "\ncommit: " + b.Commit
		if b.Modified {
			s += " (with uncommitted changes)"
		}
	}
	if b.Committed != "" {
		s += "\ncommitted: " + b.Committed
	}
	return s + "\ngo: " + b.Go
}

func (a *app) versionCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Print version information",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if asJSON {
				out, _ := json.MarshalIndent(readBuildInfo(), "", "  ")
				fmt.Println(string(out))
				return nil
			}
			fmt.Println(versionText())
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output version information as JSON")
	return cmd
}
