package env

import (
	"context"
	"testing"

	"github.com/frkcn/regent/internal/progress"
	"github.com/frkcn/regent/internal/store"
)

func TestProtectedRefusesWhatLosesTheHome(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	if _, err := Create(ctx, r.deps, opts("dev"), progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	if _, err := TakeSnapshot(ctx, r.deps, "dev", "one", progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	if err := SetProtected(ctx, "dev", true); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name string
		do   func() error
	}{
		{"rm", func() error { _, err := Remove(ctx, r.deps, "dev", false, progress.Nop{}); return err }},
		{"rm --keep-home", func() error { _, err := Remove(ctx, r.deps, "dev", true, progress.Nop{}); return err }},
		{"reset --wipe", func() error {
			_, err := Reset(ctx, r.deps, "dev", ResetOptions{Wipe: true}, progress.Nop{})
			return err
		}},
		{"snapshot restore", func() error {
			_, err := RestoreSnapshot(ctx, r.deps, "dev", "one", progress.Nop{})
			return err
		}},
	} {
		if err := tt.do(); KindOf(err) != Protected {
			t.Errorf("%s on a protected environment: err = %v, want Protected", tt.name, err)
		}
	}
	if _, ok := r.vm.Machines["regent-dev"]; !ok {
		t.Fatal("the machine was deleted")
	}
	if !r.vm.Volumes[HomeVolume("dev")] {
		t.Fatal("the home was deleted")
	}

	// A plain reset keeps the home, so protection allows it.
	if _, err := Reset(ctx, r.deps, "dev", ResetOptions{}, progress.Nop{}); err != nil {
		t.Fatalf("plain reset of a protected environment: %v", err)
	}
	rows, err := List(ctx, r.deps)
	if err != nil || len(rows) != 1 || !rows[0].Protected {
		t.Fatalf("ls doesn't show protection: %+v, %v", rows, err)
	}

	if err := SetProtected(ctx, "dev", false); err != nil {
		t.Fatal(err)
	}
	if _, err := Remove(ctx, r.deps, "dev", false, progress.Nop{}); err != nil {
		t.Fatalf("rm after unprotect: %v", err)
	}
}

func TestCreateProtected(t *testing.T) {
	r := newRig(t)
	o := opts("dev")
	o.Protected = true
	if _, err := Create(context.Background(), r.deps, o, progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	if e, err := store.Load("dev"); err != nil || !e.Protected {
		t.Fatalf("created unprotected: %+v, %v", e, err)
	}
}

func TestSetProtectedUnknown(t *testing.T) {
	newRig(t)
	if err := SetProtected(context.Background(), "nope", true); KindOf(err) != NotFound {
		t.Fatalf("err = %v, want NotFound", err)
	}
}
