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
		Long: "Environments can share logins and settings: log in once in any environment and every\n" +
			"environment sharing that item is logged in too. Items live on this Mac in\n" +
			share.Dir() + " (private to you) and are mounted only into the\n" +
			"environments that share them. Anything running in such an environment can read them.\n\n" +
			"Choose per environment with create --share or reset --share; set the default with\n" +
			"regent config set share ITEM,ITEM.",
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "ls",
		Short: "List shareable items, what's in the store, and which environments use them",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			envs, err := store.List()
			if err != nil {
				return err
			}
			t := ui.Stdout
			var rows [][]string
			for _, it := range share.Items {
				stored := t.Dim("empty")
				if !share.Empty(it.ID) {
					stored = fmtBytes(share.Size(it.ID))
				}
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
				onMac := t.Dim("–")
				if it.OnMac() {
					onMac = t.Paint(ui.Success, t.G(ui.GDone))
				}
				rows = append(rows, []string{t.Bold(it.ID), it.Name, stored, onMac, used})
			}
			ui.Table(os.Stdout, t, []string{"ITEM", "NAME", "IN STORE", "ON THIS MAC", "SHARED BY"}, rows)
			return nil
		},
	})
	var gitName, gitEmail string
	imp := &cobra.Command{
		Use:   "import ITEM",
		Short: "Copy an item from this Mac into the store: agent settings, the gh login, or the git identity",
		Example: "  regent share import claude-code   # settings, CLAUDE.md, skills; not the login\n" +
			"  regent share import gh            # this Mac's GitHub login\n" +
			"  regent share import git --name 'Ada' --email ada@example.com",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ids, err := share.Parse(args[0])
			if err != nil || len(ids) != 1 {
				return &ui.Problem{What: fmt.Sprintf("Unknown item %q", args[0]), Fix: "regent share ls"}
			}
			id, t := ids[0], ui.Stdout
			switch {
			case id == "git":
				if gitName == "" || gitEmail == "" {
					n, e := share.MacGitIdentity(cmd.Context())
					if gitName == "" {
						gitName = n
					}
					if gitEmail == "" {
						gitEmail = e
					}
					if interactive() {
						if err := huh.NewForm(huh.NewGroup(
							huh.NewInput().Title("Name").Value(&gitName).Validate(nonEmpty),
							huh.NewInput().Title("Email").Value(&gitEmail).Validate(nonEmpty),
						)).WithOutput(os.Stderr).WithTheme(huhTheme()).Run(); err != nil {
							return cancelled(err)
						}
					}
				}
				if err := share.WriteGitIdentity(gitName, gitEmail); err != nil {
					return err
				}
				fmt.Printf("%s git identity: %s <%s>\n", t.Paint(ui.Success, t.G(ui.GDone)), gitName, gitEmail)
			case id == "gh":
				user, err := share.ImportGH(cmd.Context())
				if err != nil {
					return &ui.Problem{What: "Couldn't copy the GitHub login", Why: err.Error()}
				}
				fmt.Printf("%s GitHub login %s copied; environments sharing gh can push with it\n", t.Paint(ui.Success, t.G(ui.GDone)), user)
			case share.CanImportSettings(id):
				copied, err := share.ImportSettings(id)
				if err != nil {
					return err
				}
				if len(copied) == 0 {
					return &ui.Problem{What: "Nothing to copy: this Mac has no settings for " + id}
				}
				fmt.Printf("%s copied %s\n", t.Paint(ui.Success, t.G(ui.GDone)), strings.Join(copied, ", "))
			default:
				return &ui.Problem{What: "Regent can't import " + id + " from this Mac", Fix: "log in once inside an environment that shares it"}
			}
			return nil
		},
	}
	imp.Flags().StringVar(&gitName, "name", "", "git user.name (git only)")
	imp.Flags().StringVar(&gitEmail, "email", "", "git user.email (git only)")
	var yes bool
	forget := &cobra.Command{
		Use:   "forget ITEM",
		Short: "Delete an item from the store: logs every environment sharing it out",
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
				if err := huh.NewForm(huh.NewGroup(huh.NewConfirm().Title("Delete the shared " + ids[0] + " (logins and settings) for every environment?").Value(&ok))).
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
	cmd.AddCommand(imp, forget)
	return cmd
}

func fmtBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}
