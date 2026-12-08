// Package project reads regent.toml: a project's environment, kept with its code. It
// says what to create (profile, agents, resources, mounts, egress) and what to run in the
// guest (provision, boot, ready).
//
// The file usually comes with a repository someone cloned, so it can only shape the
// disposable machine: it can't share the user's logins or secrets, put the machine on
// their tailnet, forward its ports to this Mac, or mount anything outside its own folder.
package project

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// FileName is the project file regent looks for.
const FileName = "regent.toml"

// DefaultReadyTimeout is how long ready may take when the file doesn't say.
const DefaultReadyTimeout = 2 * time.Minute

// File is a parsed regent.toml.
type File struct {
	Path string // absolute path of the file
	Dir  string // its folder; relative mounts start here

	Name     string    // the environment regent up makes; empty: from Dir
	Profile  string    // linux, macos, xcode
	Agents   *[]string // nil: not set; empty: none
	Desktop  *bool     // nil: not set
	CPUs     int       // 0: not set
	Memory   string
	Network  string // tailnet or ssh
	IdleStop string
	Egress   string   // guarded or open
	Allow    []string // hosts a guarded environment may reach besides the defaults
	Ports    string   // auto or off
	// Mounts are PATH[:GUEST_PATH][:ro] with PATH made absolute; each is inside Dir.
	Mounts []string

	Provision    []string // run once per new system (create, reset)
	Boot         []string // run on every start, after provision
	Ready        string   // passes once the environment is ready
	ReadyTimeout time.Duration
}

// raw is the file as written.
type raw struct {
	Name         string    `toml:"name"`
	Profile      string    `toml:"profile"`
	Agents       *[]string `toml:"agents"`
	Desktop      *bool     `toml:"desktop"`
	CPUs         int       `toml:"cpus"`
	Memory       string    `toml:"memory"`
	Network      string    `toml:"network"`
	IdleStop     string    `toml:"idle_stop"`
	Egress       string    `toml:"egress"`
	Allow        []string  `toml:"allow"`
	Ports        string    `toml:"ports"`
	Mounts       []string  `toml:"mounts"`
	Provision    []string  `toml:"provision"`
	Boot         []string  `toml:"boot"`
	Ready        string    `toml:"ready"`
	ReadyTimeout string    `toml:"ready_timeout"`
}

// refused are keys that would hand the user's own things to whatever wrote the file.
var refused = map[string]string{
	"share":   "shared logins are your choice, not a project's: regent create asks, or use --share",
	"secret":  "secrets are your choice, not a project's: use --secret",
	"secrets": "secrets are your choice, not a project's: use --secret",
}

// Find looks for regent.toml in dir and its parents, and returns its path.
func Find(dir string) (string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	for d := dir; ; d = filepath.Dir(d) {
		p := filepath.Join(d, FileName)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p, nil
		}
		if filepath.Dir(d) == d {
			return "", fmt.Errorf("no %s in %s or any folder above it", FileName, dir)
		}
	}
}

// Load reads and checks a project file.
func Load(path string) (*File, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		return nil, err
	}
	f, err := Parse(string(b), filepath.Dir(abs))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", abs, err)
	}
	f.Path = abs
	return f, nil
}

// Parse reads a project file's text; dir is its folder.
func Parse(text, dir string) (*File, error) {
	var r raw
	md, err := toml.Decode(text, &r)
	if err != nil {
		return nil, err
	}
	if extra := md.Undecoded(); len(extra) > 0 {
		var msgs []string
		for _, k := range extra {
			if why, ok := refused[k.String()]; ok {
				msgs = append(msgs, fmt.Sprintf("%s isn't allowed (%s)", k, why))
			} else {
				msgs = append(msgs, fmt.Sprintf("unknown key %s", k))
			}
		}
		sort.Strings(msgs)
		return nil, errors.New(strings.Join(msgs, "; "))
	}
	f := &File{
		Dir: dir, Name: r.Name, Profile: r.Profile, Agents: r.Agents, Desktop: r.Desktop,
		CPUs: r.CPUs, Memory: r.Memory, Network: r.Network, IdleStop: r.IdleStop,
		Egress: r.Egress, Allow: r.Allow, Ports: r.Ports,
		Provision: nonEmpty(r.Provision), Boot: nonEmpty(r.Boot), Ready: strings.TrimSpace(r.Ready),
		ReadyTimeout: DefaultReadyTimeout,
	}
	if err := f.check(); err != nil {
		return nil, err
	}
	if r.ReadyTimeout != "" {
		d, err := time.ParseDuration(r.ReadyTimeout)
		if err != nil || d <= 0 {
			return nil, fmt.Errorf("ready_timeout %q: use a duration such as 90s or 5m", r.ReadyTimeout)
		}
		f.ReadyTimeout = d
	}
	for _, m := range r.Mounts {
		abs, err := mount(dir, m)
		if err != nil {
			return nil, err
		}
		f.Mounts = append(f.Mounts, abs)
	}
	return f, nil
}

func (f *File) check() error {
	oneOf := func(key, v string, ok ...string) error {
		if v == "" {
			return nil
		}
		for _, o := range ok {
			if v == o {
				return nil
			}
		}
		return fmt.Errorf("%s %q: use %s", key, v, strings.Join(ok, " or "))
	}
	// A project can narrow what create does, never widen it past this Mac's VM: being on
	// the user's tailnet and holding ports on the Mac are theirs to give, with a flag.
	if f.Network == "tailnet" {
		return errors.New(`network = "tailnet" isn't allowed: it would put the project's commands on your tailnet; pass --network tailnet yourself`)
	}
	if f.Ports == "auto" {
		return errors.New(`ports = "auto" isn't allowed: it would let the project take ports on this Mac; pass --ports auto yourself`)
	}
	for _, err := range []error{
		oneOf("network", f.Network, "ssh"),
		oneOf("egress", f.Egress, "guarded", "open"),
		oneOf("ports", f.Ports, "off"),
	} {
		if err != nil {
			return err
		}
	}
	if f.CPUs < 0 {
		return fmt.Errorf("cpus %d: use a positive number", f.CPUs)
	}
	if len(f.Allow) > 0 && f.Egress != "guarded" {
		return errors.New(`allow is for guarded environments: add egress = "guarded"`)
	}
	return nil
}

// mount resolves a mount's host path against dir and refuses one outside it.
func mount(dir, spec string) (string, error) {
	parts := strings.Split(spec, ":")
	host := parts[0]
	if host == "" || strings.HasPrefix(host, "~") {
		return "", fmt.Errorf("mount %q: give a path inside the project, relative to %s (such as . or ./src)", spec, FileName)
	}
	if !filepath.IsAbs(host) {
		host = filepath.Join(dir, host)
	}
	host = filepath.Clean(host)
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(host)
	if err != nil {
		return "", fmt.Errorf("mount %q: %w", spec, err)
	}
	if real != root && !strings.HasPrefix(real, root+string(filepath.Separator)) {
		return "", fmt.Errorf("mount %q is outside the project's folder %s", spec, dir)
	}
	parts[0] = host
	return strings.Join(parts, ":"), nil
}

func nonEmpty(in []string) []string {
	var out []string
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

var notName = regexp.MustCompile(`[^a-z0-9-]+`)

// EnvName is the environment's name: the file's name, or else its folder's, made into a
// valid environment name (my_App → my-app).
func (f *File) EnvName() string {
	if f.Name != "" {
		return f.Name
	}
	n := notName.ReplaceAllString(strings.ToLower(filepath.Base(f.Dir)), "-")
	n = strings.Trim(n, "-")
	for n != "" && (n[0] < 'a' || n[0] > 'z') {
		n = n[1:]
	}
	if len(n) > 32 {
		n = strings.TrimRight(n[:32], "-")
	}
	if len(n) < 2 {
		n = "project"
	}
	return n
}
