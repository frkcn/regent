package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/frkcn/regent/internal/env"
	"github.com/frkcn/regent/internal/store"
	"github.com/frkcn/regent/internal/ui"
)

// Rex.app has no way for another program to add or remove a saved host, so regent does
// the next best thing: put the address on the clipboard and open the app's own Add
// Remote Host (or Remove Host) for the person to confirm.

func (a *app) rexAppEnabled() bool {
	if !interactive() || a.quiet {
		return false
	}
	cfg, err := store.LoadConfig()
	return err == nil && cfg.Rex.AppHosts != "off"
}

// rexAppClient finds the Rex app connected to this Mac's server.
func rexAppClient(ctx context.Context) string {
	out, err := exec.CommandContext(ctx, "rex", "client", "ls", "--json").Output()
	if err != nil {
		return ""
	}
	var ls struct {
		Clients []struct {
			ID   string `json:"client_id"`
			Info struct {
				Kind     string `json:"kind"`
				Platform string `json:"platform"`
			} `json:"info"`
		} `json:"clients"`
	}
	if json.Unmarshal(out, &ls) != nil {
		return ""
	}
	for _, c := range ls.Clients {
		if c.Info.Kind == "app" && c.Info.Platform == "macos" {
			return c.ID
		}
	}
	return ""
}

func rexAppDo(ctx context.Context, client, action string) error {
	out, err := exec.CommandContext(ctx, "rex", "-C", client, "do", action).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s", strings.TrimSpace(string(out)))
	}
	return nil
}

// rexAppAdd opens Add Remote Host in Rex.app with the environment's address on the clipboard.
func (a *app) rexAppAdd(ctx context.Context, r *env.Result) {
	if r == nil || !a.rexAppEnabled() {
		return
	}
	client := rexAppClient(ctx)
	if client == "" {
		return
	}
	addr, _ := rexAddress(r)
	if err := copyToClipboard(addr); err != nil {
		return
	}
	if err := rexAppDo(ctx, client, "client.host.add"); err != nil {
		a.rexAppHint(err)
		return
	}
	fmt.Fprintf(os.Stderr, "\n%s Rex.app: paste %s (⌘V) in Add Remote Host, then confirm %s\n",
		ui.Stderr.Paint(ui.Accent, ui.Stderr.G(ui.GArrow)), ui.Stderr.Bold(addr), ui.Stderr.Dim("(turn off: regent config set rex-app off)"))
}

// rexAppRemove opens Remove Host in Rex.app so the environment's host can be removed there.
func (a *app) rexAppRemove(ctx context.Context, e *store.Env) {
	if !a.rexAppEnabled() {
		return
	}
	client := rexAppClient(ctx)
	if client == "" {
		return
	}
	addr := "ssh://" + e.ContainerName()
	if e.TailnetURL != "" {
		addr = e.TailnetURL
	}
	if err := rexAppDo(ctx, client, "client.host.remove"); err != nil {
		a.rexAppHint(err)
		return
	}
	fmt.Fprintf(os.Stderr, "%s Rex.app: if you added %s, choose it in Remove Host\n", ui.Stderr.Paint(ui.Accent, ui.Stderr.G(ui.GArrow)), ui.Stderr.Bold(addr))
}

func (a *app) rexAppHint(err error) {
	if strings.Contains(err.Error(), "Remote Control") {
		ui.Callout(ui.Info, "Turn on Remote Control in Rex.app (Settings > General) so regent can open Add Remote Host for you.", "or: regent config set rex-app off")
	}
}

func copyToClipboard(s string) error {
	cmd := exec.Command("pbcopy")
	cmd.Stdin = strings.NewReader(s)
	return cmd.Run()
}
