// Package profiles embeds the environment profiles (build contexts) shipped with regent.
package profiles

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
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

// Hash returns a short content hash of the profile's files, used as the image tag so a
// changed profile is rebuilt automatically.
func (p Profile) Hash() (string, error) {
	h := sha256.New()
	var paths []string
	err := fs.WalkDir(files, p.Name, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			paths = append(paths, path)
		}
		return err
	})
	if err != nil {
		return "", err
	}
	sort.Strings(paths)
	for _, path := range paths {
		b, err := files.ReadFile(path)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%s\x00%d\x00", path, len(b))
		h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil))[:12], nil
}

// Extract writes the profile's files to dir, which becomes the build context.
func (p Profile) Extract(dir string) error {
	return fs.WalkDir(files, p.Name, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(p.Name, path)
		dst := filepath.Join(dir, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		b, err := files.ReadFile(path)
		if err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if filepath.Ext(path) == ".sh" {
			mode = 0o755
		}
		return os.WriteFile(dst, b, mode)
	})
}
