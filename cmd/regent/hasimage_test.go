package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestHasImageReadsTartsCache(t *testing.T) {
	home := t.TempDir()
	t.Setenv("TART_HOME", home)
	oci := filepath.Join(home, "cache", "OCIs", "ghcr.io", "cirruslabs")
	for _, p := range []string{"macos-xcode/latest", "macos-base/sha256:abc"} {
		if err := os.MkdirAll(filepath.Join(oci, p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	for ref, want := range map[string]bool{
		"ghcr.io/cirruslabs/macos-xcode:latest":    true,
		"ghcr.io/cirruslabs/macos-xcode":           true,
		"ghcr.io/cirruslabs/macos-xcode:27":        false,
		"ghcr.io/cirruslabs/macos-base@sha256:abc": true,
		"ghcr.io/cirruslabs/macos-other:latest":    false,
	} {
		if got := hasImage(ctx, ref); got != want {
			t.Errorf("hasImage(%q) = %v, want %v", ref, got, want)
		}
	}
}
