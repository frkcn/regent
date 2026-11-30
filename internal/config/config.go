// Package config reads and writes ~/.config/regent/config.toml.
package config

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"

	"github.com/frkcn/regent/internal/state"
)

// Config is the user's regent configuration.
type Config struct {
	Create Create `toml:"create"`
}

// Create holds defaults for regent create.
type Create struct {
	// Agents installed in new environments. nil means "not chosen yet" (regent asks);
	// an empty list means "none".
	Agents *[]string `toml:"agents,omitempty"`
}

// Path is the config file location.
func Path() string { return filepath.Join(state.ConfigRoot(), "config.toml") }

// Load reads the config; a missing file is an empty config.
func Load() (*Config, error) {
	var c Config
	_, err := toml.DecodeFile(Path(), &c)
	if errors.Is(err, os.ErrNotExist) {
		return &Config{}, nil
	}
	return &c, err
}

// Save writes the config.
func (c *Config) Save() error {
	if err := os.MkdirAll(filepath.Dir(Path()), 0o755); err != nil {
		return err
	}
	f, err := os.Create(Path())
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.WriteString("# regent configuration. See: regent agents --help\n\n"); err != nil {
		return err
	}
	return toml.NewEncoder(f).Encode(c)
}
