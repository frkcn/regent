package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
)

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"0.2.0", "0.1.0", true},
		{"0.1.0", "0.1.0", false},
		{"0.1.0", "0.2.0", false},
		{"0.10.0", "0.9.9", true},
		{"1.0.0", "0.99.0", true},
		{"0.2.0", "0.2.0-rc.1", true},
		{"0.2.0-rc.1", "0.2.0", false},
		{"v0.2.0", "0.1.0", true},
		{"", "0.1.0", false},
		{"0.2.0", "dev", false},
		{"garbage", "0.1.0", false},
	} {
		if got := newer(c.a, c.b); got != c.want {
			t.Errorf("newer(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

func TestInternalCommands(t *testing.T) {
	root := &cobra.Command{Use: "regent"}
	ls := &cobra.Command{Use: "ls", Run: func(*cobra.Command, []string) {}}
	ls.Flags().Bool("json", false, "")
	serve := &cobra.Command{Use: "serve", Run: func(*cobra.Command, []string) {}}
	proxy := &cobra.Command{Use: "ssh-proxy", Hidden: true, Run: func(*cobra.Command, []string) {}}
	root.AddCommand(ls, serve, proxy)
	if internalCommand(ls) {
		t.Error("ls counted as internal")
	}
	_ = ls.Flags().Set("json", "true")
	if !internalCommand(ls) {
		t.Error("ls --json should not get a notice")
	}
	if !internalCommand(serve) || !internalCommand(proxy) {
		t.Error("services and the ssh proxy should not check for updates")
	}
}

// A first run (no state yet) records the version without syncing anything.
func TestAfterUpgradeFirstRun(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	old := version
	version = "0.3.0"
	defer func() { version = old }()
	afterUpgrade(&cobra.Command{Use: "ls"})
	b, err := os.ReadFile(filepath.Join(dir, "state", "regent", "version"))
	if err != nil || string(b) != "0.3.0\n" {
		t.Fatalf("version stamp = %q, %v", b, err)
	}
}
