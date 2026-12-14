package main

import (
	"context"
	"errors"
	"os"
	"strings"

	"github.com/charmbracelet/huh"

	"github.com/frkcn/regent/internal/ui"
)

// runForm shows f on stderr in regent's theme until it's answered or ctx ends. ctx ends
// when regent is stopped or its terminal closes (SIGTERM, SIGHUP; see main). Without it the
// form waits for keys that never come and regent stays behind with no terminal; and a form
// that ended for a signal must not count as answered, or create would save and act on
// whatever was on screen.
func runForm(ctx context.Context, f *huh.Form) error {
	err := f.WithOutput(os.Stderr).WithTheme(huhTheme()).RunWithContext(ctx)
	if ctx.Err() != nil {
		return &ui.Problem{What: "Cancelled"}
	}
	return err
}

func cancelled(err error) error {
	if errors.Is(err, huh.ErrUserAborted) {
		return &ui.Problem{What: "Cancelled"}
	}
	return err
}

func nonEmpty(s string) error {
	if strings.TrimSpace(s) == "" {
		return errors.New("required")
	}
	return nil
}
