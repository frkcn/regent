package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/frkcn/regent/internal/env"
	"github.com/frkcn/regent/internal/project"
)

func TestApplyProjectFlagsWin(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, project.FileName)
	text := "cpus = 8\nmemory = \"16G\"\nagents = []\ndesktop = true\nnetwork = \"ssh\"\nmounts = [\".:/home/regent/app\"]\nprovision = [\"make deps\"]\n"
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := project.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	a := &app{}
	cmd := a.createCmd()
	if err := cmd.ParseFlags([]string{"--cpus", "2", "--network", "tailnet"}); err != nil {
		t.Fatal(err)
	}
	var o env.CreateOptions
	if err := applyProject(cmd, f, &o); err != nil {
		t.Fatal(err)
	}
	get := func(name string) string { return cmd.Flags().Lookup(name).Value.String() }
	for flag, want := range map[string]string{
		"cpus": "2", "network": "tailnet", // given: they win
		"memory": "16G", "agents": "none", "desktop": "true", // from the file
	} {
		if got := get(flag); got != want {
			t.Errorf("--%s = %q, want %q", flag, got, want)
		}
	}
	for _, flag := range []string{"memory", "agents", "desktop", "mount"} {
		if !cmd.Flags().Changed(flag) {
			t.Errorf("--%s from the file doesn't count as chosen: create would ask for it", flag)
		}
	}
	if o.Project != f.Path || len(o.Steps.Provision) != 1 {
		t.Errorf("options: %+v", o)
	}
}

// A project file says nothing about sharing, the tailnet or ports: the saved defaults for
// them don't apply, so a cloned repository's commands don't get them unasked.
func TestApplyProjectIgnoresWideningDefaults(t *testing.T) {
	tests := []struct {
		name  string
		args  []string
		file  string
		wants map[string]string
	}{
		{"nothing given", nil, "", map[string]string{"share": "none", "network": "ssh", "ports": "off"}},
		{"given wins", []string{"--share", "gh", "--network", "tailnet", "--ports", "auto"}, "",
			map[string]string{"share": "gh", "network": "tailnet", "ports": "auto"}},
		{"--egress open drops the file's hosts", []string{"--egress", "open"}, "egress = \"guarded\"\nallow = [\"example.com\"]\n",
			map[string]string{"egress": "open", "allow": ""}},
		{"guarded keeps them", nil, "egress = \"guarded\"\nallow = [\"example.com\"]\n",
			map[string]string{"egress": "guarded", "allow": "example.com"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, err := project.Parse(tt.file, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			cmd := (&app{}).createCmd()
			if err := cmd.ParseFlags(tt.args); err != nil {
				t.Fatal(err)
			}
			if err := applyProject(cmd, f, &env.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			for flag, want := range tt.wants {
				if got := cmd.Flags().Lookup(flag).Value.String(); got != want {
					t.Errorf("--%s = %q, want %q", flag, got, want)
				}
			}
		})
	}
}
