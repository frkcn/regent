package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/frkcn/regent/internal/env"
	"github.com/frkcn/regent/internal/project"
	"github.com/frkcn/regent/internal/store"
	"github.com/frkcn/regent/internal/ui"
)

// loadProject reads a regent.toml, as a Problem the user can act on when it's wrong.
func loadProject(path string) (*project.File, error) {
	f, err := project.Load(path)
	if err != nil {
		return nil, &ui.Problem{What: "Can't use " + path, Why: err.Error(),
			Fix: "fix the file; regent.toml is described at https://regent.c4n.dev/docs/guides/project/"}
	}
	return f, nil
}

// applyProject sets create's flags from a regent.toml, except the ones given on the
// command line, which win. Set marks a flag as given, so create doesn't ask for it either.
func applyProject(cmd *cobra.Command, f *project.File, o *env.CreateOptions) error {
	flags := cmd.Flags()
	set := func(name, value string) error {
		if value == "" || flags.Changed(name) {
			return nil
		}
		return flags.Set(name, value)
	}
	vals := []struct{ flag, value string }{
		{"profile", f.Profile},
		{"memory", f.Memory},
		{"network", f.Network},
		{"idle-stop", f.IdleStop},
		{"egress", f.Egress},
		{"ports", f.Ports},
		{"allow", strings.Join(f.Allow, ",")},
	}
	if f.CPUs > 0 {
		vals = append(vals, struct{ flag, value string }{"cpus", strconv.Itoa(f.CPUs)})
	}
	if f.Desktop != nil {
		vals = append(vals, struct{ flag, value string }{"desktop", strconv.FormatBool(*f.Desktop)})
	}
	if f.Agents != nil {
		ag := strings.Join(*f.Agents, ",")
		if ag == "" {
			ag = "none"
		}
		vals = append(vals, struct{ flag, value string }{"agents", ag})
	}
	for _, v := range vals {
		if v.flag == "allow" && flags.Lookup("egress").Value.String() != "guarded" {
			continue // --egress open given: the file's hosts don't apply
		}
		if err := set(v.flag, v.value); err != nil {
			return &ui.Problem{What: fmt.Sprintf("%s in %s: %v", v.flag, f.Path, err)}
		}
	}
	// The file may come from anyone, so what reaches beyond the machine (shared logins,
	// the tailnet, this Mac's ports) is only what's given here, not the saved defaults.
	for _, v := range []struct{ flag, value string }{{"share", "none"}, {"network", netSSH}, {"ports", "off"}} {
		if v.flag == "network" && flags.Changed("no-tailscale") {
			continue
		}
		if err := set(v.flag, v.value); err != nil {
			return err
		}
	}
	if len(f.Allow) > 0 && flags.Lookup("egress").Value.String() == "guarded" {
		ui.Callout(ui.Info, "regent.toml lets it reach "+strings.Join(f.Allow, ", "), "besides the hosts guarded environments always reach")
	}
	if !flags.Changed("mount") {
		for _, m := range f.Mounts {
			if err := flags.Set("mount", m); err != nil {
				return err
			}
		}
	}
	o.Project = f.Path
	o.Steps = stepsFrom(f)
	return nil
}

func stepsFrom(f *project.File) env.Steps {
	return env.Steps{Provision: f.Provision, Boot: f.Boot, Ready: f.Ready, ReadyTimeout: f.ReadyTimeout}
}

// projectSteps reads the commands of e's regent.toml again, for a reset: nil when it has
// none or the file is gone (the reset uses the ones kept from before).
func projectSteps(e *store.Env) (*env.Steps, error) {
	if e.Project == "" {
		return nil, nil
	}
	if _, err := os.Stat(e.Project); err != nil {
		ui.Callout(ui.Info, e.Project+" is gone", "running the commands kept from when "+e.Name+" was made")
		return nil, nil
	}
	f, err := project.LoadSteps(e.Project)
	if err != nil {
		return nil, &ui.Problem{What: "Can't use " + e.Project, Why: err.Error(), Fix: "fix the file, then reset again"}
	}
	s := stepsFrom(f)
	return &s, nil
}

// upExisting decides whether regent up may start e, an environment with the name it
// wants, for the project file at path: when e was made from that file, or the user named
// it. A name that only came from the file doesn't get an environment the file didn't make.
func upExisting(e *store.Env, path string, named bool) error {
	if sameFile(e.Project, path) {
		return nil
	}
	from := "without a project file"
	if e.Project != "" {
		from = "from " + e.Project
	}
	if !named {
		return &ui.Problem{What: "An environment named " + e.Name + " already exists",
			Why: "it was made " + from + ", not from " + path,
			Fix: "regent up NEW-NAME to make this project's environment, or regent up " + e.Name + " to start that one"}
	}
	ui.Callout(ui.Warning, e.Name+" was made "+from, "starting it as it is")
	return nil
}

// sameFile reports whether a and b are the same file, however each was reached (a
// symlink, /tmp for /private/tmp, another case on APFS).
func sameFile(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	fa, err1 := os.Stat(a)
	fb, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(fa, fb)
}

func (a *app) upCmd() *cobra.Command {
	var path string
	passed := []string{"share", "network", "ports", "egress", "protect"}
	cmd := &cobra.Command{
		Use:   "up [NAME]",
		Short: "Create or start this project's environment, from its regent.toml",
		Long: "Find regent.toml in this folder or the nearest one above it, and create the environment\n" +
			"it describes, or start it if it exists. NAME defaults to the file's name, else the\n" +
			"folder's. The file's provision commands run on create (and reset), its boot commands on\n" +
			"every start, then its ready check.",
		Example: "  regent up\n  regent up api-2\n  regent up --file ../api/regent.toml",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if path == "" {
				p, err := project.Find(".")
				if err != nil {
					return &ui.Problem{What: "No regent.toml here", Why: err.Error(),
						Fix: "write one (https://regent.c4n.dev/docs/guides/project/), or regent create NAME"}
				}
				path = p
			}
			f, err := loadProject(path)
			if err != nil {
				return err
			}
			name := f.EnvName()
			if len(args) == 1 {
				name = args[0]
			}
			if e, err := store.Load(name); err == nil {
				if err := upExisting(e, f.Path, len(args) == 1); err != nil {
					return err
				}
				if liveState(e) == "running" {
					t := ui.Stdout
					fmt.Printf("%s %s is running  %s\n", t.Paint(ui.Success, t.G(ui.GDone)), t.Bold(name), t.Dim("regent ssh "+name))
					return nil
				}
				start := a.startCmd()
				start.SetContext(cmd.Context())
				return start.RunE(start, []string{name})
			}
			create := a.createCmd()
			create.SetContext(cmd.Context())
			if err := create.Flags().Set("file", f.Path); err != nil {
				return err
			}
			for _, name := range passed {
				if fl := cmd.Flags().Lookup(name); fl.Changed {
					if err := create.Flags().Set(name, fl.Value.String()); err != nil {
						return err
					}
				}
			}
			return create.RunE(create, []string{name})
		},
	}
	cmd.Flags().StringVarP(&path, "file", "f", "", "the project file (default: regent.toml here or in a folder above)")
	// What a project file can't turn on, given here for a new environment (as create takes them).
	cmd.Flags().String("share", "", "logins and settings to share, as regent create --share (default: none)")
	cmd.Flags().String("network", "", "tailnet or ssh, as regent create --network (default: ssh)")
	cmd.Flags().String("ports", "", "auto or off, as regent create --ports (default: off)")
	cmd.Flags().String("egress", "", "guarded or open, as regent create --egress")
	cmd.Flags().Bool("protect", false, "protect it, as regent create --protect")
	return cmd
}
