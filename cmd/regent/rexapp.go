package main

import (
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/frkcn/regent/internal/env"
	"github.com/frkcn/regent/internal/store"
	"github.com/frkcn/regent/internal/ui"
)

// Rex.app has no way for another program to add or remove a saved host, so regent puts
// the address on the clipboard and says where to paste it; after rm it says what to
// remove. "regent config set rex-app off" stops the clipboard copy.

func (a *app) rexClipboard() bool {
	if !interactive() || a.quiet {
		return false
	}
	cfg, err := store.LoadConfig()
	return err == nil && cfg.Rex.AppHosts != "off"
}

// rexAppAdd copies the environment's address for Rex.app's Add Remote Host, and
// reports whether it did.
func (a *app) rexAppAdd(r *env.Result) bool {
	if r == nil || !a.rexClipboard() {
		return false
	}
	addr, _ := rexAddress(r)
	if copyToClipboard(addr) != nil {
		return false
	}
	t := ui.Stderr
	fmt.Fprintf(os.Stderr, "\n%s Copied %s: in Rex.app choose Add Remote Host… and paste it (⌘V)\n",
		t.Paint(ui.Accent, t.G(ui.GArrow)), t.Bold(addr))
	return true
}

// status reports regent's state to Rex (OSC 7501), which shows it in its activity
// list, on the tab and as an in-app notification: state is working, done or error.
// Only in a Rex terminal; elsewhere it does nothing.
func status(state, msg string) {
	if !interactive() || os.Getenv("TERM_PROGRAM") != "rex" {
		return
	}
	fmt.Fprint(os.Stderr, statusSeq(state, msg))
}

func statusSeq(state, msg string) string {
	return "\x1b]7501;state=" + state + ":app=regent:msg=" + base64.StdEncoding.EncodeToString([]byte(msg)) + "\x07"
}

// rexAppRemoved tells the user which host to remove from Rex.app.
func (a *app) rexAppRemoved(e *store.Env) {
	addr := "ssh://" + e.ContainerName()
	if e.TailnetURL != "" {
		addr = e.TailnetURL
	}
	ui.Callout(ui.Info, "If you added "+addr+" in Rex.app, remove it there: Remove Host…", "")
}

func copyToClipboard(s string) error {
	cmd := exec.Command("pbcopy")
	cmd.Stdin = strings.NewReader(s)
	return cmd.Run()
}
