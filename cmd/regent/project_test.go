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
