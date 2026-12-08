// Package store keeps regent's per-environment metadata, keys and generated config.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"
)

// Schema is the version of env.json this regent writes. A newer one is refused rather
// than read and saved back without the fields this version doesn't know.
const Schema = 1

// Env is one regent environment.
type Env struct {
	Schema      int      `json:"schema"` // 0: written before 0.1.0
	Name        string   `json:"name"`
	Container   string   `json:"container,omitempty"` // backend machine name; default regent-<name>
	Profile     string   `json:"profile"`
	Backend     string   `json:"backend"`
	Image       string   `json:"image"`
	CPUs        int      `json:"cpus"`
	Memory      string   `json:"memory"`
	DNS         string   `json:"dns"`
	Mounts      []string `json:"mounts,omitempty"`
	Volumes     []string `json:"volumes,omitempty"`     // backend specs for Mounts
	HomeVolume  string   `json:"home_volume,omitempty"` // persistent /home/regent; empty for environments made before it existed
	Agents      []string `json:"agents"`
	Share       []string `json:"share,omitempty"` // shared items (internal/share)
	Tailscale   bool     `json:"tailscale"`
	TailnetURL  string   `json:"tailnet_url,omitempty"`
	TailnetName string   `json:"tailnet_name,omitempty"` // device FQDN, known once joined
	Desktop     bool     `json:"desktop,omitempty"`      // the Linux desktop add-on (regent desktop NAME)
	User        string   `json:"user,omitempty"`         // guest account; empty means regent
	NodeID      string   `json:"node_id,omitempty"`      // tells a fork's copied home from its own (fresh tailnet identity)
	Egress      bool     `json:"egress,omitempty"`       // guarded: outbound only through regent's proxy
	Allow       []string `json:"allow,omitempty"`        // hosts a guarded environment may reach
	Secrets     []string `json:"secrets,omitempty"`      // secrets the proxy injects for it
	ProxyPort   int      `json:"proxy_port,omitempty"`   // the proxy's loopback port for it
	IdleStop    string   `json:"idle_stop,omitempty"`    // stop after this long idle (Go duration); empty: never
	Protected   bool     `json:"protected,omitempty"`    // rm, reset --wipe and snapshot restore refuse it
	Ports       string   `json:"ports,omitempty"`        // "auto": its listening ports are forwarded to this Mac
	// Project is the regent.toml it was made from; Provision, Boot, Ready and ReadyTimeout
	// are that file's commands, kept so reset and start run them without it.
	Project      string   `json:"project,omitempty"`
	Provision    []string `json:"provision,omitempty"`
	Boot         []string `json:"boot,omitempty"`
	Ready        string   `json:"ready,omitempty"`
	ReadyTimeout string   `json:"ready_timeout,omitempty"`
	VNCPassword  string   `json:"vnc_password,omitempty"`  // unused since Screen Relay (kept for old records)
	DesktopToken string   `json:"desktop_token,omitempty"` // macOS: Screen Relay's access token
	// DesktopPort is the local port regent desktop forwards to: the same one every time, so
	// the viewer's settings (kept per address, like Fit or Actual size) are remembered.
	DesktopPort int       `json:"desktop_port,omitempty"`
	Created     time.Time `json:"created"`
}

var nameRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}[a-z0-9]$`)

// reserved are folders of regent's own in StateRoot, next to the environments' (Dir):
// an environment by one of these names would share it, and rm would delete it. New
// folders start with "_", which names can't.
var reserved = map[string]bool{"egress": true, "tart": true}

// ValidName reports whether name can be used for an environment (it becomes a container
// name, an ssh host alias, a Rex host label and part of a tailnet device name).
func ValidName(name string) error {
	if !nameRE.MatchString(name) {
		return fmt.Errorf("invalid name %q: use 2-32 lowercase letters, digits and dashes, starting with a letter", name)
	}
	if reserved[name] {
		return fmt.Errorf("%q is reserved: regent keeps its own files under that name; choose another", name)
	}
	return nil
}

// ContainerName is the backend resource name and ssh alias for an environment.
func (e *Env) ContainerName() string {
	if e.Container != "" {
		return e.Container
	}
	return ContainerName(e.Name)
}

// ContainerName is the backend resource name and ssh alias for an environment name.
func ContainerName(name string) string { return "regent-" + name }

// StateRoot is ~/.local/state/regent (XDG_STATE_HOME respected).
func StateRoot() string {
	if d := os.Getenv("XDG_STATE_HOME"); d != "" {
		return filepath.Join(d, "regent")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "state", "regent")
}

// ConfigRoot is ~/.config/regent (XDG_CONFIG_HOME respected).
func ConfigRoot() string {
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		return filepath.Join(d, "regent")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "regent")
}

// Dir is the private state directory of one environment.
func Dir(name string) string { return filepath.Join(StateRoot(), name) }

// KeyPath is the environment's private ssh key.
func KeyPath(name string) string { return filepath.Join(Dir(name), "id_ed25519") }

// KnownHostsPath is the environment's own known_hosts file.
func KnownHostsPath(name string) string { return filepath.Join(Dir(name), "known_hosts") }

func metaPath(name string) string { return filepath.Join(Dir(name), "env.json") }

// ErrNotFound is returned by Load for an unknown environment.
var ErrNotFound = errors.New("no such environment")

// Load reads an environment's metadata.
func Load(name string) (*Env, error) {
	b, err := os.ReadFile(metaPath(name))
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s (see: regent ls)", ErrNotFound, name)
	}
	if err != nil {
		return nil, err
	}
	var e Env
	if err := json.Unmarshal(b, &e); err != nil {
		return nil, fmt.Errorf("reading %s: %w", metaPath(name), err)
	}
	if e.Schema > Schema {
		return nil, fmt.Errorf("%s was written by a newer regent (schema %d; this one knows %d): upgrade regent", metaPath(name), e.Schema, Schema)
	}
	return &e, nil
}

// Save writes an environment's metadata, creating its private directory.
func (e *Env) Save() error {
	if err := os.MkdirAll(Dir(e.Name), 0o700); err != nil {
		return err
	}
	e.Schema = Schema
	b, err := json.MarshalIndent(e, "", "  ")
	if err != nil {
		return err
	}
	return WriteFile(metaPath(e.Name), append(b, '\n'), 0o600)
}

// WriteFile writes data to path through a temporary file in the same directory and a
// rename, so a crash, a kill or a concurrent reader never sees a partial file.
func WriteFile(path string, data []byte, perm os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp) // after a successful rename there's nothing left to remove
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(perm); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Remove deletes an environment's state directory (keys included).
func Remove(name string) error { return os.RemoveAll(Dir(name)) }

// List returns all known environments, sorted by name.
func List() ([]*Env, error) {
	entries, err := os.ReadDir(StateRoot())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var envs []*Env
	for _, d := range entries {
		if !d.IsDir() {
			continue
		}
		if e, err := Load(d.Name()); err == nil {
			envs = append(envs, e)
		}
	}
	sort.Slice(envs, func(i, j int) bool { return envs[i].Name < envs[j].Name })
	return envs, nil
}

// Broken lists the environment records List skips because they can't be read (a damaged
// file, or one from a newer regent). Whatever deletes shared things (images) must treat
// them as still using everything.
func Broken() []error {
	entries, err := os.ReadDir(StateRoot())
	if err != nil {
		return nil
	}
	var out []error
	for _, d := range entries {
		if !d.IsDir() {
			continue
		}
		if _, err := os.Stat(metaPath(d.Name())); err != nil {
			continue // regent's own folders (egress, tart, _idle, ...)
		}
		if _, err := Load(d.Name()); err != nil {
			out = append(out, err)
		}
	}
	return out
}

// GuestUser is the guest account regent and Rex use: regent on Linux, admin on macOS.
func (e *Env) GuestUser() string {
	if e.User == "" {
		return "regent"
	}
	return e.User
}
