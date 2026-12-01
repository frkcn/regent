// Package rexlua installs regent's Rex actions: a Lua file in Rex's config directory,
// loaded from init.lua, that puts regent's commands in Rex's command palette.
package rexlua

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

//go:embed regent.lua
var script string

// marker ends the line regent adds to init.lua, so uninstall finds it.
const marker = "-- regent: Rex actions (regent rex uninstall removes this line)"

// Dir is Rex's config directory: $XDG_CONFIG_HOME/rex or ~/.config/rex.
func Dir() string {
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		return filepath.Join(d, "rex")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "rex")
}

// ScriptPath is where regent's actions are written.
func ScriptPath() string { return filepath.Join(Dir(), "regent.lua") }

// InitPath is Rex's config file.
func InitPath() string { return filepath.Join(Dir(), "init.lua") }

// Line is what init.lua gets to load the actions.
func Line() string { return fmt.Sprintf("dofile(%q) %s", ScriptPath(), marker) }

// Script is the Lua file for the regent binary at regentPath.
func Script(regentPath string) string {
	return strings.ReplaceAll(script, "{{REGENT}}", strings.ReplaceAll(regentPath, `"`, `\"`))
}

// Installed reports whether init.lua loads the actions.
func Installed() bool {
	b, err := os.ReadFile(InitPath())
	return err == nil && strings.Contains(string(b), marker)
}

// WriteScript writes the actions for regentPath.
func WriteScript(regentPath string) error {
	if err := os.MkdirAll(Dir(), 0o755); err != nil {
		return err
	}
	return os.WriteFile(ScriptPath(), []byte(Script(regentPath)), 0o644)
}

// AddLine appends the loading line to init.lua (creating it) unless it's there.
func AddLine() error {
	b, err := os.ReadFile(InitPath())
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	s := string(b)
	if strings.Contains(s, marker) {
		return nil
	}
	if s != "" && !strings.HasSuffix(s, "\n") {
		s += "\n"
	}
	if s != "" {
		s += "\n"
	}
	s += Line() + "\n"
	return os.WriteFile(InitPath(), []byte(s), 0o644)
}

// Remove takes the line out of init.lua and deletes the script.
func Remove() error {
	b, err := os.ReadFile(InitPath())
	if err == nil {
		var keep []string
		for _, l := range strings.Split(string(b), "\n") {
			if !strings.Contains(l, marker) {
				keep = append(keep, l)
			}
		}
		s := strings.TrimRight(strings.Join(keep, "\n"), "\n")
		if s != "" {
			s += "\n" // and the blank line install put before ours is gone too
		}
		if err := os.WriteFile(InitPath(), []byte(s), 0o644); err != nil {
			return err
		}
	}
	if err := os.Remove(ScriptPath()); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
