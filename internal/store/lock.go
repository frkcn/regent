package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Lock takes the exclusive lock on environment name, waiting while another regent holds
// it (until ctx ends), and returns its release. Create, reset, start, stop, rm and
// snapshots hold it, so two of them never interleave on one environment: an ssh session
// waking a machine that a snapshot has stopped, or rm racing reset.
//
// The lock files live in _locks, which rm never deletes: a lock on a file inside the
// environment's own folder would stop working once rm removed it. A lock is held by one
// open file, so a process must not take the same one twice.
func Lock(ctx context.Context, name string) (release func(), err error) {
	dir := filepath.Join(StateRoot(), "_locks")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, name+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() {
				_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
				f.Close()
			}, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			f.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, fmt.Errorf("another regent is working on %s: %w", name, ctx.Err())
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// LockImage takes the lock on image (a build, or a create between finding an image and
// saving the environment that uses it), so rm and prune don't delete it meanwhile and two
// builds of it don't clobber each other.
func LockImage(ctx context.Context, image string) (func(), error) {
	return Lock(ctx, imageLockName(image))
}

// TryLockImage takes image's lock only if nobody holds it.
func TryLockImage(image string) (release func(), ok bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	release, err := Lock(ctx, imageLockName(image))
	return release, err == nil
}

func imageLockName(image string) string {
	return "_image_" + strings.NewReplacer("/", "_", ":", "_").Replace(strings.TrimPrefix(image, "docker.io/"))
}
