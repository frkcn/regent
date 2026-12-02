package main

import (
	"fmt"
	"sort"

	"github.com/spf13/cobra"

	"github.com/frkcn/regent/internal/env"
	"github.com/frkcn/regent/internal/ui"
)

func (a *app) pruneCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "prune",
		Short: "Delete images no environment or snapshot uses (Linux and macOS), and old build files",
		Long: "regent builds a new image whenever a profile or an environment's add-ons change, and keeps\n" +
			"the old one; macOS images take tens of GB. prune deletes every regent image that no\n" +
			"environment or snapshot uses. The next create with that setup builds it again.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			res, err := env.Prune(cmd.Context(), a.deps())
			if err != nil {
				return err
			}
			t := ui.Stdout
			for _, img := range res.Images {
				fmt.Printf("%s deleted %s\n", t.Paint(ui.Success, t.G(ui.GDone)), img)
			}
			var failed []string
			for k := range res.Failed {
				failed = append(failed, k)
			}
			sort.Strings(failed)
			for _, k := range failed {
				fmt.Printf("%s %s: %v\n", t.Paint(ui.Warning, t.G(ui.GWarning)), k, res.Failed[k])
			}
			if len(res.Images) == 0 && len(failed) == 0 {
				fmt.Println("Nothing to delete: every image is in use.")
			}
			if len(failed) > 0 {
				return &ui.Problem{What: fmt.Sprintf("%d image(s) couldn't be deleted", len(failed)), Fix: "regent prune again; if it keeps failing, check the backend (regent doctor)"}
			}
			return nil
		},
	}
}
