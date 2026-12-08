package main

import (
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/frkcn/regent/internal/env"
	"github.com/frkcn/regent/internal/store"
	"github.com/frkcn/regent/internal/ui"
)

func (a *app) snapshotCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "snapshot",
		Short: "Save, list, restore and delete copies of an environment (system and home)",
		Long: "A snapshot is a copy of an environment's system and home. Taking one stops the\n" +
			"environment for a few seconds. Copies are APFS clones: they take space only as the\n" +
			"environment changes. Snapshots outlive the environment (rm keeps them).",
	}
	create := &cobra.Command{
		Use:     "create NAME [SNAPSHOT]",
		Short:   "Save a snapshot of an environment (named by date if not given)",
		Example: "  regent snapshot create dev\n  regent snapshot create dev before-upgrade",
		Args:    cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			snap := time.Now().Format("20060102-150405")
			if len(args) == 2 {
				snap = args[1]
			} else {
				snap = "s" + snap
			}
			if err := ensureFor(cmd.Context(), args[0]); err != nil {
				return err
			}
			p, rep := a.progress()
			s, err := env.TakeSnapshot(cmd.Context(), a.deps(), args[0], snap, rep)
			p.Stop()
			if err != nil && (env.KindOf(err) != env.Project || s == nil) {
				return err
			}
			// On a Project error the snapshot is saved and a project command failed as the
			// environment started again: report the snapshot, then the failure.
			t := ui.Stdout
			fmt.Printf("%s Snapshot %s of %s  %s\n", t.Paint(ui.Success, t.G(ui.GDone)), t.Bold(s.Name), s.Env,
				t.Dim("restore: regent snapshot restore "+s.Env+" "+s.Name+" · fork: regent fork "+s.Env+" NEW --from "+s.Name))
			return err
		},
	}
	ls := &cobra.Command{
		Use:   "ls [NAME]",
		Short: "List snapshots (of one environment, or all)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := ""
			if len(args) == 1 {
				name = args[0]
			}
			snaps, err := env.Snapshots(name)
			if err != nil {
				return err
			}
			t := ui.Stdout
			if len(snaps) == 0 {
				fmt.Println("No snapshots.")
				return nil
			}
			var rows [][]string
			for _, s := range snaps {
				rows = append(rows, []string{t.Bold(s.Env), s.Name, s.Created.Local().Format("2 Jan 15:04"), s.Source.Profile})
			}
			ui.Table(os.Stdout, t, []string{"ENVIRONMENT", "SNAPSHOT", "TAKEN", "PROFILE"}, rows)
			return nil
		},
	}
	rm := &cobra.Command{
		Use:   "rm NAME SNAPSHOT",
		Short: "Delete a snapshot",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := env.DeleteSnapshot(cmd.Context(), a.deps(), args[0], args[1]); err != nil {
				return &ui.Problem{What: err.Error(), Fix: "regent snapshot ls " + args[0]}
			}
			fmt.Printf("%s Snapshot %s of %s deleted\n", ui.Stdout.Paint(ui.Success, ui.Stdout.G(ui.GDone)), args[1], args[0])
			return nil
		},
	}
	var yes bool
	restore := &cobra.Command{
		Use:   "restore NAME SNAPSHOT",
		Short: "Put an environment back to a snapshot: its system and home (changes since are lost)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := refuseProtected("restore", args[0]); err != nil {
				return err
			}
			if !yes {
				if err := confirmRestore(args[0], args[1]); err != nil {
					return err
				}
			}
			if err := ensureFor(cmd.Context(), args[0]); err != nil {
				return err
			}
			began := time.Now()
			p, rep := a.progress()
			d := a.deps()
			if e, lerr := store.Load(args[0]); lerr == nil && e.Egress {
				var gerr error
				if d.Guard, gerr = ensureGuard(cmd.Context()); gerr != nil {
					p.Stop()
					return gerr
				}
			}
			res, err := env.RestoreSnapshot(cmd.Context(), d, args[0], args[1], rep)
			p.Stop()
			if err != nil && (env.KindOf(err) != env.Project || res == nil) {
				return err
			}
			// A failing project command leaves it running: report that, then the failure.
			a.finishInBackground(res)
			a.printResult(res, time.Since(began))
			return err
		},
	}
	restore.Flags().BoolVarP(&yes, "yes", "y", false, "don't ask")
	cmd.AddCommand(create, ls, rm, restore)
	return cmd
}

func (a *app) forkCmd() *cobra.Command {
	var from string
	cmd := &cobra.Command{
		Use:   "fork SOURCE NEW",
		Short: "Create an environment as a copy of another (its system and home), now or from a snapshot",
		Long: "Create NEW as a copy of SOURCE: same profile, agents, sharing and desktop, with SOURCE's\n" +
			"system and home as they are now (a snapshot is taken: SOURCE stops for a few\n" +
			"seconds) or as they were in snapshot --from. NEW joins the tailnet as its own device.",
		Example: "  regent fork dev dev2\n  regent fork dev experiment --from before-upgrade",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := ensureFor(cmd.Context(), args[0]); err != nil {
				return err
			}
			began := time.Now()
			p, rep := a.progress()
			d := a.deps()
			if e, lerr := store.Load(args[0]); lerr == nil && e.Egress {
				var gerr error
				if d.Guard, gerr = ensureGuard(cmd.Context()); gerr != nil {
					p.Stop()
					return gerr
				}
			}
			res, err := env.Fork(cmd.Context(), d, args[0], from, args[1], rep)
			if cfg, cerr := store.LoadConfig(); cerr == nil {
				_ = syncPolicy(cfg)
			}
			p.Stop()
			if err != nil && (env.KindOf(err) != env.Project || res == nil) {
				return err
			}
			// A failing project command (in the fork, or in SOURCE as it started again) leaves
			// the fork made and running: set it up and report it, then the failure.
			if res.Env.Ports != "" {
				if perr := ensurePortsService(); perr != nil {
					fmt.Fprintf(os.Stderr, "%s port forwarding: %v\n", ui.Stderr.Paint(ui.Warning, ui.Stderr.G(ui.GWarning)), perr)
				}
			}
			a.finishInBackground(res)
			a.printResult(res, time.Since(began))
			a.rexAppAdd(res)
			return err
		},
	}
	cmd.Flags().StringVar(&from, "from", "", "a snapshot of SOURCE (see regent snapshot ls); default: take one now")
	return cmd
}
