package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/frkcn/regent/internal/ui"
)

func TestEnsureWithoutTerminalSaysWhatToRun(t *testing.T) {
	// Tests have no terminal: ensure must not run anything and must name the commands.
	err := ensure(context.Background(), requirement{
		Name: "Thing", Why: "Linux environments need Thing", Have: func() bool { return false },
		Install: [][]string{{"brew", "install", "thing"}, {"thing", "start"}},
	})
	var p *ui.Problem
	if !errors.As(err, &p) {
		t.Fatalf("err = %v, want a Problem", err)
	}
	if !strings.Contains(p.Fix, "brew install thing") && !strings.Contains(p.Fix, "brew.sh") {
		t.Errorf("Fix = %q", p.Fix)
	}
	if err := ensure(context.Background(), requirement{Have: func() bool { return true }}); err != nil {
		t.Errorf("present requirement: %v", err)
	}
	err = ensure(context.Background(), requirement{Why: "needs Rex", Have: func() bool { return false }, Fix: "install Rex"})
	if !errors.As(err, &p) || p.Fix != "install Rex" {
		t.Errorf("not installable: %v", err)
	}
}
func TestEnsureYesInstallsWithoutAsking(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "installed")
	have := func() bool { _, err := os.Stat(marker); return err == nil }
	r := requirement{Name: "Thing", Why: "Linux environments need Thing", Have: have,
		Install: [][]string{{"touch", marker}}, SetupCmd: "regent setup --yes"}

	// Without a terminal and without --yes: nothing runs, and the fix names --yes.
	err := ensure(context.Background(), r)
	var p *ui.Problem
	if !errors.As(err, &p) || !strings.Contains(p.Fix, "regent setup --yes") || have() {
		t.Fatalf("without --yes: err = %v, installed = %v", err, have())
	}

	setupYes = true
	defer func() { setupYes = false }()
	if err := ensure(context.Background(), r); err != nil {
		t.Fatalf("with --yes: %v", err)
	}
	if !have() {
		t.Error("--yes didn't install it")
	}
}
