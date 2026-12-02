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

func TestImageLock(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	release, err := LockImage(context.Background(), "regent/linux:0123456789ab")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := TryLockImage("docker.io/regent/linux:0123456789ab"); ok {
		t.Error("TryLockImage took a held lock (same image, docker.io/ form)")
	}
	release()
	r2, ok := TryLockImage("regent/linux:0123456789ab")
	if !ok {
		t.Fatal("TryLockImage failed on a free lock")
	}
	r2()
}
