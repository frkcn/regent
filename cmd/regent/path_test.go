package main

import (
	"strings"
	"testing"
)

func TestWithDirsAppendsOnlyMissingExistingDirs(t *testing.T) {
	exists := func(d string) bool { return d != "/nope" }
	got := withDirs("/usr/bin:/opt/homebrew/bin", []string{"/opt/homebrew/bin", "/nope", "/x/.local/bin"}, exists)
	if want := "/usr/bin:/opt/homebrew/bin:/x/.local/bin"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := withDirs("", []string{"/a"}, exists); got != "/a" {
		t.Errorf("empty PATH: %q", got)
	}
}

func TestStablePath(t *testing.T) {
	const opt = "/opt/homebrew/opt/regent/bin/regent"
	tests := []struct {
		name, in, want string
		optExists      bool
	}{
		{"homebrew", "/opt/homebrew/Cellar/regent/0.1.0/bin/regent", opt, true},
		{"homebrew without opt link", "/opt/homebrew/Cellar/regent/0.1.0/bin/regent", "/opt/homebrew/Cellar/regent/0.1.0/bin/regent", false},
		{"intel prefix", "/usr/local/Cellar/regent/0.2.0/bin/regent", "/usr/local/opt/regent/bin/regent", true},
		{"source build", "/Users/me/src/regent/bin/regent", "/Users/me/src/regent/bin/regent", true},
		{"go install", "/Users/me/go/bin/regent", "/Users/me/go/bin/regent", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := stablePath(tt.in, func(p string) bool {
				return tt.optExists && strings.HasSuffix(p, "/opt/regent/bin/regent")
			})
			if got != tt.want {
				t.Errorf("stablePath(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}
