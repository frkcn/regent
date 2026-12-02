// Package applecontainer implements vm.Backend with Apple's container CLI.
package applecontainer

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/frkcn/regent/internal/run"
	"github.com/frkcn/regent/internal/vm"
)

const bin = "container"

// Backend drives the container CLI through a Runner.
type Backend struct {
	R run.Runner
}

func (b Backend) out(ctx context.Context, args ...string) (string, error) {
	return b.R.Output(ctx, run.Command(bin, args...))
}

// Ready implements vm.Backend.
func (b Backend) Ready(ctx context.Context) bool {
	_, err := b.out(ctx, "system", "status")
	return err == nil
}

// ImageExists implements vm.Backend.
func (b Backend) ImageExists(ctx context.Context, ref string) bool {
	_, err := b.out(ctx, "image", "inspect", ref)
	return err == nil
}

// Build implements vm.Backend.
func (b Backend) Build(ctx context.Context, s vm.BuildSpec, line func(string)) error {
	args := []string{"build", "--progress", "plain", "-t", s.Tag}
	if s.DNS != "" {
		args = append(args, "--dns", s.DNS)
	}
	if s.NoCache {
		args = append(args, "--no-cache")
	}
	return b.R.Stream(ctx, run.Command(bin, append(args, s.Dir)...), line)
}

// RunArgs is the container command line for a RunSpec (exported for tests).
func RunArgs(s vm.RunSpec) []string {
	args := []string{"run", "-d", "--name", s.Name}
	if s.DNS != "" {
		args = append(args, "--dns", s.DNS)
	}
	network := "default"
	if s.Network != "" {
		network = s.Network
	}
	if s.MTU > 0 {
		network = fmt.Sprintf("%s,mtu=%d", network, s.MTU)
	}
	args = append(args, "--network", network)
	if s.CPUs > 0 {
		args = append(args, "-c", fmt.Sprint(s.CPUs))
	}
	if s.Memory != "" {
		args = append(args, "-m", s.Memory)
	}
	for _, k := range sortedKeys(s.Env) {
		args = append(args, "-e", k+"="+s.Env[k])
	}
	for _, k := range sortedKeys(s.Labels) {
		args = append(args, "-l", k+"="+s.Labels[k])
	}
	for _, v := range s.Volumes {
		args = append(args, "-v", v)
	}
	return append(args, s.Image)
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// Run implements vm.Backend.
func (b Backend) Run(ctx context.Context, s vm.RunSpec) error {
	_, err := b.out(ctx, RunArgs(s)...)
	return err
}

// Start implements vm.Backend.
func (b Backend) Start(ctx context.Context, name string) error {
	_, err := b.out(ctx, "start", name)
	return err
}

// Stop implements vm.Backend.
func (b Backend) Stop(ctx context.Context, name string) error {
	_, err := b.out(ctx, "stop", name)
	return err
}

// Delete implements vm.Backend.
func (b Backend) Delete(ctx context.Context, name string) error {
	_, err := b.out(ctx, "delete", "--force", name)
	return err
}

type inspectJSON struct {
	Status struct {
		State    string `json:"state"`
		Networks []struct {
			IPv4Address string `json:"ipv4Address"`
		} `json:"networks"`
	} `json:"status"`
}

// ParseInspect reads container inspect output (exported for tests).
func ParseInspect(out string) (vm.Info, error) {
	var res []inspectJSON
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		return vm.Info{}, fmt.Errorf("parse container inspect: %w", err)
	}
	if len(res) == 0 {
		return vm.Info{}, fmt.Errorf("parse container inspect: empty result")
	}
	info := vm.Info{State: res[0].Status.State}
	if n := res[0].Status.Networks; len(n) > 0 {
		info.IP, _, _ = strings.Cut(n[0].IPv4Address, "/")
	}
	return info, nil
}

// Inspect implements vm.Backend.
func (b Backend) Inspect(ctx context.Context, name string) (vm.Info, bool, error) {
	out, err := b.out(ctx, "inspect", name)
	if err != nil {
		// The CLI fails for an unknown name, and when its services are down: only the
		// first is "not found".
		if !b.Ready(ctx) {
			return vm.Info{}, false, fmt.Errorf("container services aren't running: %w", err)
		}
		return vm.Info{}, false, nil
	}
	info, err := ParseInspect(out)
	return info, err == nil, err
}

// CreateVolume implements vm.Backend. Volumes are sparse ext4 images, so their nominal
// size costs nothing until used.
func (b Backend) CreateVolume(ctx context.Context, name string) error {
	_, err := b.out(ctx, "volume", "create", "--label", "dev.regent=home", name)
	return err
}

// VolumeExists implements vm.Backend.
func (b Backend) VolumeExists(ctx context.Context, name string) bool {
	_, err := b.out(ctx, "volume", "inspect", name)
	return err == nil
}

// DeleteVolume implements vm.Backend.
func (b Backend) DeleteVolume(ctx context.Context, name string) error {
	_, err := b.out(ctx, "volume", "delete", name)
	return err
}

// Exec implements vm.Backend. The process runs as user with HOME set to their home.
func (b Backend) Exec(ctx context.Context, name, user string, stdin io.Reader, argv ...string) (string, error) {
	args := []string{"exec"}
	if stdin != nil {
		args = append(args, "-i")
	}
	if user != "" {
		args = append(args, "-u", user)
		if user != "root" {
			args = append(args, "-w", "/home/"+user)
		}
	}
	args = append(args, name)
	args = append(args, argv...)
	return b.R.Output(ctx, run.Command(bin, args...).WithStdin(stdin))
}

// Commit saves a container's filesystem as image ref.
func (b Backend) Commit(ctx context.Context, name, ref string) error {
	_, err := b.out(ctx, "commit", name, ref)
	return err
}

// DeleteImage removes an image.
func (b Backend) DeleteImage(ctx context.Context, ref string) error {
	_, err := b.out(ctx, "image", "delete", ref)
	return err
}

// VolumePath is the disk image file behind a volume.
func (b Backend) VolumePath(ctx context.Context, name string) (string, error) {
	out, err := b.out(ctx, "volume", "inspect", name)
	if err != nil {
		return "", err
	}
	var v []struct {
		Configuration struct {
			Source string `json:"source"`
		} `json:"configuration"`
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil || len(v) == 0 || v[0].Configuration.Source == "" {
		return "", fmt.Errorf("volume %s: no disk image path", name)
	}
	return v[0].Configuration.Source, nil
}

// RegentImages lists the images regent built or committed (regent/...).
func (b Backend) RegentImages(ctx context.Context) ([]string, error) {
	out, err := b.out(ctx, "image", "ls")
	if err != nil {
		return nil, err
	}
	var refs []string
	for _, l := range strings.Split(out, "\n")[1:] {
		f := strings.Fields(l)
		if len(f) >= 2 && (strings.HasPrefix(f[0], "regent/") || strings.HasPrefix(f[0], "docker.io/regent/")) {
			refs = append(refs, strings.TrimPrefix(f[0], "docker.io/")+":"+f[1])
		}
	}
	return refs, nil
}
