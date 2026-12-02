// Package rexhost registers environments with the Rex on this Mac: hosts and sessions.
package rexhost

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/frkcn/regent/internal/run"
	"github.com/frkcn/regent/internal/store"
)

// Integration lists environments in Rex: a host for each (tailnet first, then ssh) with a
// session named after it.
type Integration struct{ CLI }

func (Integration) Noun() string { return "Rex host" }

// Add implements env.Integration.
func (r Integration) Add(ctx context.Context, e *store.Env, endpoints []string) error {
	if err := r.AddHost(ctx, e.Name, endpoints...); err != nil {
		return err
	}
	_, err := r.EnsureSession(ctx, e.Name, e.Name)
	return err
}

// Remove implements env.Integration.
func (r Integration) Remove(ctx context.Context, name string) error { return r.RemoveHost(ctx, name) }

// CLI talks to Rex through its command-line tool.
type CLI struct {
	R run.Runner
}

// AddHost registers (or replaces) a host with endpoints tried in order.
func (c CLI) AddHost(ctx context.Context, label string, endpoints ...string) error {
	_ = c.RemoveHost(ctx, label)
	_, err := c.R.Output(ctx, run.Command("rex", append([]string{"hosts", "add", label}, endpoints...)...))
	return err
}

// RemoveHost removes a host; a missing host is not an error.
func (c CLI) RemoveHost(ctx context.Context, label string) error {
	_, _ = c.R.Output(ctx, run.Command("rex", "hosts", "remove", label))
	return nil
}

// EnsureSession returns the ID of the session named label on host, creating it if needed.
func (c CLI) EnsureSession(ctx context.Context, host, label string) (string, error) {
	if out, err := c.R.Output(ctx, run.Command("rex", "-S", host, "session", "ls", "--json")); err == nil {
		var ls struct {
			Sessions []struct {
				ID    string `json:"session_id"`
				Label string `json:"label"`
			} `json:"sessions"`
		}
		if json.Unmarshal([]byte(out), &ls) == nil {
			for _, s := range ls.Sessions {
				if s.Label == label {
					return s.ID, nil
				}
			}
		}
	}
	out, err := c.R.Output(ctx, run.Command("rex", "-S", host, "new", label, "--json"))
	if err != nil {
		return "", err
	}
	var created struct {
		ID string `json:"session_id"`
	}
	if err := json.Unmarshal([]byte(out), &created); err != nil {
		return "", fmt.Errorf("parse rex new: %w", err)
	}
	return created.ID, nil
}
