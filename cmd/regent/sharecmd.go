package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/charmbracelet/huh"
	"github.com/spf13/cobra"

	"github.com/frkcn/regent/internal/share"
	"github.com/frkcn/regent/internal/store"
	"github.com/frkcn/regent/internal/ui"
)

func (a *app) shareCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "share",
		Short: "Logins and settings your environments share",
		Long: "Environments can share logins and settings: log in once inside any environment and\n" +
			"every environment sharing that item is logged in too. Items live on this Mac in\n" +
			share.Dir() + " (private to you) and are mounted only into the\n" +
			"environments that share them. Anything running in such an environment can read them.\n\n" +
			"Choose per environment with create --share or reset --share; set the default with\n" +
			"regent config set share ITEM,ITEM.",
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "ls",
		Short: "List shareable items, whether they're logged in, and which environments share them",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			envs, err := store.List()
			if err != nil {
				return err
			}
			t := ui.Stdout
			var rows [][]string
			for _, it := range share.Items {
				var users []string
				for _, e := range envs {
					for _, s := range e.Share {
						if s == it.ID {
							users = append(users, e.Name)
						}
					}
				}
				used := strings.Join(users, ",")
				if used == "" {
					used = t.Dim("–")
				}
				rows = append(rows, []string{t.Bold(it.ID), it.Name, loginState(t, it), used})
			}
			ui.Table(os.Stdout, t, []string{"ITEM", "NAME", "LOGGED IN", "SHARED BY"}, rows)
			fmt.Println(t.Dim("\nLog in once inside any environment that shares an item; the others pick it up."))
			return nil
		},
	})
	var gitName, gitEmail string
	gitCmd := &cobra.Command{
		Use:     "git",
		Short:   "Set the git identity environments sharing git commit with",
		Example: "  regent share git\n  regent share git --name 'Ada' --email ada@example.com",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if gitName == "" || gitEmail == "" {
				n, e := share.MacGitIdentity(cmd.Context())
				if gitName == "" {
					gitName = n
				}
				if gitEmail == "" {
					gitEmail = e
				}
				if !interactive() {
					return &ui.Problem{What: "Name and email needed", Fix: "regent share git --name NAME --email EMAIL"}
				}
				if err := huh.NewForm(huh.NewGroup(
					huh.NewInput().Title("Name").Value(&gitName).Validate(nonEmpty),
					huh.NewInput().Title("Email").Value(&gitEmail).Validate(nonEmpty),
				)).WithOutput(os.Stderr).WithTheme(huhTheme()).Run(); err != nil {
					return cancelled(err)
				}
			}
			if err := share.WriteGitIdentity(strings.TrimSpace(gitName), strings.TrimSpace(gitEmail)); err != nil {
				return err
			}
			fmt.Printf("%s git identity: %s <%s>\n", ui.Stdout.Paint(ui.Success, ui.Stdout.G(ui.GDone)), gitName, gitEmail)
			return nil
		},
	}
	gitCmd.Flags().StringVar(&gitName, "name", "", "git user.name")
	gitCmd.Flags().StringVar(&gitEmail, "email", "", "git user.email")
	var yes bool
	forget := &cobra.Command{
		Use:   "forget ITEM",
		Short: "Delete an item's shared login and settings: every environment sharing it is logged out",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ids, err := share.Parse(args[0])
			if err != nil || len(ids) != 1 {
				return &ui.Problem{What: fmt.Sprintf("Unknown item %q", args[0]), Fix: "regent share ls"}
			}
			if !yes {
				if !interactive() {
					return &ui.Problem{What: "Forgetting a shared item needs confirmation", Fix: "regent share forget " + ids[0] + " --yes"}
				}
				ok := false
				if err := huh.NewForm(huh.NewGroup(huh.NewConfirm().Title("Delete the shared " + ids[0] + " (login and settings) for every environment?").Value(&ok))).
					WithOutput(os.Stderr).WithTheme(huhTheme()).Run(); err != nil || !ok {
					return &ui.Problem{What: "Nothing deleted"}
				}
			}
			if err := os.RemoveAll(share.ItemDir(ids[0])); err != nil {
				return err
			}
			if err := share.Ensure(ids); err != nil {
				return err
			}
			fmt.Printf("%s %s forgotten\n", ui.Stdout.Paint(ui.Success, ui.Stdout.G(ui.GDone)), ids[0])
			return nil
		},
	}
	forget.Flags().BoolVarP(&yes, "yes", "y", false, "don't ask")
	cmd.AddCommand(gitCmd, forget)
	return cmd
}

func loginState(t ui.Theme, it share.Item) string {
	in, known := it.IsLoggedIn()
	switch {
	case !known && share.Empty(it.ID):
		return t.Dim("–")
	case !known:
		return t.Dim("in use")
	case in:
		return t.Paint(ui.Success, t.G(ui.GDone))
	case it.ID == "git":
		return t.Dim("not set · regent share git")
	default:
		return t.Dim("no · " + it.Login + " (inside)")
	}
}
