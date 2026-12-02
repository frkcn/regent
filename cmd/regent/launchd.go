package main

import (
	"context"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/frkcn/regent/internal/run"
)

// removeAgent stops and uninstalls a launchd agent ensureAgent installed, if it is.
func removeAgent(label string) error {
	home, _ := os.UserHomeDir()
	path := filepath.Join(home, "Library", "LaunchAgents", label+".plist")
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	_, _ = sys.Output(context.Background(), run.Command("launchctl", "bootout", "gui/"+strconv.Itoa(os.Getuid())+"/"+label))
	return os.Remove(path)
}

// ensureAgent installs and starts a launchd agent that runs this regent with args, and
// restarts it when the regent binary changed.
func ensureAgent(label string, args []string, logPath string) error {
	ctx := context.Background()
	self, err := selfPath()
	if err != nil {
		return err
	}
	var argv strings.Builder
	for _, s := range append([]string{self}, args...) {
		fmt.Fprintf(&argv, "<string>%s</string>", html.EscapeString(s))
	}
	logPath = html.EscapeString(logPath)
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>%s</string>
  <key>ProgramArguments</key>
  <array>%s</array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>ThrottleInterval</key><integer>5</integer>
  <key>StandardOutPath</key><string>%s</string>
  <key>StandardErrorPath</key><string>%s</string>
</dict>
</plist>
`, label, argv.String(), logPath, logPath)
	dir := filepath.Dir(html.UnescapeString(logPath))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	home, _ := os.UserHomeDir()
	path := filepath.Join(home, "Library", "LaunchAgents", label+".plist")
	domain := "gui/" + strconv.Itoa(os.Getuid())
	if old, _ := os.ReadFile(path); string(old) != plist {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		_, _ = sys.Output(ctx, run.Command("launchctl", "bootout", domain+"/"+label))
		if err := os.WriteFile(path, []byte(plist), 0o644); err != nil {
			return err
		}
	}
	if _, err := sys.Output(ctx, run.Command("launchctl", "print", domain+"/"+label)); err != nil {
		if _, err := sys.Output(ctx, run.Command("launchctl", "bootstrap", domain, path)); err != nil {
			return err // run.Error carries launchctl's stderr
		}
	}
	// A rebuilt or updated regent: restart the agent so it runs the new binary.
	if fi, err := os.Stat(self); err == nil {
		stamp := filepath.Join(dir, "binary")
		cur := strconv.FormatInt(fi.ModTime().UnixNano(), 10)
		if old, _ := os.ReadFile(stamp); string(old) != cur {
			_, _ = sys.Output(ctx, run.Command("launchctl", "kickstart", "-k", domain+"/"+label))
			_ = os.WriteFile(stamp, []byte(cur), 0o600)
		}
	}
	return nil
}
