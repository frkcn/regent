package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/frkcn/regent/internal/env"
	"github.com/frkcn/regent/internal/ui"
)

func (a *app) tailnetCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tailnet",
		Short: "Manage regent's devices in your tailnet",
		Long: `Regent's tailnet credentials live in ~/.config/regent/config.toml as secret
references (op://Vault/Item/field, keychain:SERVICE/ACCOUNT, file:PATH, env:NAME):

  [tailscale]
  oauth_client_id     = "op://Personal/Tailscale Regent/Client ID"
  oauth_client_secret = "op://Personal/Tailscale Regent/Client secret"
  auth_key            = "op://Personal/Tailscale Regent/Auth Key"   # fallback

With an OAuth client (scopes devices:core and auth_keys, write, for tag:regent), regent
creates a one-time key for each environment and deletes its device on rm. Without one,
it uses the reusable auth key, and devices must be deleted by hand.`,
	}
	var yes bool
	prune := &cobra.Command{
		Use:   "prune",
		Short: "Delete tag:regent devices that belong to no environment",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			d := a.deps()
			if d.Devices == nil {
				return &ui.Problem{What: "No Tailscale OAuth client is configured", Fix: "regent tailnet --help"}
			}
			orphans, err := env.Orphans(cmd.Context(), d)
			if err != nil {
				return &ui.Problem{What: "Couldn't list tailnet devices", Why: err.Error()}
			}
			t := ui.Stdout
			if len(orphans) == 0 {
				fmt.Println(t.Paint(ui.Success, t.G(ui.GDone)) + " No leftover devices.")
				return nil
			}
			var rows [][]string
			for _, o := range orphans {
				seen := "–"
				if !o.LastSeen.IsZero() {
					seen = o.LastSeen.Local().Format("2 Jan 15:04")
				}
				rows = append(rows, []string{t.Bold(o.Name), o.Hostname, seen})
			}
			ui.Table(os.Stdout, t, []string{"DEVICE", "HOST", "LAST SEEN"}, rows)
			if !yes {
				if !interactive() {
					return &ui.Problem{What: "Deleting devices needs confirmation", Fix: "regent tailnet prune --yes"}
				}
				fmt.Fprintf(os.Stderr, "\nDelete these %d device(s) from your tailnet? [y/N] ", len(orphans))
				line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
				if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
					return &ui.Problem{What: "Nothing deleted"}
				}
			}
			p, rep := a.progress()
			failed := 0
			for _, o := range orphans {
				st := rep.Step("Delete " + o.Name)
				st.Start()
				if err := d.Devices.DeleteDevice(cmd.Context(), o.ID); err != nil {
					failed++
					st.Fail(err.Error())
					continue
				}
				st.Done("")
			}
			p.Stop()
			if failed > 0 {
				return &ui.Problem{What: fmt.Sprintf("%d device(s) couldn't be deleted", failed)}
			}
			return nil
		},
	}
	prune.Flags().BoolVarP(&yes, "yes", "y", false, "don't ask for confirmation")
	cmd.AddCommand(a.tailnetSetupCmd(), prune)
	return cmd
}
