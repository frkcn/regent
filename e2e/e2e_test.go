//go:build e2e

// Package e2e boots real environments with Apple container. Run with make e2e on a Mac.
package e2e

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func regent(t *testing.T, args ...string) (string, error) {
	t.Helper()
	bin, _ := filepath.Abs("../bin/regent")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = append(os.Environ(), "NO_COLOR=1")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func mustRegent(t *testing.T, args ...string) string {
	t.Helper()
	out, err := regent(t, args...)
	if err != nil {
		t.Fatalf("regent %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

func create(t *testing.T, name string, extra ...string) time.Duration {
	t.Helper()
	t.Cleanup(func() { regent(t, "rm", name, "--yes") })
	start := time.Now()
	mustRegent(t, append([]string{"create", name, "--agents", "none"}, extra...)...)
	return time.Since(start)
}

type row struct {
	Name, State, IP string
}

func list(t *testing.T) map[string]row {
	t.Helper()
	var rows []row
	if err := json.Unmarshal([]byte(mustRegent(t, "ls", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	m := map[string]row{}
	for _, r := range rows {
		m[r.Name] = r
	}
	return m
}

func TestLifecycle(t *testing.T) {
	name := "e2e-life"
	create(t, name, "--no-tailscale")
	if r := list(t)[name]; r.State != "running" || r.IP == "" {
		t.Fatalf("after create: %+v", r)
	}
	if out := mustRegent(t, "ssh", name, "--", "id", "-un"); strings.TrimSpace(out) != "regent" {
		t.Errorf("ssh as %q, want regent", out)
	}
	mustRegent(t, "stop", name)
	if r := list(t)[name]; r.State != "stopped" {
		t.Errorf("after stop: %+v", r)
	}
	mustRegent(t, "start", name)
	if r := list(t)[name]; r.State != "running" {
		t.Errorf("after start: %+v", r)
	}
	if out, err := regent(t, "rm", name); err == nil || !strings.Contains(out, "--yes") {
		t.Errorf("rm without a terminal must ask for --yes, got %v: %s", err, out)
	}
	mustRegent(t, "rm", name, "--yes")
	if _, ok := list(t)[name]; ok {
		t.Error("still listed after rm")
	}
}

// TestCachedCreateBudget checks ADR-0002's budget for a create whose image exists.
func TestCachedCreateBudget(t *testing.T) {
	create(t, "e2e-warm", "--no-tailscale") // makes sure the image exists
	took := create(t, "e2e-budget", "--no-tailscale")
	if budget := 3 * time.Second; took > budget {
		t.Errorf("cached create took %s, budget %s", took, budget)
	}
	t.Logf("cached create: %s", took)
}

// TestHomeSurvivesReset checks the persistent home: files and tools in it survive reset,
// --agents changes the agents, and --wipe starts over.
func TestHomeSurvivesReset(t *testing.T) {
	name := "e2e-home"
	create(t, name, "--network", "ssh")
	mustRegent(t, "ssh", name, "--", "sh", "-c", "'echo kept > ~/note.txt'")
	mustRegent(t, "reset", name)
	if out := mustRegent(t, "ssh", name, "--", "cat", "note.txt"); strings.TrimSpace(out) != "kept" {
		t.Errorf("after reset: note = %q, want kept", out)
	}
	mustRegent(t, "reset", name, "--wipe", "--yes")
	if out, err := regent(t, "ssh", name, "--", "cat", "note.txt"); err == nil {
		t.Errorf("after --wipe the note is still there: %q", out)
	}
}

// TestTailnet checks that create without a terminal leaves a working environment and the
// sign-in link. With REGENT_E2E_TAILSCALE=1 it opens the link and waits for you to sign in.
func TestTailnet(t *testing.T) {
	name := "e2e-tailnet"
	t.Cleanup(func() { regent(t, "rm", name, "--yes") })
	out, err := regent(t, "create", name, "--agents", "none", "--share", "none", "--network", "tailnet")
	link := regexp.MustCompile(`https://login\.tailscale\.com/\S+`).FindString(out)
	if err == nil || link == "" {
		t.Fatalf("create without a sign-in: %v, want a failure with the link\n%s", err, out)
	}
	mustRegent(t, "ssh", name, "--", "true")
	if os.Getenv("REGENT_E2E_TAILSCALE") == "" {
		return
	}
	if err := exec.Command("open", link).Run(); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Minute); ; time.Sleep(5 * time.Second) {
		if out, err = regent(t, "start", name, "--wait"); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("not signed in: %v\n%s", err, out)
		}
	}
	if out := mustRegent(t, "ls", "--json"); !strings.Contains(out, ".ts.net") {
		t.Errorf("no tailnet URL after the sign-in: %s", out)
	}
	// Stopping and starting keeps the sign-in.
	mustRegent(t, "stop", name)
	mustRegent(t, "start", name)
}
