package main

import (
	"context"
	"errors"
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
