package main

import "testing"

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
