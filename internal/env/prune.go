package env

import (
	"context"
	"os"
	"regexp"
	"strings"

	"github.com/frkcn/regent/internal/store"
)

// ImageLister lists the images regent made in a backend.
type ImageLister interface {
	RegentImages(ctx context.Context) ([]string, error)
}

func normImage(ref string) string { return strings.TrimPrefix(ref, "docker.io/") }

// ImageInUse reports whether an environment other than except, or a snapshot, uses image.
func ImageInUse(image, except string) bool {
	image = normImage(image)
	envs, _ := store.List()
	for _, e := range envs {
		if e.Name != except && normImage(e.Image) == image {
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

// Pruned is what Prune deleted.
type Pruned struct {
	Images []string
	Failed map[string]error
}

// Prune deletes regent's images that no environment or snapshot uses, in every backend,
// and the image build contexts.
func Prune(ctx context.Context, d Deps) (*Pruned, error) {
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

// TartImage matches the names of images regent makes with tart (not machines).
var TartImage = regexp.MustCompile(`^regent-(linux|macos|xcode)-[0-9a-f]{12}$|^regent-snap-`)
