package main

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// TestHelpUsesNetworkFlag keeps help text on --network ssh: --no-tailscale is only an
// alias kept for old scripts.
func TestHelpUsesNetworkFlag(t *testing.T) {
	a := &app{}
	for _, tt := range []struct {
		name string
		cmd  *cobra.Command
	}{
		{"doctor", a.doctorCmd()},
		{"trace", a.traceCmd()},
	} {
		for _, text := range []string{tt.cmd.Short, tt.cmd.Long, tt.cmd.Example} {
			if strings.Contains(text, "--no-tailscale") {
				t.Errorf("regent %s help mentions --no-tailscale, want --network ssh:\n%s", tt.name, text)
			}
		}
	}
}
