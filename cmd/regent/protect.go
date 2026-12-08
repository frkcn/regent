package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/frkcn/regent/internal/env"
	"github.com/frkcn/regent/internal/store"
	"github.com/frkcn/regent/internal/ui"
)

func (a *app) protectCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "protect NAME",
		Short: "Keep an environment from being deleted: rm, reset --wipe and snapshot restore refuse it",
		Long: "Protect an environment you want to keep: regent rm, regent reset --wipe and regent\n" +
			"snapshot restore refuse it, even with --yes, so an agent or a script can't delete its\n" +
			"home by mistake. Everything else works as before. regent unprotect turns it off, and\n" +
			"asks a person to confirm.",
		Example: "  regent protect dev\n  regent create dev --protect",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := env.SetProtected(cmd.Context(), args[0], true); err != nil {
				return err
			}
			t := ui.Stdout
			fmt.Printf("%s %s is protected %s\n", t.Paint(ui.Success, t.G(ui.GDone)), args[0],
				t.Dim("(rm, reset --wipe and snapshot restore refuse it; regent unprotect "+args[0]+" turns it off)"))
			return nil
		},
	}
}

func (a *app) unprotectCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "unprotect NAME",
		Short: "Allow an environment to be deleted again (asks you to confirm in a terminal)",
		Long: "Turn off an environment's protection (regent protect). It asks you to type the name,\n" +
			"and there is no flag to skip that: protection is there so that only a person can undo it.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			e, err := store.Load(name)
			if errors.Is(err, store.ErrNotFound) {
				return &env.Error{Op: "unprotect", Env: name, Kind: env.NotFound}
			} else if err != nil {
				return err
			}
			if !e.Protected {
				fmt.Printf("%s isn't protected\n", name)
				return nil
			}
			if err := confirmUnprotect(name); err != nil {
				return err
			}
			if err := env.SetProtected(cmd.Context(), name, false); err != nil {
				return err
			}
			t := ui.Stdout
			fmt.Printf("%s %s is no longer protected\n", t.Paint(ui.Success, t.G(ui.GDone)), name)
			return nil
		},
	}
}

// confirmUnprotect asks the person at the terminal to type the name. Without a terminal it
// fails: whoever protected the environment meant to keep scripts and agents from undoing it.
func confirmUnprotect(name string) error {
	if !interactive() {
		return &ui.Problem{What: "Unprotecting " + name + " needs a person at a terminal",
			Why: "Protection keeps agents and scripts from deleting it, so only someone typing its name can turn it off.",
			Fix: "ask the user to run: regent unprotect " + name}
	}
	t := ui.Stderr
	fmt.Fprintf(os.Stderr, "This lets %s be deleted again (rm, reset --wipe, snapshot restore).\n", t.Bold(name))
	fmt.Fprintf(os.Stderr, "\nType %s to confirm: ", t.Bold(name))
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != name {
		return &ui.Problem{What: "Still protected", Why: "The name didn't match."}
	}
	fmt.Fprintln(os.Stderr)
	return nil
}

// refuseProtected fails a command that would delete a protected environment's home,
// before it asks the user to confirm something it would refuse anyway.
func refuseProtected(op, name string) error {
	if e, err := store.Load(name); err == nil && e.Protected {
		return &env.Error{Op: op, Env: name, Kind: env.Protected}
	}
	return nil
}
