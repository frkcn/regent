package profiles

import (
	"fmt"
	"os/exec"
	"sort"
	"strings"
)

// Feature is an optional add-on installed into an environment's image.
type Feature struct {
	ID      string
	Name    string
	Aliases []string // other names accepted on the command line
	Bins    []string // commands that show it's installed on the Mac
	Needs   []string // other features installed first
	Version string   // command that prints the installed version, run in a login shell
	Hidden  bool     // a dependency, not offered on its own
}

// Features is every add-on, in the order they are offered.
var Features = []Feature{
	{ID: "claude-code", Name: "Claude Code", Aliases: []string{"claude"}, Bins: []string{"claude"}, Version: "claude --version"},
	{ID: "codex", Name: "Codex CLI", Bins: []string{"codex"}, Needs: []string{"node"}, Version: "codex --version"},
	{ID: "opencode", Name: "opencode", Bins: []string{"opencode"}, Version: "opencode --version"},
	{ID: "pi", Name: "pi", Bins: []string{"pi"}, Needs: []string{"node"}, Version: "pi --version"},
	{ID: "antigravity", Name: "Antigravity CLI", Aliases: []string{"agy", "gemini", "gemini-cli"}, Bins: []string{"agy"}, Version: "agy --version"},
	{ID: "node", Name: "Node.js (LTS, via mise)", Hidden: true, Version: "node --version"},
	// desktop is chosen with create --desktop, not as an agent.
	{ID: "desktop", Name: "Linux desktop (Xfce, Chromium, Screen Relay)", Hidden: true, Needs: []string{"node"}},
}

// Agents are the features offered to users (everything not hidden).
func Agents() []Feature {
	var out []Feature
	for _, f := range Features {
		if !f.Hidden {
			out = append(out, f)
		}
	}
	return out
}

// Lookup finds a feature by ID or alias.
func Lookup(name string) (Feature, bool) {
	name = strings.ToLower(strings.TrimSpace(name))
	for _, f := range Features {
		if f.ID == name {
			return f, true
		}
		for _, a := range f.Aliases {
			if a == name {
				return f, true
			}
		}
	}
	return Feature{}, false
}

// ParseList parses "claude,codex" into canonical feature IDs. "none" or "" is empty, and
// "detected" means the agents found on this Mac.
func ParseList(s string) ([]string, error) {
	s = strings.TrimSpace(s)
	switch s {
	case "", "none":
		return []string{}, nil
	case "detected":
		return Detected(), nil
	}
	var ids []string
	for _, part := range strings.Split(s, ",") {
		if strings.TrimSpace(part) == "" {
			continue
		}
		f, ok := Lookup(part)
		if !ok || f.Hidden {
			return nil, fmt.Errorf("unknown agent %q (see: regent agents ls)", strings.TrimSpace(part))
		}
		ids = append(ids, f.ID)
	}
	return ids, nil
}

// Detected returns the agents whose commands are on this Mac's PATH.
func Detected() []string {
	ids := []string{}
	for _, f := range Agents() {
		if IsDetected(f) {
			ids = append(ids, f.ID)
		}
	}
	return ids
}

// IsDetected reports whether one of the feature's commands is on this Mac's PATH.
func IsDetected(f Feature) bool {
	for _, b := range f.Bins {
		if _, err := exec.LookPath(b); err == nil {
			return true
		}
	}
	return false
}

// Resolve expands dependencies and returns features in install order: dependencies first,
// then the rest in the order of Features (stable, so equal selections share an image).
func Resolve(ids []string) ([]Feature, error) {
	want := map[string]bool{}
	var add func(id string) error
	add = func(id string) error {
		f, ok := Lookup(id)
		if !ok {
			return fmt.Errorf("unknown add-on %q", id)
		}
		if want[f.ID] {
			return nil
		}
		want[f.ID] = true
		for _, n := range f.Needs {
			if err := add(n); err != nil {
				return err
			}
		}
		return nil
	}
	for _, id := range ids {
		if err := add(id); err != nil {
			return nil, err
		}
	}
	var deps, rest []Feature
	for _, f := range Features {
		if !want[f.ID] {
			continue
		}
		if f.Hidden {
			deps = append(deps, f)
		} else {
			rest = append(rest, f)
		}
	}
	return append(deps, rest...), nil
}

// Names returns display names for IDs, for messages.
func Names(ids []string) string {
	if len(ids) == 0 {
		return "none"
	}
	var names []string
	for _, id := range ids {
		if f, ok := Lookup(id); ok {
			names = append(names, f.Name)
		}
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}
