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
		if err := set(v.flag, v.value); err != nil {
			return &ui.Problem{What: fmt.Sprintf("%s in %s: %v", v.flag, f.Path, err)}
		}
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
	f, err := loadProject(e.Project)
	if err != nil {
		return nil, err
	}
	s := stepsFrom(f)
	return &s, nil
}

func (a *app) upCmd() *cobra.Command {
	var path string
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
				if e.Project != "" && e.Project != f.Path {
					ui.Callout(ui.Warning, name+" was made from "+e.Project, "starting it as it is; pass a NAME to make another")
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
			return create.RunE(create, []string{name})
		},
	}
	cmd.Flags().StringVarP(&path, "file", "f", "", "the project file (default: regent.toml here or in a folder above)")
	return cmd
}
