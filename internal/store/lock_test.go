package store

import (
	"context"
	"testing"
	"time"
)

func TestLock(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	release, err := Lock(context.Background(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, err := Lock(ctx, "dev"); err == nil {
		t.Fatal("took a lock another holder has")
	}
	other, err := Lock(context.Background(), "web") // another environment isn't blocked
	if err != nil {
		t.Fatal(err)
	}
	other()
	release()
	again, err := Lock(context.Background(), "dev")
	if err != nil {
		t.Fatalf("after release: %v", err)
	}
	again()
	if err := Remove("dev"); err != nil { // rm leaves the lock file alone
		t.Fatal(err)
	}
}
