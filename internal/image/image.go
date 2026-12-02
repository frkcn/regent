// Package image turns a profile and its add-ons into a machine image, reporting each
// build stage as a progress step.
package image

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/frkcn/regent/internal/progress"
	"github.com/frkcn/regent/internal/vm"
	"github.com/frkcn/regent/profiles"
)

// Name is the image for the profile with the given add-ons. With refresh set, it's a new
// name for that setup, built without the build cache, so packages and agents come fresh
// (regent reset --refresh): regent/linux:HASH-rYYYYMMDDHHMM, regent-macos-HASH-rYYYYMMDDHHMM.
func Name(prof profiles.Profile, features []profiles.Feature, refresh time.Time) (string, error) {
	image, err := prof.Image(features)
	if err != nil || refresh.IsZero() {
		return image, err
	}
	return image + "-r" + refresh.UTC().Format("200601021504"), nil
}

// Ensure returns image (from Name), building it if it doesn't exist. Build contexts and
// logs go under cacheDir.
func Ensure(ctx context.Context, b vm.Backend, rep progress.Reporter, prof profiles.Profile, features []profiles.Feature, image, dns, cacheDir string) (string, error) {
	if b.ImageExists(ctx, image) {
		rep.Step("Image " + image).Cached()
		return image, nil
	}
	plain, err := prof.Image(features)
	if err != nil {
		return "", err
	}
	// The build context is named for what's after the profile: HASH, or HASH-rDATE.
	hash := strings.TrimPrefix(image, strings.TrimSuffix(plain, plain[len(plain)-12:]))
	dir := filepath.Join(cacheDir, prof.Name+"-"+hash)
	if err := os.RemoveAll(dir); err != nil {
		return "", err
	}
	if err := prof.Extract(dir, features); err != nil {
		return "", err
	}
	// Said up front: the build takes minutes and a first create would otherwise look stuck.
	if image == plain {
		rep.Logf("Building the image for this setup: a few minutes, once. Later creates like this one take seconds.")
	} else {
		rep.Logf("Building a fresh image without the cache: a few minutes.")
	}
	logf, err := os.Create(dir + ".log")
	if err != nil {
		return "", err
	}
	defer logf.Close()

	var t interface {
		Line(string)
		Finish(error)
		Tail() string
	}
	if prof.Backend == "tart" {
		t = NewTartTracker(rep, features)
	} else {
		t = NewTracker(rep, features)
	}
	err = b.Build(ctx, vm.BuildSpec{Dir: dir, Tag: image, DNS: dns, From: prof.Base, NoCache: image != plain}, func(line string) {
		fmt.Fprintln(logf, line)
		t.Line(line)
	})
	t.Finish(err)
	if err != nil {
		return "", fmt.Errorf("image build failed: %w\n%s\nfull log: %s", err, t.Tail(), dir+".log")
	}
	return image, nil
}

// Tracker turns BuildKit's plain progress output into per-stage tasks.
type Tracker struct {
	tasks   map[string]progress.Step
	order   []string
	headers map[string]string   // step id -> header
	stepKey map[string]string   // step id -> task key
	active  map[string][]string // task key -> running step ids
	started map[string]bool     // task key -> Start called
	idle    map[string]bool     // finished stages not yet reported -> all cached
	last    []string            // recent output lines, for errors
}

var (
	stepLine  = regexp.MustCompile(`^#(\d+) (.*)$`)
	timestamp = regexp.MustCompile(`^\d+\.\d+ `)
	featureRE = regexp.MustCompile(`/opt/regent/features/([a-z0-9-]+)\.sh`)
)

// NewTracker creates the steps for a build of the given add-ons.
func NewTracker(rep progress.Reporter, features []profiles.Feature) *Tracker {
	b := &Tracker{tasks: map[string]progress.Step{}, headers: map[string]string{}, stepKey: map[string]string{}, active: map[string][]string{}, started: map[string]bool{}, idle: map[string]bool{}}
	g := rep.Phase("Image", "Image built", true)
	add := func(key, label string) {
		b.tasks[key] = g.Step(label)
		b.order = append(b.order, key)
	}
	add("base", "Base image (Debian)")
	add("packages", "System packages")
	add("user", "User and sshd")
	add("rex", "Rex")
	add("node", "Node.js and uv")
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
	case strings.Contains(header, "nodejs.org/dist"):
		return "node"
	case strings.HasPrefix(header, "[resolver]"), strings.HasPrefix(header, "oci-layout"), strings.Contains(header, "load metadata"):
		return "base"
	case strings.HasPrefix(header, "exporting"):
		return "save"
	}
	return ""
}

// Line consumes one line of build output.
func (b *Tracker) Line(s string) {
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
			b.flush(key)
			if !b.started[key] {
				b.started[key] = true
				t.Start()
			}
			b.active[key] = append(b.active[key], id)
			delete(b.idle, key)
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

func (b *Tracker) stepFinished(key, id string, cached bool) {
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
	// A stage may have several BuildKit steps (the base image has two), so it only
	// counts as finished once another stage starts or the build ends.
	if prev, ok := b.idle[key]; ok {
		cached = cached && prev
	}
	b.idle[key] = cached
}

// flush finishes stages that are idle, except key.
func (b *Tracker) flush(except string) {
	for _, k := range b.order {
		cached, ok := b.idle[k]
		if !ok || k == except {
			continue
		}
		delete(b.idle, k)
		if cached {
			b.tasks[k].Cached()
		} else {
			b.tasks[k].Done("")
		}
	}
}

// Finish settles stages the build never reported on.
func (b *Tracker) Finish(err error) {
	b.flush("")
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

func (b *Tracker) seen(key string) bool {
	for _, k := range b.stepKey {
		if k == key {
			return true
		}
	}
	return false
}

// Tail is the last lines of build output, for error messages.
func (b *Tracker) Tail() string {
	n := len(b.last)
	if n > 15 {
		n = 15
	}
	return strings.Join(b.last[len(b.last)-n:], "\n")
}

// TartTracker turns the tart backend's build output into steps: clone, boot, provision,
// each add-on, save.
type TartTracker struct {
	steps map[string]progress.Step
	cur   progress.Step
	last  []string
}

// NewTartTracker creates the steps for a tart build of the given add-ons.
func NewTartTracker(rep progress.Reporter, features []profiles.Feature) *TartTracker {
	g := rep.Phase("Image", "Image built", true)
	t := &TartTracker{steps: map[string]progress.Step{}}
	t.steps["clone"] = g.Step("Base image (macOS)")
	t.steps["boot"] = g.Step("Boot")
	t.steps["provision.sh"] = g.Step("Rex, ssh and tools")
	for _, f := range features {
		t.steps["features/"+f.ID+".sh"] = g.Step(f.Name)
	}
	t.steps["stop"] = g.Step("Save image")
	return t
}

func (t *TartTracker) start(key string) {
	s, ok := t.steps[key]
	if !ok {
		return
	}
	if t.cur != nil && t.cur.Running() {
		t.cur.Done("")
	}
	s.Start()
	t.cur = s
}

// Line reads one line of build output.
func (t *TartTracker) Line(line string) {
	t.last = append(t.last, line)
	if len(t.last) > 20 {
		t.last = t.last[1:]
	}
	switch {
	case strings.HasPrefix(line, "clone "):
		t.start("clone")
	case strings.HasPrefix(line, "boot "):
		t.start("boot")
	case strings.HasPrefix(line, "#step "):
		t.start(strings.TrimPrefix(line, "#step "))
	case strings.HasPrefix(line, "stop "):
		t.start("stop")
	default:
		if t.cur != nil && strings.TrimSpace(line) != "" {
			t.cur.Detail(strings.TrimSpace(line))
		}
	}
}

// Finish ends the running step.
func (t *TartTracker) Finish(err error) {
	if t.cur == nil || !t.cur.Running() {
		return
	}
	if err != nil {
		t.cur.Fail("")
	} else {
		t.cur.Done("")
	}
}

// Tail is the last lines of output, for errors.
func (t *TartTracker) Tail() string { return strings.Join(t.last, "\n") }
