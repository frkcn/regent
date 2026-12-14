package store

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"
)

// Config is the user's regent configuration.
type Config struct {
	// OPAccount picks the 1Password account for op:// references, e.g. my.1password.com.
	OPAccount string   `toml:"op_account,omitempty"`
	Create    Create   `toml:"create"`
	Rex       Rex      `toml:"rex"`
	Egress    Egress   `toml:"egress"`
	Secrets   []Secret `toml:"secrets,omitempty"`
}

// Egress holds defaults for guarded environments.
type Egress struct {
	// Allow replaces the built-in list of hosts guarded environments may reach.
	Allow []string `toml:"allow,omitempty"`
}

// Secret is a value regent's proxy puts into requests to Hosts in place of a placeholder,
// so guarded environments never hold it. Ref is a secret reference (op://, keychain:,
// file:, env:).
type Secret struct {
	Name  string   `toml:"name"`
	Env   string   `toml:"env"`
	Hosts []string `toml:"hosts"`
	Ref   string   `toml:"ref"`
}

// Rex holds how regent works with the Rex app.
type Rex struct {
	// AppHosts: "copy" (default) puts the environment's address on the clipboard after
	// create, for Rex.app's Add Remote Host; "off" only prints it.
	AppHosts string `toml:"app_hosts,omitempty"`
}

// Create holds defaults for regent create.
type Create struct {
	// Agents installed in new environments. nil means "not chosen yet" (regent asks);
	// an empty list means "none".
	Agents *[]string `toml:"agents,omitempty"`
	// Network is how Rex reaches new environments: "tailnet" (Tailscale, with ssh as the
	// backup) or "ssh" (this Mac only). Empty means "not chosen yet" (regent asks).
	Network string `toml:"network,omitempty"`
	// Share lists the items (logins and settings) new environments share; nil means
	// "not chosen yet" (regent asks).
	Share *[]string `toml:"share,omitempty"`
	// IdleStop stops new environments after this long idle (e.g. 30m); empty: never.
	IdleStop string `toml:"idle_stop,omitempty"`
	// Ports "auto" forwards new environments' listening ports to this Mac; empty: off.
	Ports string `toml:"ports,omitempty"`
	// Git "off" means regent leaves git to each environment: no shared identity, and
	// regent create doesn't ask for one.
	Git string `toml:"git,omitempty"`
}

// ConfigPath is the config file location.
func ConfigPath() string { return filepath.Join(ConfigRoot(), "config.toml") }

// LoadConfig reads the config; a missing file is an empty config.
func LoadConfig() (*Config, error) {
	var file struct {
		Config
		// op_account was in [tailscale] while regent kept tailnet credentials there. Saving
		// the config drops that section.
		Old struct {
			OPAccount string `toml:"op_account"`
		} `toml:"tailscale"`
	}
	_, err := toml.DecodeFile(ConfigPath(), &file)
	if errors.Is(err, os.ErrNotExist) {
		return &Config{}, nil
	}
	c := file.Config
	if c.OPAccount == "" {
		c.OPAccount = file.Old.OPAccount
	}
	return &c, err
}

// Save writes the config, readable only by the user (it names where secrets are), to a
// temporary file renamed over the old one, so a failed write never leaves half a config.
func (c *Config) Save() error {
	dir := filepath.Dir(ConfigPath())
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// MkdirAll leaves an existing directory as it was; older versions made it 0755.
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "config.toml.tmp*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // fails harmlessly once renamed
	if _, err := f.WriteString("# regent configuration. See: regent config --help, regent agents --help\n\n"); err != nil {
		f.Close()
		return err
	}
	if err := toml.NewEncoder(f).Encode(c); err != nil {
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
	return os.Rename(f.Name(), ConfigPath())
}
