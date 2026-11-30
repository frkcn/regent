// Package profiles embeds the environment profiles (build contexts) shipped with regent,
// and the optional add-ons (agents) that can be layered onto them.
package profiles

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

//go:embed linux
var files embed.FS

// Profile is a named build context for one backend.
type Profile struct {
	Name    string
	Backend string // "container" (Apple container) or "tart"
}

var known = map[string]Profile{
	"linux": {Name: "linux", Backend: "container"},
}

// Get returns the profile with the given name.
func Get(name string) (Profile, error) {
	p, ok := known[name]
	if !ok {
		return Profile{}, fmt.Errorf("unknown profile %q (available: linux)", name)
	}
	return p, nil
}

const featureMarker = "# @regent-features"

// baseFiles are the profile's files other than add-on scripts, sorted.
func (p Profile) baseFiles() ([]string, error) {
	var paths []string
	err := fs.WalkDir(files, p.Name, func(fp string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == "features" {
			return fs.SkipDir
		}
		if !d.IsDir() {
			paths = append(paths, fp)
		}
		return nil
	})
	sort.Strings(paths)
	return paths, err
}

func featurePath(p Profile, id string) string { return path.Join(p.Name, "features", id+".sh") }

// Image returns the image reference for the profile with the given add-ons (already
// resolved, see Resolve). The tag is a hash of every file that goes into the image, so a
// changed profile or add-on set gets its own image and identical ones are reused.
func (p Profile) Image(features []Feature) (string, error) {
	base, err := p.baseFiles()
	if err != nil {
		return "", err
	}
	all := base
	for _, f := range features {
		all = append(all, featurePath(p, f.ID))
	}
	h := sha256.New()
	for _, fp := range all {
		b, err := files.ReadFile(fp)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%s\x00%d\x00", fp, len(b))
		h.Write(b)
	}
	return fmt.Sprintf("regent/%s:%s", p.Name, hex.EncodeToString(h.Sum(nil))[:12]), nil
}

// Extract writes a build context for the profile with the given add-ons to dir: the base
// files, the add-on scripts, and a Containerfile with one layer per add-on.
func (p Profile) Extract(dir string, features []Feature) error {
	base, err := p.baseFiles()
	if err != nil {
		return err
	}
	write := func(fp string) error {
		b, err := files.ReadFile(fp)
		if err != nil {
			return err
		}
		rel := strings.TrimPrefix(fp, p.Name+"/")
		dst := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if strings.HasSuffix(fp, ".sh") {
			mode = 0o755
		}
		if rel == "Containerfile" {
			b = []byte(withFeatures(string(b), features))
		}
		return os.WriteFile(dst, b, mode)
	}
	for _, fp := range base {
		if err := write(fp); err != nil {
			return err
		}
	}
	for _, f := range features {
		if err := write(featurePath(p, f.ID)); err != nil {
			return err
		}
	}
	return nil
}

func withFeatures(containerfile string, features []Feature) string {
	var b strings.Builder
	for _, f := range features {
		fmt.Fprintf(&b, "\n# add-on: %s\nCOPY features/%s.sh /opt/regent/features/%s.sh\nUSER regent\nRUN bash -l /opt/regent/features/%s.sh\nUSER root\n", f.Name, f.ID, f.ID, f.ID)
	}
	return strings.Replace(containerfile, featureMarker, featureMarker+"\n"+b.String(), 1)
}
