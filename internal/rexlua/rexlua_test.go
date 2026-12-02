package rexlua

import (
	"os"
	"strings"
	"testing"
)

// Rex's create asks whether to remember the answers; like the CLI, it starts on "No, just
// this once", so confirming through the questions doesn't change every later create.
func TestRememberPickStartsOnNo(t *testing.T) {
	s := script
	at := strings.Index(s, "Remember these as your defaults?")
	if at < 0 {
		t.Fatal("no remember question in regent.lua")
	}
	pick := s[at:]
	pick = pick[:strings.Index(pick, "} })")]
	no, yes := strings.Index(pick, `id = "no"`), strings.Index(pick, `id = "yes"`)
	if no < 0 || yes < 0 || no > yes {
		t.Errorf("the remember pick doesn't start on no:\n%s", pick)
	}
}

func TestInstallAndRemoveKeepTheUsersConfig(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := os.MkdirAll(Dir(), 0o755); err != nil {
		t.Fatal(err)
	}
	mine := "-- my config\nrex.bind(\"cmd+k\", \"pane.zoom\")\n"
	if err := os.WriteFile(InitPath(), []byte(mine), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteScript("/opt/bin/regent"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ { // twice: the line is added once
		if err := AddLine(); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := os.ReadFile(InitPath())
	if !strings.HasPrefix(string(b), mine) || strings.Count(string(b), "dofile(") != 1 || !Installed() {
		t.Errorf("init.lua after install:\n%s", b)
	}
	s, _ := os.ReadFile(ScriptPath())
	if !strings.Contains(string(s), `local REGENT = "/opt/bin/regent"`) || strings.Contains(string(s), "{{REGENT}}") {
		t.Errorf("script not filled in")
	}
	if err := Remove(); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(InitPath())
	if string(b) != mine || Installed() {
		t.Errorf("init.lua after uninstall:\n%q", b)
	}
	if _, err := os.Stat(ScriptPath()); !os.IsNotExist(err) {
		t.Error("script left behind")
	}
}
