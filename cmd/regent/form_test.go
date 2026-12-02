package main

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/charmbracelet/huh"

	"github.com/frkcn/regent/internal/ui"
)

// A form must give up when its context ends (the terminal closed), not wait for input.
func TestRunFormStopsWhenContextEnds(t *testing.T) {
	r, w := io.Pipe()
	defer w.Close()
	f := huh.NewForm(huh.NewGroup(huh.NewInput().Title("Name"))).WithInput(r)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- runForm(ctx, f) }()
	time.Sleep(100 * time.Millisecond)
	cancel()

	select {
	case err := <-done:
		// Cancelled, never the answers on screen: a killed create must not save them.
		if p, ok := err.(*ui.Problem); !ok || p.What != "Cancelled" {
			t.Fatalf("runForm after its context ended: %v, want Cancelled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("runForm still waiting for input after its context ended")
	}
}
