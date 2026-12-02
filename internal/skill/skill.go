// Package skill is regent's guide for coding agents (Claude Code, Codex, OpenCode, Pi, ...)
// and the skill files that point them to it. The skill is a stub that runs
// `regent skill show`, so the guide always matches the installed regent.
package skill

import (
	_ "embed"
	"os"
	"path/filepath"
	"strings"
)

//go:embed guide.md
var Guide string

// stub is SKILL.md: when to use regent, and where its guide comes from.
//
//go:embed SKILL.md
var stub string

// Target is where an agent family reads skills.
type Target struct {
	Agents string // who reads it
	Dir    string // the skill's directory
}

// Targets: Claude Code reads ~/.claude/skills; Codex, OpenCode and Pi read ~/.agents/skills.
func Targets() []Target {
	home, _ := os.UserHomeDir()
	return []Target{
		{"Claude Code", filepath.Join(home, ".claude", "skills", "regent")},
		{"Codex, OpenCode, Pi", filepath.Join(home, ".agents", "skills", "regent")},
	}
}

// Installed reports whether t has regent's skill (any version).
func (t Target) Installed() bool {
	b, err := os.ReadFile(filepath.Join(t.Dir, "SKILL.md"))
	return err == nil && strings.Contains(string(b), "regent-stub:")
}

// Current reports whether t has this regent's skill file.
func (t Target) Current() bool {
	b, err := os.ReadFile(filepath.Join(t.Dir, "SKILL.md"))
	return err == nil && string(b) == stub
}

// Install writes the skill. A skill named regent that regent didn't write is left alone.
func (t Target) Install() error {
	p := filepath.Join(t.Dir, "SKILL.md")
	if b, err := os.ReadFile(p); err == nil && !strings.Contains(string(b), "regent-stub:") {
		return &ForeignError{Path: p}
	}
	if err := os.MkdirAll(t.Dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(stub), 0o644)
}

// Remove deletes the skill if regent wrote it.
func (t Target) Remove() error {
	if !t.Installed() {
		return nil
	}
	return os.RemoveAll(t.Dir)
}

// ForeignError is a skill named regent that regent didn't write.
type ForeignError struct{ Path string }

func (e *ForeignError) Error() string {
	return e.Path + " exists and wasn't written by regent; left as it is"
}
