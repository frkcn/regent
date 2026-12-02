package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSaveLoadAndBroken(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	if err := (&Env{Name: "dev", Backend: "container"}).Save(); err != nil {
		t.Fatal(err)
	}
	e, err := Load("dev")
	if err != nil {
		t.Fatal(err)
	}
	if e.Schema != Schema {
		t.Errorf("schema = %d, want %d", e.Schema, Schema)
	}
	left, _ := filepath.Glob(filepath.Join(Dir("dev"), ".env.json.*"))
	if len(left) > 0 {
		t.Errorf("temporary files left: %v", left)
	}
	if fi, _ := os.Stat(metaPath("dev")); fi.Mode().Perm() != 0o600 {
		t.Errorf("env.json mode = %v, want 0600", fi.Mode().Perm())
	}

	// A damaged record and one from a newer regent: List skips them, Broken names them.
	for name, body := range map[string]string{"bad": "{", "newer": `{"schema": 99, "name": "newer"}`} {
		os.MkdirAll(Dir(name), 0o700)
		os.WriteFile(metaPath(name), []byte(body), 0o600)
	}
	os.MkdirAll(Dir("egress"), 0o700) // regent's own folder: not a record
	envs, _ := List()
	if len(envs) != 1 || envs[0].Name != "dev" {
		t.Errorf("List = %v, want only dev", envs)
	}
	broken := Broken()
	if len(broken) != 2 {
		t.Fatalf("Broken = %v, want 2", broken)
	}
	all := broken[0].Error() + broken[1].Error()
	if !strings.Contains(all, "newer regent") {
		t.Errorf("Broken doesn't say a newer regent wrote one: %v", broken)
	}
}
