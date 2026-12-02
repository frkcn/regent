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

// selfPath is this regent's path as other programs should run it later (ssh's
// ProxyCommand, the launchd agents, Rex's actions): the real file, except that Homebrew's
// versioned Cellar path becomes its opt link, which brew upgrade keeps pointing at the
// current version (the Cellar folder of the old one is deleted).
func selfPath() (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	if p, err := filepath.EvalSymlinks(self); err == nil {
		self = p
	}
	return stablePath(self, func(p string) bool { _, err := os.Stat(p); return err == nil }), nil
}

// stablePath maps PREFIX/Cellar/regent/VERSION/bin/regent to PREFIX/opt/regent/bin/regent
// when that exists, and returns any other path as it is.
func stablePath(p string, exists func(string) bool) string {
	const cellar = "/Cellar/regent/"
	i := strings.Index(p, cellar)
	if i < 0 {
		return p
	}
	rest := p[i+len(cellar):] // VERSION/bin/regent
	j := strings.Index(rest, "/")
	if j < 0 {
		return p
	}
	if opt := p[:i] + "/opt/regent/" + rest[j+1:]; exists(opt) {
		return opt
	}
	return p
}
