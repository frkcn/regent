package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/frkcn/regent/internal/rexlua"
	"github.com/frkcn/regent/internal/run"
	"github.com/frkcn/regent/internal/skill"
	"github.com/frkcn/regent/internal/store"
	"github.com/frkcn/regent/internal/ui"
)

// How regent keeps itself current:
//
//   - After an upgrade, the first run of the new version rewrites what an older regent
//     wrote outside its binary (afterUpgrade).
//   - Once a day, in a terminal, it looks for a newer release and says so (updateCheck).
//   - regent update upgrades it (Homebrew) or says how (built from source).
//   - ls and doctor point at environments whose image an older regent built.

const releasesAPI = "https://api.github.com/repos/frkcn/regent/releases/latest"

// releaseNotice is the state of the update check, in update.json.
type releaseNotice struct {
	Checked  time.Time `json:"checked"`
	Latest   string    `json:"latest,omitempty"`
	Notified time.Time `json:"notified,omitempty"`
}

func updatePath() string { return filepath.Join(store.StateRoot(), "update.json") }

func loadNotice() releaseNotice {
	var n releaseNotice
	if b, err := os.ReadFile(updatePath()); err == nil {
		_ = json.Unmarshal(b, &n)
	}
	return n
}

func (n releaseNotice) save() {
	b, _ := json.MarshalIndent(n, "", "  ")
	_ = os.MkdirAll(store.StateRoot(), 0o700)
	_ = store.WriteFile(updatePath(), b, 0o600)
}

// latestRelease asks GitHub for the newest release's version (without the v).
func latestRelease(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, releasesAPI, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "regent/"+version)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GitHub answered %s", resp.Status)
	}
	var r struct {
		Tag string `json:"tag_name"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return "", err
	}
	return strings.TrimPrefix(r.Tag, "v"), nil
}

// newer reports whether version a is newer than b (x.y.z; a pre-release is older than its
// release). Anything unparsable is never newer.
func newer(a, b string) bool {
	pa, oka := parseVersion(a)
	pb, okb := parseVersion(b)
	if !oka || !okb {
		return false
	}
	for i := 0; i < 3; i++ {
		if pa.n[i] != pb.n[i] {
			return pa.n[i] > pb.n[i]
		}
	}
	return pa.pre == "" && pb.pre != "" || pa.pre != "" && pb.pre != "" && pa.pre > pb.pre
}

type semver struct {
	n   [3]int
	pre string
}

func parseVersion(s string) (semver, bool) {
	var v semver
	s = strings.TrimPrefix(s, "v")
	s, v.pre, _ = strings.Cut(s, "-")
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return v, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return v, false
		}
		v.n[i] = n
	}
	return v, true
}

// updateChecks reports whether this run may look for and announce a new release: a
// release build, in a terminal, not in CI, not turned off, not a command regent runs
// for itself.
func updateChecks(cmd *cobra.Command) bool {
	if !releaseVersion.MatchString("v"+version) || os.Getenv("REGENT_NO_UPDATE_CHECK") != "" || os.Getenv("CI") != "" || !interactive() {
		return false
	}
	return !internalCommand(cmd) && cmd.Name() != "update"
}

// internalCommand: completion, the background services and the ssh proxy, which run
// for regent rather than for a person (their output isn't read by one).
func internalCommand(cmd *cobra.Command) bool {
	if cmd.Hidden || strings.HasPrefix(cmd.Name(), "__") {
		return true
	}
	switch cmd.Name() {
	case "serve", "ssh-proxy", "completion":
		return true
	}
	if f := cmd.Flags().Lookup("json"); f != nil && f.Value.String() == "true" {
		return true
	}
	return false
}

// updateCheck refreshes update.json once a day, in the background of this run; the
// returned wait gives it a moment to finish once the command is done, then says so when
// a newer regent is out (at most once a day).
func updateCheck(ctx context.Context, cmd *cobra.Command) (finish func()) {
	if !updateChecks(cmd) {
		return func() {}
	}
	n := loadNotice()
	done := make(chan struct{})
	if time.Since(n.Checked) > 24*time.Hour {
		go func() {
			defer close(done)
			if latest, err := latestRelease(context.WithoutCancel(ctx)); err == nil {
				n.Latest = latest
			}
			n.Checked = time.Now() // a failure waits a day too: no retry on every run offline
		}()
	} else {
		close(done)
	}
	return func() {
		select {
		case <-done:
		case <-time.After(500 * time.Millisecond):
			return // next time
		}
		if newer(n.Latest, version) && time.Since(n.Notified) > 24*time.Hour {
			t := ui.Stderr
			fmt.Fprintf(os.Stderr, "\n%s regent %s is out (you have %s): %s\n", t.Paint(ui.Info, t.G(ui.GArrow)), n.Latest, version, t.Paint(ui.Accent, "regent update"))
			n.Notified = time.Now()
		}
		n.save()
	}
}

// afterUpgrade runs once per version: it rewrites what an older regent wrote outside its
// binary, so an upgrade needs nothing else. Each step is quiet and best effort.
func afterUpgrade(cmd *cobra.Command) {
	if version == "dev" || internalCommand(cmd) {
		return
	}
	stamp := filepath.Join(store.StateRoot(), "version")
	if b, _ := os.ReadFile(stamp); strings.TrimSpace(string(b)) == version {
		return
	}
	if _, err := os.Stat(store.StateRoot()); err != nil {
		// Never used: nothing to bring up to date.
		_ = os.MkdirAll(store.StateRoot(), 0o700)
		_ = os.WriteFile(stamp, []byte(version+"\n"), 0o600)
		return
	}
	syncInstalled()
	_ = os.WriteFile(stamp, []byte(version+"\n"), 0o600)
}

// syncInstalled brings regent's files outside its binary up to this version: ssh
// entries, the launchd agents (restarted on the new binary), Rex's actions and the
// agents' skill files. Only what's already installed is touched.
func syncInstalled() {
	envs, _ := store.List()
	home, _ := os.UserHomeDir()
	agents := filepath.Join(home, "Library", "LaunchAgents")
	if _, err := os.Stat(filepath.Join(agents, "dev.regent.idle.plist")); err == nil {
		_ = ensureIdleService() // also rewrites the ssh entries
	} else {
		refreshSSH(envs)
	}
	if _, err := os.Stat(filepath.Join(agents, "dev.regent.ports.plist")); err == nil {
		_ = ensurePortsService()
	}
	if _, err := os.Stat(filepath.Join(agents, "dev.regent.egress.plist")); err == nil {
		_ = ensureProxyService()
	}
	if rexlua.Installed() {
		if self, err := selfPath(); err == nil && rexlua.WriteScript(self) == nil {
			_, _ = sys.Output(context.Background(), run.Command("rex", "config", "reload"))
		}
	}
	for _, t := range skill.Targets() {
		if t.Installed() && !t.Current() {
			_ = t.Install()
		}
	}
}

func (a *app) updateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "update",
		Short: "Update regent to the newest release",
		Long: "Update regent: with Homebrew, brew upgrade frkcn/tap/regent. regent then brings its\n" +
			"ssh entries, background services, Rex actions and agent skills up to date. Environments\n" +
			"keep running their image; regent ls shows which ones an older regent built\n" +
			"(regent reset NAME moves one to the new image).\n\n" +
			"regent looks for a new release once a day, in a terminal; REGENT_NO_UPDATE_CHECK=1\n" +
			"turns that off.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			self, err := selfPath()
			if err != nil {
				return err
			}
			latest, lerr := latestRelease(cmd.Context())
			if lerr == nil && !newer(latest, version) && version != "dev" {
				fmt.Printf("%s regent %s is the newest release\n", ui.Stdout.Paint(ui.Success, ui.Stdout.G(ui.GDone)), version)
				return nil
			}
			if !strings.Contains(self, "/Cellar/regent/") && !strings.Contains(self, "/opt/regent/") {
				fix := "git pull && make build, in your regent checkout"
				what := "This regent wasn't installed with Homebrew"
				if lerr == nil {
					what += fmt.Sprintf(" (%s is out)", latest)
				}
				return &ui.Problem{What: what, Fix: fix + "; or install the release: brew install frkcn/tap/regent"}
			}
			if err := runInteractive(cmd.Context(), "brew", "upgrade", "frkcn/tap/regent"); err != nil {
				return &ui.Problem{What: "brew upgrade failed", Why: err.Error(), Fix: "brew upgrade frkcn/tap/regent"}
			}
			// The new binary brings regent's files up to date the first time it runs.
			return runInteractive(cmd.Context(), self, "version")
		},
	}
}

// runInteractive runs a command on this terminal.
func runInteractive(ctx context.Context, name string, args ...string) error {
	c := exec.CommandContext(ctx, name, args...)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	return c.Run()
}
