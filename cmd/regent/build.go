package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/frkcn/regent/internal/container"
	"github.com/frkcn/regent/internal/ui"
	"github.com/frkcn/regent/profiles"
)

// ensureImage builds the profile's image with the given add-ons unless it already exists,
// showing one progress line per stage and per add-on.
func ensureImage(ctx context.Context, p *ui.Progress, prof profiles.Profile, features []profiles.Feature, dns string) (string, error) {
	image, err := prof.Image(features)
	if err != nil {
		return "", err
	}
	if container.ImageExists(ctx, image) {
		p.Add("Image " + image).Cached()
		return image, nil
	}
	_, hash, _ := strings.Cut(image, ":")
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(cache, "regent", "build", prof.Name+"-"+hash)
	if err := os.RemoveAll(dir); err != nil {
		return "", err
	}
	if err := prof.Extract(dir, features); err != nil {
		return "", err
	}

	b := newBuildTracker(p, features)
	err = container.BuildStream(ctx, dir, image, dns, dir+".log", b.line)
	b.finish(err)
	if err != nil {
		return "", fmt.Errorf("%w\n%s", err, b.tail())
	}
	return image, nil
}

// buildTracker turns BuildKit's plain progress output into per-stage tasks.
type buildTracker struct {
	tasks   map[string]*ui.Task
	order   []string
	headers map[string]string   // step id -> header
	stepKey map[string]string   // step id -> task key
	active  map[string][]string // task key -> running step ids
	last    []string            // recent output lines, for errors
}

var (
	stepLine  = regexp.MustCompile(`^#(\d+) (.*)$`)
	timestamp = regexp.MustCompile(`^\d+\.\d+ `)
	featureRE = regexp.MustCompile(`/opt/regent/features/([a-z0-9-]+)\.sh`)
)

func newBuildTracker(p *ui.Progress, features []profiles.Feature) *buildTracker {
	b := &buildTracker{tasks: map[string]*ui.Task{}, headers: map[string]string{}, stepKey: map[string]string{}, active: map[string][]string{}}
	g := p.Group("Image", "Image built", true)
	add := func(key, label string) {
		b.tasks[key] = g.Add(label)
		b.order = append(b.order, key)
	}
	add("base", "Base image (Debian)")
	add("packages", "System packages")
	add("user", "User and sshd")
	add("rex", "Rex")
	add("mise", "mise")
	for _, f := range features {
		add("feature:"+f.ID, f.Name)
	}
	add("save", "Save image")
	return b
}

func classify(header string) string {
	switch {
	case strings.Contains(header, "RUN") && featureRE.MatchString(header):
		return "feature:" + featureRE.FindStringSubmatch(header)[1]
	case strings.Contains(header, "apt-get"):
		return "packages"
	case strings.Contains(header, "useradd"):
		return "user"
	case strings.Contains(header, "rex/install.sh"):
		return "rex"
	case strings.Contains(header, "mise.run"):
		return "mise"
	case strings.HasPrefix(header, "[resolver]"), strings.HasPrefix(header, "oci-layout"), strings.Contains(header, "load metadata"):
		return "base"
	case strings.HasPrefix(header, "exporting"):
		return "save"
	}
	return ""
}

func (b *buildTracker) line(s string) {
	b.last = append(b.last, s)
	if len(b.last) > 40 {
		b.last = b.last[len(b.last)-40:]
	}
	m := stepLine.FindStringSubmatch(s)
	if m == nil {
		return
	}
	id, rest := m[1], m[2]
	if _, seen := b.headers[id]; !seen {
		b.headers[id] = rest
		key := classify(rest)
		b.stepKey[id] = key
		if t := b.tasks[key]; t != nil {
			t.Start() // no-op for a stage that already finished
			b.active[key] = append(b.active[key], id)
		}
		return
	}
	if rest == b.headers[id] {
		return // BuildKit repeats a step's header when output interleaves
	}
	key := b.stepKey[id]
	t := b.tasks[key]
	if t == nil {
		return
	}
	switch {
	case strings.HasPrefix(rest, "DONE"):
		b.stepFinished(key, id, false)
	case rest == "CACHED":
		b.stepFinished(key, id, true)
	case strings.HasPrefix(rest, "ERROR"):
		t.Fail(strings.TrimSpace(strings.TrimPrefix(rest, "ERROR:")))
	default:
		t.Detail(timestamp.ReplaceAllString(rest, ""))
	}
}

func (b *buildTracker) stepFinished(key, id string, cached bool) {
	ids := b.active[key]
	for i, x := range ids {
		if x == id {
			ids = append(ids[:i], ids[i+1:]...)
			break
		}
	}
	b.active[key] = ids
	if len(ids) > 0 {
		return
	}
	if cached {
		b.tasks[key].Cached()
	} else {
		b.tasks[key].Done("")
	}
}

// finish settles tasks the build never reported on.
func (b *buildTracker) finish(err error) {
	for _, key := range b.order {
		t := b.tasks[key]
		if t.Running() {
			if err != nil {
				t.Fail("")
			} else {
				t.Done("")
			}
		}
	}
	if err == nil {
		for _, key := range b.order {
			if len(b.active[key]) == 0 && !b.seen(key) {
				b.tasks[key].Cached()
			}
		}
	}
}

func (b *buildTracker) seen(key string) bool {
	for _, k := range b.stepKey {
		if k == key {
			return true
		}
	}
	return false
}

func (b *buildTracker) tail() string {
	n := len(b.last)
	if n > 15 {
		n = 15
	}
	return strings.Join(b.last[len(b.last)-n:], "\n")
}
