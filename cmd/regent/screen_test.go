package main

import (
	"testing"

	"github.com/frkcn/regent/internal/ui"
)

// Screen Relay's run prints the pid on stdout and a block of details on stderr. Scripts
// get the pid alone; a terminal gets one line.
func TestScreenRunResult(t *testing.T) {
	details := "Started chromium\nPID             421\nDisplay         :1\nLogs            /home/regent/.local/state/screen-relay/default/apps.log\n\n  Read app output:\n    screen-relay logs apps\n"
	tests := []struct {
		name    string
		tty     bool
		details string
		args    []string
		want    string
	}{
		{"script", false, details, []string{"--", "chromium", "https://example.com"}, "421\n"},
		{"terminal", true, details, []string{"--", "chromium", "https://example.com"},
			"ok Started chromium on web (pid 421) · output: regent screen web logs apps\n"},
		{"terminal, details changed", true, "", []string{"--restart", "--", "/usr/bin/xterm", "-e", "top"},
			"ok Started xterm on web (pid 421) · output: regent screen web logs apps\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := screenRunResult(ui.Theme{ASCII: true, TTY: tt.tty}, "web", "421\n", tt.details, tt.args)
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}
