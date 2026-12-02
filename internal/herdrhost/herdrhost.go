// Package herdrhost lists environments in herdr (herdr.dev), the terminal workspace manager
// for coding agents: each one is a saved SSH machine, so its workspaces and agents show in
// herdr's sidebar next to Local.
//
// herdr runs a server on each machine, from $HOME/.local/bin/herdr, and only adds a machine
// that has a matching version (it would ask in a terminal to install one). regent puts the
// same version as this Mac's there first: downloaded here and checked against herdr's
// release manifest, so it works for guarded environments too.
package herdrhost

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/frkcn/regent/internal/run"
	"github.com/frkcn/regent/internal/store"
)

// Integration implements env.Integration with the herdr and ssh CLIs.
type Integration struct {
	R        run.Runner
	CacheDir string // downloaded herdr binaries, by version
}

func (Integration) Noun() string { return "herdr machine" }

type machine struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Target string `json:"target"`
}

// Add implements env.Integration: herdr in the environment, then the saved machine.
func (h Integration) Add(ctx context.Context, e *store.Env, _ []string) error {
	alias := e.ContainerName() // regent's ssh host entry
	version, err := h.version(ctx)
	if err != nil {
		return err
	}
	if err := h.install(ctx, e, alias, version); err != nil {
		return err
	}
	ms, err := h.machines(ctx)
	if err != nil {
		return err
	}
	for _, m := range ms {
		if m.Target == alias {
			return nil
		}
	}
	_, err = h.R.Output(ctx, run.Command("herdr", "machine", "add", alias, "--label", e.Name))
	return err
}

// Remove implements env.Integration. The environment's own herdr goes with it.
func (h Integration) Remove(ctx context.Context, name string) error {
	ms, err := h.machines(ctx)
	if err != nil {
		return err
	}
	for _, m := range ms {
		if m.Target == "regent-"+name {
			if _, err := h.R.Output(ctx, run.Command("herdr", "machine", "remove", m.ID)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (h Integration) machines(ctx context.Context) ([]machine, error) {
	out, err := h.R.Output(ctx, run.Command("herdr", "machine", "list", "--json"))
	if err != nil {
		return nil, err
	}
	var ms []machine
	if err := json.Unmarshal([]byte(out), &ms); err != nil {
		return nil, fmt.Errorf("herdr machine list: %w", err)
	}
	return ms, nil
}

// version is this Mac's herdr version ("herdr 0.9.5" → "0.9.5").
func (h Integration) version(ctx context.Context) (string, error) {
	out, err := h.R.Output(ctx, run.Command("herdr", "--version"))
	if err != nil {
		return "", err
	}
	f := strings.Fields(out)
	if len(f) < 2 {
		return "", fmt.Errorf("herdr --version: unexpected %q", out)
	}
	return strings.TrimPrefix(f[1], "v"), nil
}

// install puts herdr version in the environment's ~/.local/bin, unless it's there.
func (h Integration) install(ctx context.Context, e *store.Env, alias, version string) error {
	if out, err := h.R.Output(ctx, run.Command("ssh", "-o", "BatchMode=yes", alias, "$HOME/.local/bin/herdr --version")); err == nil &&
		strings.Contains(out, version) {
		return nil
	}
	var bin string
	var err error
	if e.Backend == "tart" {
		bin, err = exec.LookPath("herdr") // a macOS guest runs this Mac's own binary
		if err == nil {
			bin, err = filepath.EvalSymlinks(bin)
		}
	} else {
		bin, err = h.download(ctx, version, "linux-"+arch())
	}
	if err != nil {
		return err
	}
	f, err := os.Open(bin)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = h.R.Output(ctx, run.Command("ssh", "-o", "BatchMode=yes", alias,
		"mkdir -p $HOME/.local/bin && cat > $HOME/.local/bin/herdr.new && chmod 0755 $HOME/.local/bin/herdr.new && mv $HOME/.local/bin/herdr.new $HOME/.local/bin/herdr").WithStdin(f))
	return err
}

func arch() string {
	if runtime.GOARCH == "amd64" {
		return "x86_64"
	}
	return "aarch64"
}

// download fetches herdr's release binary for target (once; it's cached) and checks it
// against the SHA-256 in herdr's release manifest.
func (h Integration) download(ctx context.Context, version, target string) (string, error) {
	path := filepath.Join(h.CacheDir, "herdr", version, "herdr-"+target)
	if _, err := os.Stat(path); err == nil {
		return path, nil
	}
	var manifest struct {
		Releases map[string]struct {
			Assets map[string]string `json:"assets"`
			SHA256 map[string]string `json:"sha256"`
		} `json:"releases"`
	}
	body, err := get(ctx, "https://herdr.dev/latest.json")
	if err != nil {
		return "", err
	}
	if err := json.Unmarshal(body, &manifest); err != nil {
		return "", fmt.Errorf("herdr release manifest: %w", err)
	}
	rel, ok := manifest.Releases[version]
	if !ok || rel.Assets[target] == "" || len(rel.SHA256[target]) != 64 {
		return "", fmt.Errorf("herdr's release manifest has no %s binary for %s; update herdr on this Mac (herdr update)", target, version)
	}
	bin, err := get(ctx, rel.Assets[target])
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(bin)
	if !strings.EqualFold(hex.EncodeToString(sum[:]), rel.SHA256[target]) {
		return "", errors.New("the downloaded herdr binary doesn't match herdr's checksum")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, bin, 0o755); err != nil {
		return "", err
	}
	return path, os.Rename(tmp, path)
}

func get(ctx context.Context, url string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	var b bytes.Buffer
	_, err = io.Copy(&b, resp.Body)
	return b.Bytes(), err
}
