package main

import (
	"strings"
	"testing"

	"github.com/frkcn/regent/internal/ui"
)

func TestRmNoticeSaysSharedLoginsStay(t *testing.T) {
	th := ui.Theme{ASCII: true}
	got := rmNotice(th, "dev", []string{"Claude Code", "GitHub CLI login", "git identity"})
	for _, want := range []string{
		"This deletes dev",
		"logins kept only in its home are lost",
		"Kept on this Mac for your other environments: Claude Code, GitHub CLI login, git identity.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if got := rmNotice(th, "dev", nil); strings.Contains(got, "Kept on this Mac") || !strings.Contains(got, "agent logins and history in it are lost") {
		t.Errorf("without shared items:\n%s", got)
	}
}
