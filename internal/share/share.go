// Package share keeps logins and settings that environments share: log in once in any
// environment, and every environment sharing that item uses the same login. The store is
// a directory on the Mac; each item is mounted (virtiofs) only into the environments that
// opt in, at /regent-shared/<id>. Agents find it through their own settings (an
// environment variable such as CLAUDE_CONFIG_DIR) or a linked directory in the home.
package share

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// GuestRoot is where items are mounted in a guest.
const GuestRoot = "/regent-shared"

// Item is something environments can share.
type Item struct {
	ID    string
	Name  string
	Agent string // the add-on it belongs to; "" for gh and git
	// Env is set in the guest's login shells (values may use {dir}, the item's mount).
	Env map[string]string
	// Links maps a path in the guest home to a directory in the item ({dir}/...).
	Links map[string]string
	// LoggedIn are files in the item (relative to its store directory) whose presence
	// means someone has logged in; empty when regent can't tell.
	LoggedIn []string
	// Login is the command that logs in, run once in any environment sharing the item.
	Login string
}

// Items is every shareable item, in display order.
var Items = []Item{
	{ID: "claude-code", Name: "Claude Code", Agent: "claude-code", Env: map[string]string{"CLAUDE_CONFIG_DIR": "{dir}"}, LoggedIn: []string{".credentials.json"}, Login: "claude, then /login"},
	{ID: "codex", Name: "Codex CLI", Agent: "codex", Env: map[string]string{"CODEX_HOME": "{dir}"}, LoggedIn: []string{"auth.json"}, Login: "codex login"},
	{ID: "opencode", Name: "opencode", Agent: "opencode", Links: map[string]string{".config/opencode": "{dir}/config", ".local/share/opencode": "{dir}/data"}, LoggedIn: []string{"data/auth.json"}, Login: "opencode auth login"},
	{ID: "pi", Name: "pi", Agent: "pi", Links: map[string]string{".pi": "{dir}/pi"}, LoggedIn: []string{"pi/agent/auth.json"}, Login: "pi, then /login"},
	{ID: "antigravity", Name: "Antigravity CLI", Agent: "antigravity", Links: map[string]string{".antigravity": "{dir}/antigravity", ".gemini": "{dir}/gemini"}, Login: "agy"},
	{ID: "gh", Name: "GitHub CLI login", Env: map[string]string{"GH_CONFIG_DIR": "{dir}"}, LoggedIn: []string{"hosts.yml"}, Login: "gh auth login"},
}

// gitItem is the git identity: not a choice per environment but set once (regent create
// asks, or regent config set git) and given to every environment. Its config also makes
// gh git's credential helper for GitHub.
var gitItem = Item{ID: GitID, Name: "git identity", Env: map[string]string{"GIT_CONFIG_GLOBAL": "{dir}/config"}}

// GitID is the store directory of the git identity.
const GitID = "git"

// WithGit returns ids with the git identity added when it's set (and any old "git" entry
// from when it was a shared item dropped otherwise).
func WithGit(ids []string) []string {
	out := make([]string, 0, len(ids)+1)
	for _, id := range ids {
		if id != GitID {
			out = append(out, id)
		}
	}
	if GitSet() {
		out = append(out, GitID)
	}
	return out
}

// Lookup finds an item by ID (or the agent's alias via its ID).
func Lookup(id string) (Item, bool) {
	for _, it := range Items {
		if it.ID == id {
			return it, true
		}
	}
	return Item{}, false
}

// For returns the items that make sense for an environment with these agents: the
// agents' own items plus gh.
func For(agents []string) []Item {
	has := map[string]bool{}
	for _, a := range agents {
		has[a] = true
	}
	var out []Item
	for _, it := range Items {
		if it.Agent == "" || has[it.Agent] {
			out = append(out, it)
		}
	}
	return out
}

// Parse turns "claude-code,gh" into item IDs; "none" or "" is empty.
func Parse(s string) ([]string, error) {
	s = strings.TrimSpace(s)
	if s == "" || s == "none" {
		return []string{}, nil
	}
	var ids []string
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p == "claude" {
			p = "claude-code"
		}
		if _, ok := Lookup(p); !ok {
			return nil, fmt.Errorf("unknown shared item %q (see: regent share ls)", p)
		}
		ids = append(ids, p)
	}
	return ids, nil
}

// Dir is the store on the Mac: ~/.local/share/regent/shared (XDG_DATA_HOME respected).
func Dir() string {
	if d := os.Getenv("XDG_DATA_HOME"); d != "" {
		return filepath.Join(d, "regent", "shared")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "regent", "shared")
}

// ItemDir is one item's directory in the store.
func ItemDir(id string) string { return filepath.Join(Dir(), id) }

// Ensure creates the store directories for ids, private to the user.
func Ensure(ids []string) error {
	if err := os.MkdirAll(Dir(), 0o700); err != nil {
		return err
	}
	if err := os.Chmod(Dir(), 0o700); err != nil {
		return err
	}
	for _, id := range ids {
		if err := os.MkdirAll(ItemDir(id), 0o700); err != nil {
			return err
		}
	}
	return nil
}

// Empty reports whether an item has nothing in the store yet.
func Empty(id string) bool {
	entries, err := os.ReadDir(ItemDir(id))
	return err != nil || len(entries) == 0
}

// Size is the item's size in bytes in the store.
func Size(id string) int64 {
	var n int64
	filepath.WalkDir(ItemDir(id), func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if fi, err := d.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}

// Guest describes, for the guest's entrypoint, what to set up for ids:
//
//	REGENT_SHARE_ENV   "NAME=value;NAME=value"     exported in login shells
//	REGENT_SHARE_LINKS "home/path=target;..."      directories linked into the home
//
// and returns the volume specs that mount each item.
func Guest(ids []string) (env map[string]string, volumes []string) {
	return GuestAt(ids, GuestRoot)
}

// GuestAt is Guest for a guest that sees the items under root (macOS guests: where tart
// mounts shared folders). The volume specs still name /regent-shared/<id>; the last part
// is the share's name.
func GuestAt(ids []string, root string) (env map[string]string, volumes []string) {
	var envs, links []string
	for _, id := range ids {
		it, ok := Lookup(id)
		if id == GitID {
			it, ok = gitItem, true
		}
		if !ok {
			continue
		}
		dir := root + "/" + id
		volumes = append(volumes, ItemDir(id)+":"+GuestRoot+"/"+id)
		for _, k := range sortedKeys(it.Env) {
			envs = append(envs, k+"="+strings.ReplaceAll(it.Env[k], "{dir}", dir))
		}
		for _, k := range sortedKeys(it.Links) {
			links = append(links, k+"="+strings.ReplaceAll(it.Links[k], "{dir}", dir))
		}
	}
	env = map[string]string{}
	if len(envs) > 0 {
		env["REGENT_SHARE_ENV"] = strings.Join(envs, ";")
	}
	if len(links) > 0 {
		env["REGENT_SHARE_LINKS"] = strings.Join(links, ";")
	}
	return env, volumes
}

// IsLoggedIn reports whether the store holds a login for the item: true, false, or
// known=false when regent can't tell.
func (it Item) IsLoggedIn() (in, known bool) {
	if len(it.LoggedIn) == 0 {
		return false, false
	}
	for _, f := range it.LoggedIn {
		if _, err := os.Stat(filepath.Join(ItemDir(it.ID), f)); err == nil {
			return true, true
		}
	}
	return false, true
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
