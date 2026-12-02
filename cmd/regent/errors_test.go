package main

import (
	"strings"
	"testing"

	"github.com/frkcn/regent/internal/env"
	"github.com/frkcn/regent/internal/store"
	"github.com/frkcn/regent/internal/ui"
)

// A machine gone after a reset that failed half way: the kept home is all there is, so
// the fix must be a reset, never rm (which deletes the home).
func TestGoneAdvice(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	for _, e := range []*store.Env{
		{Name: "dev", Backend: "container", HomeVolume: "regent-dev-home"},
		{Name: "mac", Backend: "tart"},
	} {
		if err := e.Save(); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]string{"dev": "regent reset dev", "mac": "regent reset mac --wipe"} {
		p, ok := explain(&env.Error{Op: "start", Env: name, Kind: env.Gone}).(*ui.Problem)
		if !ok {
			t.Fatalf("%s: not a Problem", name)
		}
		if !strings.HasPrefix(p.Fix, want) {
			t.Errorf("%s: fix = %q, want it to start with %q", name, p.Fix, want)
		}
		if name == "dev" && strings.Contains(p.Fix, "rm") {
			t.Errorf("dev: fix suggests rm, which deletes the kept home: %q", p.Fix)
		}
	}
}
