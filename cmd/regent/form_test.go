package main

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/charmbracelet/huh"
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
		if err == nil {
			t.Fatal("runForm returned no error after its context ended")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("runForm still waiting for input after its context ended")
	}
}
