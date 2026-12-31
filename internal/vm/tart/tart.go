// Package tart implements vm.Backend for macOS guests with Tart (github.com/openai/tart).
//
// Images are local Tart VMs: Build clones the profile's base image (an OCI image such as
// ghcr.io/cirruslabs/macos-golden-gate-base), boots it, runs the profile's provisioning
// and add-on scripts in it with the guest agent (tart exec) and keeps the result under
// the image name. Run clones that image per environment (an APFS copy-on-write clone) and
// starts it in the background. A guest's boot script (installed by provisioning) takes the
// place of the Linux entrypoint: it gets the ssh key, the tailnet name and the shared
// items each time the machine starts.
package tart

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/frkcn/regent/internal/vm"
)

// MaxRunning is how many macOS VMs Apple's Virtualization framework runs at once on a Mac
// (and what the macOS licence allows).
const MaxRunning = 2

// guestPath is the PATH commands run with in the guest.
const guestPath = "/opt/regent/bin:/opt/regent/npm/bin:/usr/local/bin:/opt/homebrew/bin:/usr/bin:/bin:/usr/sbin:/sbin"

// Backend drives the tart CLI. StateDir keeps each machine's run settings (shared folders
// and boot environment), which tart itself doesn't store.
type Backend struct {
	StateDir string
	Bin      string // tart; default "tart"
}

func (b Backend) bin() string {
	if b.Bin != "" {
		return b.Bin
	}
	return "tart"
}

func (b Backend) tart(ctx context.Context, args ...string) (string, error) {
	var out, errb bytes.Buffer
	c := exec.CommandContext(ctx, b.bin(), args...)
	c.Stdout, c.Stderr = &out, &errb
	if err := c.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = strings.TrimSpace(out.String())
		}
		return out.String(), fmt.Errorf("tart %s: %w: %s", args[0], err, msg)
	}
	return out.String(), nil
}

// Ready reports whether tart is installed.
func (b Backend) Ready(ctx context.Context) bool {
	_, err := exec.LookPath(b.bin())
	return err == nil
}

// VM is one entry of tart list --format json.
type VM struct {
	Name    string `json:"Name"`
	Source  string `json:"Source"`
	State   string `json:"State"`
	Running bool   `json:"Running"`
	Disk    int    `json:"Disk"`
	Size    int    `json:"Size"`
}

// List returns tart's VMs and images.
func (b Backend) List(ctx context.Context) ([]VM, error) {
	out, err := b.tart(ctx, "list", "--format", "json")
	if err != nil {
		return nil, err
	}
	return ParseList(out)
}

// ParseList reads tart list --format json.
func ParseList(out string) ([]VM, error) {
	var vms []VM
	if err := json.Unmarshal([]byte(out), &vms); err != nil {
		return nil, fmt.Errorf("parse tart list: %w", err)
	}
	for i := range vms {
		if vms[i].State == "" && vms[i].Running {
			vms[i].State = "running"
		}
		vms[i].Running = vms[i].Running || vms[i].State == "running"
	}
	return vms, nil
}

// Running counts the macOS VMs running now (every tart VM counts towards Apple's limit,
// regent's or not).
func (b Backend) Running(ctx context.Context) (int, error) {
	vms, err := b.List(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, v := range vms {
		if v.Source == "local" && v.Running {
			n++
		}
	}
	return n, nil
}

func (b Backend) find(ctx context.Context, name string) (VM, bool) {
	vms, err := b.List(ctx)
	if err != nil {
		return VM{}, false
	}
	for _, v := range vms {
		if v.Name == name {
			return v, true
		}
	}
	return VM{}, false
}

// ImageExists reports whether a local image (a stopped VM regent built) exists.
func (b Backend) ImageExists(ctx context.Context, ref string) bool {
	_, ok := b.find(ctx, ref)
	return ok
}

// Build makes the image s.Tag from s.From: clone, boot, provision, stop, rename.
func (b Backend) Build(ctx context.Context, s vm.BuildSpec, line func(string)) error {
	if s.From == "" {
		return errors.New("tart build: no base image")
	}
	tmp := s.Tag + "-building"
	say := func(f string, a ...any) { line(fmt.Sprintf(f, a...)) }
	_ = b.Delete(ctx, tmp)
	say("clone %s", s.From)
	if _, err := b.tart(ctx, "clone", s.From, tmp); err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			_ = b.Delete(context.Background(), tmp)
		}
	}()
	say("boot %s", tmp)
	if err := b.launch(ctx, tmp, nil); err != nil {
		return err
	}
	if err := b.waitAgent(ctx, tmp, 5*time.Minute); err != nil {
		return err
	}
	if s.DNS != "" {
		if err := b.setDNS(ctx, tmp, s.DNS); err != nil {
			return err
		}
	}
	// The build context goes in as a tar, then provision.sh and each add-on run in order.
	var tarball bytes.Buffer
	tc := exec.CommandContext(ctx, "tar", "-C", s.Dir, "-cf", "-", ".")
	tc.Stdout = &tarball
	if err := tc.Run(); err != nil {
		return fmt.Errorf("pack build context: %w", err)
	}
	if _, err := b.Exec(ctx, tmp, "", &tarball, "/bin/sh", "-c", "rm -rf /tmp/regent-build && mkdir -p /tmp/regent-build && tar -xf - -C /tmp/regent-build"); err != nil {
		return err
	}
	if s.Files != nil {
		for guestDir, hostPath := range s.Files {
			say("copy %s", filepath.Base(hostPath))
			if err := b.CopyIn(ctx, tmp, hostPath, guestDir); err != nil {
				return err
			}
		}
	}
	steps := []string{"provision.sh"}
	if list, err := os.ReadFile(filepath.Join(s.Dir, "features.list")); err == nil {
		for _, id := range strings.Fields(string(list)) {
			steps = append(steps, "features/"+id+".sh")
		}
	}
	for _, step := range steps {
		say("#step %s", step)
		if err := b.stream(ctx, tmp, line, "/bin/bash", "-l", "/tmp/regent-build/"+step); err != nil {
			return fmt.Errorf("%s: %w", step, err)
		}
	}
	say("stop %s", tmp)
	if err := b.Stop(ctx, tmp); err != nil {
		return err
	}
	if _, err := b.tart(ctx, "rename", tmp, s.Tag); err != nil {
		return err
	}
	ok = true
	return nil
}

// CopyIn copies a host file or directory into dir in the guest (as a tar).
func (b Backend) CopyIn(ctx context.Context, name, hostPath, dir string) error {
	var tarball bytes.Buffer
	tc := exec.CommandContext(ctx, "tar", "-C", filepath.Dir(hostPath), "-cf", "-", filepath.Base(hostPath))
	tc.Stdout = &tarball
	if err := tc.Run(); err != nil {
		return fmt.Errorf("pack %s: %w", hostPath, err)
	}
	_, err := b.Exec(ctx, name, "", &tarball, "/bin/sh", "-c", "sudo mkdir -p "+quote(dir)+" && sudo tar -xf - -C "+quote(dir))
	return err
}

// stream runs argv in the guest, passing each output line to line.
func (b Backend) stream(ctx context.Context, name string, line func(string), argv ...string) error {
	c := exec.CommandContext(ctx, b.bin(), append([]string{"exec", name, "/usr/bin/env", "PATH=" + guestPath}, argv...)...)
	pr, pw := io.Pipe()
	c.Stdout, c.Stderr = pw, pw
	if err := c.Start(); err != nil {
		return err
	}
	done := make(chan struct{})
	go func() {
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			line(sc.Text())
		}
		close(done)
	}()
	err := c.Wait()
	pw.Close()
	<-done
	return err
}

// runSpec is what a machine needs at every start; tart doesn't keep it.
type runSpec struct {
	Env  map[string]string `json:"env"`
	Dirs []string          `json:"dirs"` // tart run --dir values
	// DNS is the guest's DNS server, "" for DHCP's; nil (machines from before regent kept
	// it) leaves the guest's setting alone.
	DNS *string `json:"dns,omitempty"`
}

func (b Backend) specPath(name string) string { return filepath.Join(b.StateDir, name+".json") }

// Run creates and starts a machine: clone the image, size it, start it, run its boot script.
func (b Backend) Run(ctx context.Context, s vm.RunSpec) error {
	if _, err := b.tart(ctx, "clone", s.Image, s.Name); err != nil {
		return err
	}
	args := []string{"set", s.Name, "--display", "1440x900"}
	if s.CPUs > 0 {
		args = append(args, "--cpu", strconv.Itoa(s.CPUs))
	}
	if mb := megabytes(s.Memory); mb > 0 {
		args = append(args, "--memory", strconv.Itoa(mb))
	}
	if len(args) > 2 {
		if _, err := b.tart(ctx, args...); err != nil {
			return err
		}
	}
	spec := runSpec{Env: s.Env, Dirs: Dirs(s.Volumes), DNS: &s.DNS}
	if err := os.MkdirAll(b.StateDir, 0o700); err != nil {
		return err
	}
	data, _ := json.MarshalIndent(spec, "", "  ")
	if err := os.WriteFile(b.specPath(s.Name), data, 0o600); err != nil {
		return err
	}
	return b.Start(ctx, s.Name)
}

// Dirs turns "host:/regent-shared/ID[:ro]" volume specs into tart run --dir values
// ("ID:host[:ro]"); the guest sees them in /Volumes/My Shared Files/ID.
func Dirs(volumes []string) []string {
	var out []string
	for _, v := range volumes {
		parts := strings.Split(v, ":")
		if len(parts) < 2 {
			continue
		}
		tag := filepath.Base(parts[1])
		d := tag + ":" + parts[0]
		if len(parts) > 2 && parts[2] == "ro" {
			d += ":ro"
		}
		out = append(out, d)
	}
	sort.Strings(out)
	return out
}

// Start boots a machine in the background and runs its boot script.
func (b Backend) Start(ctx context.Context, name string) error {
	var spec runSpec
	if data, err := os.ReadFile(b.specPath(name)); err == nil {
		_ = json.Unmarshal(data, &spec)
	}
	if err := b.launch(ctx, name, spec.Dirs); err != nil {
		return err
	}
	if err := b.waitAgent(ctx, name, 3*time.Minute); err != nil {
		return err
	}
	if spec.DNS != nil {
		if err := b.setDNS(ctx, name, *spec.DNS); err != nil {
			return err
		}
	}
	stdin, argv := bootCommand(spec.Env, "/usr/local/libexec/regent-boot")
	_, err := b.Exec(ctx, name, "", bytes.NewReader(stdin), argv...)
	return err
}

// bootCommand runs script with env. The variables go on stdin (NAME=value, each ended by
// a NUL byte), not in arguments, where ps on the Mac would show the desktop token.
func bootCommand(env map[string]string, script string) (stdin []byte, argv []string) {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b bytes.Buffer
	for _, k := range keys {
		b.WriteString(k + "=" + env[k])
		b.WriteByte(0)
	}
	const read = `while IFS= read -r -d '' kv; do export "$kv"; done; exec /bin/bash "$1" </dev/null`
	return b.Bytes(), []string{"/bin/bash", "-c", read, "regent-boot", script}
}

// launch starts tart run in its own session, so it outlives regent; its output goes to a
// log next to the machine's settings.
func (b Backend) launch(ctx context.Context, name string, dirs []string) error {
	if v, ok := b.find(ctx, name); ok && v.Running {
		return nil
	}
	if err := os.MkdirAll(b.StateDir, 0o700); err != nil {
		return err
	}
	logf, err := os.OpenFile(filepath.Join(b.StateDir, name+".log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer logf.Close()
	args := []string{"run", name, "--no-graphics", "--no-audio", "--no-clipboard"}
	for _, d := range dirs {
		args = append(args, "--dir", d)
	}
	c := exec.Command(b.bin(), args...)
	c.Stdout, c.Stderr = logf, logf
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		return err
	}
	exited := make(chan error, 1)
	go func() { exited <- c.Wait() }()
	// tart run fails fast on a bad VM or Apple's limit of running macOS VMs.
	select {
	case err := <-exited:
		tail, _ := os.ReadFile(filepath.Join(b.StateDir, name+".log"))
		return fmt.Errorf("tart run %s exited: %v: %s", name, err, lastLines(string(tail), 3))
	case <-time.After(3 * time.Second):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// waitAgent waits until the guest agent answers (tart exec works).
func (b Backend) waitAgent(ctx context.Context, name string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		c := exec.CommandContext(ctx, b.bin(), "exec", name, "/usr/bin/true")
		if c.Run() == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s: the guest agent didn't answer after %s", name, timeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// Stop shuts a machine down.
func (b Backend) Stop(ctx context.Context, name string) error {
	if v, ok := b.find(ctx, name); ok && !v.Running {
		return nil
	}
	// Flush the guest's disk first: if the guest doesn't shut down in time, tart stop
	// switches it off, and writes still in memory would be lost (a snapshot without them).
	_, _ = b.Exec(ctx, name, "", nil, "/bin/sync")
	_, err := b.tart(ctx, "stop", name, "--timeout", "30")
	return err
}

// Delete removes a machine (stopping it first) and its settings.
func (b Backend) Delete(ctx context.Context, name string) error {
	if _, ok := b.find(ctx, name); !ok {
		return nil
	}
	_ = b.Stop(ctx, name)
	if _, err := b.tart(ctx, "delete", name); err != nil {
		return err
	}
	_ = os.Remove(b.specPath(name))
	return nil
}

// Inspect returns a machine's state and IP.
func (b Backend) Inspect(ctx context.Context, name string) (vm.Info, bool, error) {
	// tart get, not tart list: list also sizes every cached OCI image (2 s with two of them).
	out, err := b.tart(ctx, "get", name, "--format", "json")
	if err != nil {
		// tart fails for an unknown name, and when it can't run at all: tell them apart
		// by listing.
		vms, lerr := b.List(ctx)
		if lerr != nil {
			return vm.Info{}, false, fmt.Errorf("tart: %w", lerr)
		}
		for _, v := range vms {
			if v.Name == name {
				return vm.Info{}, false, err // it exists, but tart get failed
			}
		}
		return vm.Info{}, false, nil
	}
	var v struct{ Running bool }
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		return vm.Info{}, false, err
	}
	info := vm.Info{State: "stopped"}
	if v.Running {
		info.State = "running"
		if out, err := b.tart(ctx, "ip", name, "--wait", "1"); err == nil {
			info.IP = strings.TrimSpace(out)
		}
	}
	return info, true, nil
}

// macOS environments have no separate home volume (yet): their home is in the machine.
func (b Backend) CreateVolume(ctx context.Context, name string) error {
	return errors.New("macOS environments have no separate home volume")
}
func (b Backend) VolumeExists(ctx context.Context, name string) bool  { return false }
func (b Backend) DeleteVolume(ctx context.Context, name string) error { return nil }

// Exec runs argv in the guest as its auto-login user (the guest agent's user), in that
// user's home, with regent's PATH. user is ignored.
func (b Backend) Exec(ctx context.Context, name, user string, stdin io.Reader, argv ...string) (string, error) {
	args := []string{"exec"}
	if stdin != nil {
		args = append(args, "-i")
	}
	args = append(args, name, "/usr/bin/env", "PATH="+guestPath, "/bin/sh", "-c", `cd "$HOME" 2>/dev/null; exec "$@"`, "sh")
	args = append(args, argv...)
	var out, errb bytes.Buffer
	c := exec.CommandContext(ctx, b.bin(), args...)
	c.Stdin, c.Stdout, c.Stderr = stdin, &out, &errb
	if err := c.Run(); err != nil {
		return out.String(), fmt.Errorf("%s: %w: %s", strings.Join(argv, " "), err, strings.TrimSpace(errb.String()))
	}
	return out.String(), nil
}

// setDNSScript points every network service of the guest at the DNS server $1 ("empty":
// back to DHCP's). The first line networksetup lists is a note, and * marks a disabled one.
const setDNSScript = `networksetup -listallnetworkservices | {
  read -r _; n=0
  while IFS= read -r s || [ -n "$s" ]; do
    sudo networksetup -setdnsservers "${s#\*}" "$1" </dev/null >&2 || exit 1
    n=$((n + 1))
  done
  [ "$n" -gt 0 ] || { echo "the guest has no network service" >&2; exit 1; }
}`

// setDNS makes a running machine use the DNS server dns; "" is the one DHCP gives it: the
// Mac's address on the VM network, which doesn't always answer: when something on the Mac
// holds port 53, for one. macOS keeps the setting, also in clones of the machine.
func (b Backend) setDNS(ctx context.Context, name, dns string) error {
	if dns == "" {
		dns = "empty" // networksetup's word for none
	}
	// On stdin, so an error (a mistyped address) shows the command and not the script.
	if _, err := b.Exec(ctx, name, "", strings.NewReader(setDNSScript), "/bin/sh", "-s", dns); err != nil {
		return fmt.Errorf("set the guest's DNS server: %w", err)
	}
	return nil
}

func megabytes(s string) int {
	s = strings.TrimSpace(strings.ToUpper(s))
	mult := 1
	switch {
	case strings.HasSuffix(s, "G"):
		mult, s = 1024, strings.TrimSuffix(s, "G")
	case strings.HasSuffix(s, "M"):
		s = strings.TrimSuffix(s, "M")
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0
	}
	return n * mult
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " / ")
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// Commit saves a stopped machine as image ref (an APFS clone of the whole VM).
func (b Backend) Commit(ctx context.Context, name, ref string) error {
	_, err := b.tart(ctx, "clone", name, ref)
	return err
}

// DeleteImage removes an image (a stopped VM).
func (b Backend) DeleteImage(ctx context.Context, ref string) error { return b.Delete(ctx, ref) }

// RegentImages lists regent's images: built ones (regent-<profile>-<hash>) and snapshots
// (regent-snap_ENV_SNAP; before 0.1.0 regent-snap-ENV-SNAP), not machines. A machine can
// match the older form too (environment snap-x is regent-snap-x): env.ImageInUse keeps it.
func (b Backend) RegentImages(ctx context.Context) ([]string, error) {
	vms, err := b.List(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, v := range vms {
		if v.Source == "local" && !v.Running && imageName.MatchString(v.Name) {
			out = append(out, v.Name)
		}
		// A build that was killed (terminal closed, crash) leaves its VM, often running:
		// env.Prune deletes it once no build of that image holds its lock.
		if v.Source == "local" && buildingName.MatchString(v.Name) {
			out = append(out, v.Name)
		}
	}
	return out, nil
}

var buildingName = regexp.MustCompile(`^regent-(linux|macos|xcode)-[0-9a-f]{12}(-r[0-9]{12})?-building$`)

var imageName = regexp.MustCompile(`^regent-(linux|macos|xcode)-[0-9a-f]{12}(-r[0-9]{12})?$|^regent-snap[-_]`)
