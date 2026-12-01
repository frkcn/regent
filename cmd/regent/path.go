package main

import (
	"os"
	"path/filepath"
	"strings"
)

// fillPath adds the usual places for tools and agents to PATH when they're missing, so
// regent finds container, op and the agents on this Mac even when it's started without
// your shell's PATH, as Rex actions start it.
func fillPath() {
	home, _ := os.UserHomeDir()
	extra := []string{
		"/opt/homebrew/bin", "/opt/homebrew/sbin", "/usr/local/bin",
		filepath.Join(home, ".local", "bin"),
		filepath.Join(home, ".opencode", "bin"),
		filepath.Join(home, ".antigravity", "antigravity", "bin"),
		filepath.Join(home, ".volta", "bin"),
		filepath.Join(home, ".bun", "bin"),
		filepath.Join(home, ".cargo", "bin"),
		filepath.Join(home, "Library", "pnpm"),
		filepath.Join(home, ".npm-global", "bin"),
	}
	os.Setenv("PATH", withDirs(os.Getenv("PATH"), extra, func(d string) bool {
		fi, err := os.Stat(d)
		return err == nil && fi.IsDir()
	}))
}

// withDirs appends the dirs that exist and aren't in path yet.
func withDirs(path string, dirs []string, exists func(string) bool) string {
	have := map[string]bool{}
	for _, d := range filepath.SplitList(path) {
		have[d] = true
	}
	parts := []string{}
	if path != "" {
		parts = append(parts, path)
	}
	for _, d := range dirs {
		if !have[d] && exists(d) {
			parts = append(parts, d)
			have[d] = true
		}
	}
	return strings.Join(parts, string(os.PathListSeparator))
}
