// Package fake is an in-memory vm.Backend for tests.
package fake

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/frkcn/regent/internal/vm"
)

// Backend keeps machines in memory. Exec is answered by ExecFunc.
type Backend struct {
	mu       sync.Mutex
	Machines map[string]*Machine
	Images   map[string]bool
	Volumes  map[string]bool
	NotReady bool
	// Fail makes the named operation ("run", "start", "build", ...) return an error.
	Fail map[string]error
	// ExecFunc answers Exec; nil returns "".
	ExecFunc func(name, user, stdin string, argv []string) (string, error)
	Builds   []vm.BuildSpec
	// VolumeDir, when set, holds a file per volume, for VolumePath.
	VolumeDir string
	nextIP    int
}

// Machine is a fake machine.
type Machine struct {
	Spec  vm.RunSpec
	State string
	IP    string
}

// New returns an empty backend.
func New() *Backend {
	return &Backend{Machines: map[string]*Machine{}, Images: map[string]bool{}, Volumes: map[string]bool{}, Fail: map[string]error{}}
}

func (b *Backend) fail(op string) error { return b.Fail[op] }

func (b *Backend) Ready(context.Context) bool { return !b.NotReady }

func (b *Backend) ImageExists(_ context.Context, ref string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Images[ref]
}

func (b *Backend) Build(_ context.Context, s vm.BuildSpec, line func(string)) error {
	if err := b.fail("build"); err != nil {
		return err
	}
	b.mu.Lock()
	b.Builds = append(b.Builds, s)
	b.Images[s.Tag] = true
	b.mu.Unlock()
	line("#1 [internal] load build definition from Dockerfile")
	line("#1 DONE 0.0s")
	return nil
}

func (b *Backend) Run(_ context.Context, s vm.RunSpec) error {
	if err := b.fail("run"); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.Machines[s.Name]; ok {
		return fmt.Errorf("fake: %s exists", s.Name)
	}
	b.nextIP++
	b.Machines[s.Name] = &Machine{Spec: s, State: "running", IP: fmt.Sprintf("192.168.64.%d", b.nextIP+1)}
	return nil
}

func (b *Backend) set(name, state string, op string) error {
	if err := b.fail(op); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	m, ok := b.Machines[name]
	if !ok {
		return fmt.Errorf("fake: no machine %s", name)
	}
	m.State = state
	return nil
}

func (b *Backend) Start(_ context.Context, name string) error { return b.set(name, "running", "start") }
func (b *Backend) Stop(_ context.Context, name string) error  { return b.set(name, "stopped", "stop") }

func (b *Backend) Delete(_ context.Context, name string) error {
	if err := b.fail("delete"); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.Machines, name)
	return nil
}

func (b *Backend) Inspect(_ context.Context, name string) (vm.Info, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	m, ok := b.Machines[name]
	if !ok {
		return vm.Info{}, false, nil
	}
	info := vm.Info{State: m.State}
	if m.State == "running" {
		info.IP = m.IP
	}
	return info, true, nil
}

func (b *Backend) Exec(ctx context.Context, name, user string, stdin io.Reader, argv ...string) (string, error) {
	if err := b.fail("exec"); err != nil {
		return "", err
	}
	b.mu.Lock()
	m, ok := b.Machines[name]
	b.mu.Unlock()
	if !ok || m.State != "running" {
		return "", fmt.Errorf("fake: %s not running", name)
	}
	in := ""
	if stdin != nil {
		bs, _ := io.ReadAll(stdin)
		in = string(bs)
	}
	if b.ExecFunc == nil {
		return "", nil
	}
	// As a real exec, it ends when ctx does, even if ExecFunc never returns.
	type result struct {
		out string
		err error
	}
	done := make(chan result, 1)
	go func() {
		out, err := b.ExecFunc(name, user, in, argv)
		done <- result{out, err}
	}()
	select {
	case r := <-done:
		return r.out, r.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// Line joins argv for matching in ExecFunc.
func Line(argv []string) string { return strings.Join(argv, " ") }

func (b *Backend) CreateVolume(_ context.Context, name string) error {
	if err := b.fail("volume"); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.Volumes[name] {
		return fmt.Errorf("fake: volume %s exists", name)
	}
	b.Volumes[name] = true
	return nil
}

func (b *Backend) VolumeExists(_ context.Context, name string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Volumes[name]
}

func (b *Backend) DeleteVolume(_ context.Context, name string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, m := range b.Machines {
		for _, v := range m.Spec.Volumes {
			if strings.HasPrefix(v, name+":") {
				return fmt.Errorf("fake: volume %s in use", name)
			}
		}
	}
	delete(b.Volumes, name)
	return nil
}

// Commit saves a machine as image ref.
func (b *Backend) Commit(_ context.Context, machine, ref string) error {
	if err := b.fail("commit"); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.Machines[machine]; !ok {
		return fmt.Errorf("fake: no machine %s", machine)
	}
	b.Images[ref] = true
	return nil
}

// DeleteImage removes an image.
func (b *Backend) DeleteImage(_ context.Context, ref string) error {
	if err := b.fail("deleteimage"); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.Images, ref)
	return nil
}

// RegentImages lists the images, sorted.
func (b *Backend) RegentImages(context.Context) ([]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []string
	for ref := range b.Images {
		out = append(out, ref)
	}
	sort.Strings(out)
	return out, nil
}

// VolumePath returns a file standing in for volume name's disk image (VolumeDir must be
// set).
func (b *Backend) VolumePath(_ context.Context, name string) (string, error) {
	if b.VolumeDir == "" {
		return "", fmt.Errorf("fake: no VolumeDir")
	}
	p := filepath.Join(b.VolumeDir, name+".img")
	if _, err := os.Stat(p); err != nil {
		if err := os.MkdirAll(b.VolumeDir, 0o700); err != nil {
			return "", err
		}
		if err := os.WriteFile(p, []byte(name), 0o600); err != nil {
			return "", err
		}
	}
	return p, nil
}
