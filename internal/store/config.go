package store

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"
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

// ConfigPath is the config file location.
func ConfigPath() string { return filepath.Join(ConfigRoot(), "config.toml") }

// LoadConfig reads the config; a missing file is an empty config.
func LoadConfig() (*Config, error) {
	var c Config
	_, err := toml.DecodeFile(ConfigPath(), &c)
	if errors.Is(err, os.ErrNotExist) {
		return &Config{}, nil
	}
	return &c, err
}

// Save writes the config.
func (c *Config) Save() error {
	if err := os.MkdirAll(filepath.Dir(ConfigPath()), 0o755); err != nil {
		return err
	}
	f, err := os.Create(ConfigPath())
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.WriteString("# regent configuration. See: regent agents --help\n\n"); err != nil {
		return err
	}
	return toml.NewEncoder(f).Encode(c)
}
