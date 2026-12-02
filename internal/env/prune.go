package env

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/frkcn/regent/internal/store"
)

// ImageLister lists the images regent made in a backend.
type ImageLister interface {
	RegentImages(ctx context.Context) ([]string, error)
}

func normImage(ref string) string { return strings.TrimPrefix(ref, "docker.io/") }

// ImageInUse reports whether an environment other than except, or a snapshot, uses image.
// An environment's own machine counts too: a stopped tart machine is listed alongside the
// images, and a name like regent-snap-ios (environment snap-ios) looks like a snapshot's.
//
// When a record can't be read (damaged, or from a newer regent), every image counts as in
// use: that record might name it.
func ImageInUse(image, except string) bool {
	image = normImage(image)
	if Unreadable() != nil {
		return true
	}
	envs, _ := store.List()
	for _, e := range envs {
		if e.Name != except && (normImage(e.Image) == image || e.ContainerName() == image) {
			return true
		}
	}
	snaps, _ := Snapshots("")
	for _, s := range snaps {
		if normImage(s.Image) == image {
			return true
		}
	}
	return false
}

// Unreadable is an error naming the environment and snapshot records regent can't read,
// or nil.
func Unreadable() error {
	errs := store.Broken()
	_, broken, err := snapshots("")
	if err != nil {
		errs = append(errs, err)
	}
	return errors.Join(append(errs, broken...)...)
}

// Pruned is what Prune deleted.
type Pruned struct {
	Images []string
	Failed map[string]error
}

// Prune deletes regent's images that no environment or snapshot uses, in every backend,
// and the image build contexts.
func Prune(ctx context.Context, d Deps) (*Pruned, error) {
	if err := Unreadable(); err != nil {
		return nil, fmt.Errorf("some records can't be read, so their images might still be in use: %w", err)
	}
	out := &Pruned{Failed: map[string]error{}}
	for _, b := range []string{"container", "tart"} {
		vm := d.backend(b)
		lister, ok := vm.(ImageLister)
		sn, ok2 := vm.(Snapshotter)
		if vm == nil || !ok || !ok2 || !vm.Ready(ctx) {
			continue
		}
		images, err := lister.RegentImages(ctx)
		if err != nil {
			out.Failed[b] = err
			continue
		}
		for _, img := range images {
			if ImageInUse(img, "") {
				continue
			}
			if err := sn.DeleteImage(ctx, img); err != nil {
				out.Failed[img] = err
			} else {
				out.Images = append(out.Images, img)
			}
		}
	}
	if d.CacheDir != "" {
		entries, _ := os.ReadDir(d.CacheDir)
		for _, e := range entries {
			_ = os.RemoveAll(d.CacheDir + "/" + e.Name())
		}
	}
	return out, nil
}
