package env

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/frkcn/regent/internal/progress"
	"github.com/frkcn/regent/internal/share"
	"github.com/frkcn/regent/internal/store"
	"github.com/frkcn/regent/internal/tailnet"
	"github.com/frkcn/regent/internal/vm"
	"github.com/frkcn/regent/internal/vm/fake"
)

// rig is a regent with every collaborator faked.
type rig struct {
	vm        *fake.Backend
	rex       *fakeRex
	ssh       *fakeSSH
	key       KeySource
	enrolled  map[string]bool
	pending   bool // the HTTPS certificate isn't issued yet
	enrollIn  string
	enrollErr error
	deps      Deps
}

func newRig(t *testing.T) *rig {
	t.Setenv("XDG_DATA_HOME", t.TempDir()) // never the real shared store
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	r := &rig{vm: fake.New(), rex: &fakeRex{}, ssh: &fakeSSH{}, enrolled: map[string]bool{}}
	r.vm.ExecFunc = r.exec
	r.vm.VolumeDir = filepath.Join(dir, "volumes")
	r.deps = Deps{
		VM: r.vm, Hosts: []Integration{r.rex}, SSH: r.ssh, CacheDir: filepath.Join(dir, "cache"),
		FindKey: func(context.Context) (KeySource, bool) { return r.key, r.key != nil },
	}
	return r
}

// exec plays the guest: the Rex server, the enrollment marker and agent versions.
func (r *rig) exec(name, user, stdin string, argv []string) (string, error) {
	line := fake.Line(argv)
	switch {
	case line == "rex server status --json":
		if !r.enrolled[name] {
			return "{}", nil
		}
		https := "available"
		if r.pending {
			https = "pending"
		}
		return `{"tailscale":{"state":"running","dns_name":"` + name + `.tail1234.ts.net","https":{"state":"` + https + `"}}}`, nil
	case strings.HasPrefix(line, "test -f"):
		if r.enrolled[name] {
			return "", nil
		}
		return "", errors.New("exit status 1")
	case strings.HasPrefix(line, "rex server tailscale on"):
		r.enrollIn = stdin
		if r.enrollErr != nil {
			return "", r.enrollErr
		}
		r.enrolled[name] = true
		return "{}", nil
	case strings.HasPrefix(line, "sh -c mkdir"), line == "rex server tailscale logout", strings.HasPrefix(line, "pkill"):
		return "", nil
	case strings.Contains(line, "bash -lc"):
		var out []string
		for _, id := range []string{"claude-code", "codex"} {
			if strings.Contains(line, "'"+id+"'") {
				out = append(out, id+"\t0\t"+id+" 1.0.0")
			}
		}
		return strings.Join(out, "\n"), nil
	}
	return "", errors.New("unexpected exec: " + line)
}

type fakeRex struct {
	mu      sync.Mutex
	hosts   map[string][]string
	removed []string
}

func (f *fakeRex) Noun() string { return "Rex host" }

func (f *fakeRex) Add(_ context.Context, e *store.Env, eps []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.hosts == nil {
		f.hosts = map[string][]string{}
	}
	f.hosts[e.Name] = eps
	return nil
}

func (f *fakeRex) Remove(_ context.Context, label string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.hosts, label)
	f.removed = append(f.removed, label)
	return nil
}

type fakeSSH struct {
	mu      sync.Mutex
	ips     map[string]string
	removed []string
	forgot  []string
	notUp   bool
}

func (f *fakeSSH) EnsureInclude() (bool, error) { return false, nil }
func (f *fakeSSH) Write(e *store.Env, ip string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ips == nil {
		f.ips = map[string]string{}
	}
	f.ips[e.Name] = ip
	return nil
}
func (f *fakeSSH) Remove(name string) error { f.removed = append(f.removed, name); return nil }
func (f *fakeSSH) ForgetHostKey(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.forgot = append(f.forgot, name)
}
func (f *fakeSSH) Keygen(context.Context, string) (string, error) {
	return "ssh-ed25519 AAAA test", nil
}
func (f *fakeSSH) WaitReady(context.Context, string, time.Duration) error {
	if f.notUp {
		return errors.New("ssh: connection refused")
	}
	return nil
}

type keyText string

func (k keyText) String() string { return "test" }
func (k keyText) Open(context.Context) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(string(k))), nil
}

func opts(name string) CreateOptions {
	return CreateOptions{Name: name, Profile: "linux", CPUs: 2, Memory: "4G", Agents: []string{}}
}

func TestCreateWithoutTailscale(t *testing.T) {
	r := newRig(t)
	rec := &progress.Recorder{}
	_, err := Create(context.Background(), r.deps, opts("dev"), rec)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := r.rex.hosts["dev"], []string{"ssh://regent-dev"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Rex host endpoints = %v, want %v", got, want)
	}
	if r.ssh.ips["dev"] == "" {
		t.Error("ssh entry not written")
	}
	if len(r.vm.Builds) != 1 {
		t.Errorf("builds = %d, want 1", len(r.vm.Builds))
	}
	if _, err := store.Load("dev"); err != nil {
		t.Errorf("not saved: %v", err)
	}
	for _, want := range []string{"done Start regent-dev", "done Connect over ssh", "done Register Rex host: dev"} {
		if !strings.Contains(rec.String(), want) {
			t.Errorf("events missing %q:\n%s", want, rec)
		}
	}
	if strings.Contains(rec.String(), "Join tailnet") {
		t.Error("tailnet step shown without Tailscale")
	}

	// Same selection again: the image is reused.
	if _, err := Create(context.Background(), r.deps, opts("two"), progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	if len(r.vm.Builds) != 1 {
		t.Errorf("image rebuilt for an identical selection")
	}
}

func TestCreateWithTailscale(t *testing.T) {
	r := newRig(t)
	r.key = keyText("tskey-auth-secret")
	o := opts("dev")
	o.Tailscale = true
	o.Agents = []string{"claude-code", "codex"}
	res, err := Create(context.Background(), r.deps, o, progress.Nop{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"https://regent-dev.tail1234.ts.net", "ssh://regent-dev"}
	if got := r.rex.hosts["dev"]; !reflect.DeepEqual(got, want) {
		t.Errorf("endpoints = %v, want tailnet first then ssh: %v", got, want)
	}
	if r.enrollIn != "tskey-auth-secret" {
		t.Errorf("auth key must arrive on stdin, got %q", r.enrollIn)
	}
	for _, c := range r.vm.Machines["regent-dev"].Spec.Env {
		if strings.Contains(c, "tskey") {
			t.Error("auth key leaked into the machine environment")
		}
	}
	e, _ := store.Load("dev")
	if e.TailnetURL != want[0] {
		t.Errorf("TailnetURL = %q", e.TailnetURL)
	}
	if len(res.Versions) != 2 || !res.Versions[0].OK {
		t.Errorf("versions = %+v", res.Versions)
	}
}

func TestCreateFailsEarly(t *testing.T) {
	cases := []struct {
		name  string
		setup func(r *rig, o *CreateOptions)
		kind  Kind
	}{
		{"invalid name", func(r *rig, o *CreateOptions) { o.Name = "Bad_Name" }, Invalid},
		{"backend down", func(r *rig, o *CreateOptions) { r.vm.NotReady = true }, BackendDown},
		{"no auth key", func(r *rig, o *CreateOptions) { o.Tailscale = true }, NeedsAuthKey},
		{"unknown agent", func(r *rig, o *CreateOptions) { o.Agents = []string{"nope"} }, Invalid},
		{"unmanaged machine", func(r *rig, o *CreateOptions) {
			r.vm.Machines["regent-dev"] = &fake.Machine{State: "running"}
		}, Unmanaged},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			o := opts("dev")
			c.setup(r, &o)
			_, err := Create(context.Background(), r.deps, o, progress.Nop{})
			if KindOf(err) != c.kind {
				t.Fatalf("err = %v (kind %d), want kind %d", err, KindOf(err), c.kind)
			}
			if _, err := store.Load(o.Name); err == nil {
				t.Error("state saved for a failed create")
			}
			if len(r.vm.Builds) != 0 {
				t.Error("image built before the failure was detected")
			}
		})
	}
}

func TestCreateExists(t *testing.T) {
	r := newRig(t)
	if _, err := Create(context.Background(), r.deps, opts("dev"), progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	_, err := Create(context.Background(), r.deps, opts("dev"), progress.Nop{})
	if KindOf(err) != Exists {
		t.Fatalf("err = %v, want Exists", err)
	}
}

func TestEnrollFailureKeepsSSH(t *testing.T) {
	r := newRig(t)
	r.key = keyText("tskey-auth-expired")
	r.enrollErr = errors.New("invalid key: expired")
	o := opts("dev")
	o.Tailscale = true
	res, err := Create(context.Background(), r.deps, o, progress.Nop{})
	if KindOf(err) != Enroll {
		t.Fatalf("err = %v, want Enroll", err)
	}
	if res == nil || r.rex.hosts["dev"] == nil {
		t.Fatal("environment not registered over ssh after a tailnet failure")
	}
	if got := r.rex.hosts["dev"]; !reflect.DeepEqual(got, []string{"ssh://regent-dev"}) {
		t.Errorf("endpoints = %v, want ssh only", got)
	}
	if r.vm.Machines["regent-dev"].State != "running" {
		t.Error("machine not left running")
	}
}

func TestSSHNeverUp(t *testing.T) {
	r := newRig(t)
	r.ssh.notUp = true
	rec := &progress.Recorder{}
	_, err := Create(context.Background(), r.deps, opts("dev"), rec)
	if err == nil {
		t.Fatal("create succeeded without ssh")
	}
	if !strings.Contains(rec.String(), "fail Connect over ssh") {
		t.Errorf("ssh step not failed:\n%s", rec)
	}
	if _, ok := r.rex.hosts["dev"]; ok {
		t.Error("Rex host registered without a working endpoint")
	}
}

func TestStartRefreshesAddress(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	if _, err := Create(ctx, r.deps, opts("dev"), progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	first := r.ssh.ips["dev"]
	if err := Stop(ctx, r.deps, "dev", progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	r.vm.Machines["regent-dev"].IP = "192.168.64.99"
	if _, err := Start(ctx, r.deps, "dev", false, progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	if got := r.ssh.ips["dev"]; got != "192.168.64.99" || got == first {
		t.Errorf("ssh entry IP = %q, want the new address", got)
	}
}

func TestStartErrors(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	if _, err := Start(ctx, r.deps, "nope", false, progress.Nop{}); KindOf(err) != NotFound {
		t.Errorf("unknown env: err = %v, want NotFound", err)
	}
	if _, err := Create(ctx, r.deps, opts("dev"), progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	delete(r.vm.Machines, "regent-dev")
	if _, err := Start(ctx, r.deps, "dev", false, progress.Nop{}); KindOf(err) != Gone {
		t.Errorf("machine deleted outside regent: err = %v, want Gone", err)
	}
}

func TestRemoveCleansUp(t *testing.T) {
	r := newRig(t)
	r.key = keyText("k")
	ctx := context.Background()
	o := opts("dev")
	o.Tailscale = true
	if _, err := Create(ctx, r.deps, o, progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	out, err := Remove(ctx, r.deps, "dev", false, progress.Nop{})
	if err != nil {
		t.Fatal(err)
	}
	if !out.LoggedOut {
		t.Error("tailnet node not signed out")
	}
	if _, ok := r.vm.Machines["regent-dev"]; ok {
		t.Error("machine not deleted")
	}
	if _, err := store.Load("dev"); err == nil {
		t.Error("state left behind")
	}
	if _, err := os.Stat(store.Dir("dev")); !os.IsNotExist(err) {
		t.Error("state directory (keys) left behind")
	}
	if !reflect.DeepEqual(r.rex.removed, []string{"dev"}) || !reflect.DeepEqual(r.ssh.removed, []string{"dev"}) {
		t.Errorf("Rex host / ssh entry not removed: %v %v", r.rex.removed, r.ssh.removed)
	}
}

func TestListShowsMissingMachines(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	for _, n := range []string{"aa", "bb"} {
		if _, err := Create(ctx, r.deps, opts(n), progress.Nop{}); err != nil {
			t.Fatal(err)
		}
	}
	delete(r.vm.Machines, "regent-bb")
	rows, err := List(ctx, r.deps)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, row := range rows {
		got[row.Name] = row.State
	}
	if want := map[string]string{"aa": "running", "bb": "missing"}; !reflect.DeepEqual(got, want) {
		t.Errorf("states = %v, want %v", got, want)
	}
}

func TestEmptyAuthKeyFailsBeforeAnythingStarts(t *testing.T) {
	r := newRig(t)
	r.key = keyText("  \n")
	o := opts("dev")
	o.Tailscale = true
	_, err := Create(context.Background(), r.deps, o, progress.Nop{})
	if KindOf(err) != NeedsAuthKey || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("err = %v, want NeedsAuthKey about an empty key", err)
	}
	if len(r.vm.Machines) != 0 || len(r.vm.Builds) != 0 {
		t.Error("built or started something before the key was read")
	}
}

func TestPendingCertificateRegistersSSHOnly(t *testing.T) {
	r := newRig(t)
	r.key = keyText("k")
	r.pending = true
	o := opts("dev")
	o.Tailscale = true
	res, err := Create(context.Background(), r.deps, o, progress.Nop{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.HTTPSPending {
		t.Error("HTTPSPending not set")
	}
	if got := r.rex.hosts["dev"]; !reflect.DeepEqual(got, []string{"ssh://regent-dev"}) {
		t.Errorf("endpoints = %v: Rex must not get a tailnet address without a certificate", got)
	}
	if e, _ := store.Load("dev"); e.TailnetURL != "" {
		t.Errorf("TailnetURL = %q before the certificate", e.TailnetURL)
	}

	// The certificate arrives; the background step puts https first.
	r.pending = false
	if err := AwaitHTTPS(context.Background(), r.deps, "dev", time.Second); err != nil {
		t.Fatal(err)
	}
	want := []string{"https://regent-dev.tail1234.ts.net", "ssh://regent-dev"}
	if got := r.rex.hosts["dev"]; !reflect.DeepEqual(got, want) {
		t.Errorf("after certificate: endpoints = %v, want %v", got, want)
	}
	if e, _ := store.Load("dev"); e.TailnetURL != want[0] {
		t.Errorf("TailnetURL = %q", e.TailnetURL)
	}
}

func TestAwaitHTTPSAfterRemoveDoesNothing(t *testing.T) {
	r := newRig(t)
	if _, err := Create(context.Background(), r.deps, opts("dev"), progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	if _, err := Remove(context.Background(), r.deps, "dev", false, progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	if err := AwaitHTTPS(context.Background(), r.deps, "dev", time.Second); KindOf(err) != NotFound {
		t.Fatalf("err = %v, want NotFound", err)
	}
	if _, ok := r.rex.hosts["dev"]; ok {
		t.Error("Rex host re-added after rm")
	}
}

type fakeDevices struct{ devs []tailnet.Device }

func (f *fakeDevices) Devices(context.Context) ([]tailnet.Device, error) { return f.devs, nil }
func (f *fakeDevices) DeleteDevice(_ context.Context, id string) error {
	for i, d := range f.devs {
		if d.ID == id {
			f.devs = append(f.devs[:i], f.devs[i+1:]...)
			return nil
		}
	}
	return errors.New("not found")
}

func TestRemoveDeletesOnlyItsTaggedDevice(t *testing.T) {
	r := newRig(t)
	r.key = keyText("k")
	devs := &fakeDevices{devs: []tailnet.Device{
		{ID: "1", Name: "regent-dev.tail1234.ts.net", Hostname: "regent-dev", Tags: []string{"tag:regent"}},
		{ID: "2", Name: "regent-dev-1.tail1234.ts.net", Hostname: "regent-dev", Tags: []string{"tag:regent"}}, // an older leftover
		{ID: "3", Name: "mac.tail1234.ts.net", Hostname: "regent-dev"},                                        // untagged: never touched
	}}
	r.deps.Devices = devs
	o := opts("dev")
	o.Tailscale = true
	ctx := context.Background()
	if _, err := Create(ctx, r.deps, o, progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	if e, _ := store.Load("dev"); e.TailnetName != "regent-dev.tail1234.ts.net" {
		t.Fatalf("TailnetName = %q", e.TailnetName)
	}

	orph, err := Orphans(ctx, r.deps)
	if err != nil || len(orph) != 1 || orph[0].ID != "2" {
		t.Fatalf("orphans = %+v, %v; want only the -1 leftover", orph, err)
	}

	out, err := Remove(ctx, r.deps, "dev", false, progress.Nop{})
	if err != nil || !out.DeviceDeleted {
		t.Fatalf("remove: %+v, %v", out, err)
	}
	var left []string
	for _, d := range devs.devs {
		left = append(left, d.ID)
	}
	if !reflect.DeepEqual(left, []string{"2", "3"}) {
		t.Errorf("devices left = %v, want [2 3]: only the environment's own device goes", left)
	}
}

func TestHomeSurvivesResetAndWipe(t *testing.T) {
	r := newRig(t)
	r.key = keyText("k")
	r.deps.Devices = &fakeDevices{devs: []tailnet.Device{{ID: "1", Name: "regent-dev.tail1234.ts.net", Hostname: "regent-dev", Tags: []string{"tag:regent"}}}}
	ctx := context.Background()
	o := opts("dev")
	o.Tailscale = true
	if _, err := Create(ctx, r.deps, o, progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	if !r.vm.Volumes["regent-dev-home"] {
		t.Fatal("no home volume")
	}
	if got := r.vm.Machines["regent-dev"].Spec.Volumes; !reflect.DeepEqual(got, []string{"regent-dev-home:/home/regent"}) {
		t.Errorf("volumes = %v", got)
	}

	// Reset keeps the home (and so the tailnet identity: no new key, no re-enroll).
	r.key = nil
	agents := []string{"claude-code"}
	rec := &progress.Recorder{}
	if _, err := Reset(ctx, r.deps, "dev", ResetOptions{Agents: &agents}, rec); err != nil {
		t.Fatal(err)
	}
	if !r.vm.Volumes["regent-dev-home"] {
		t.Error("reset deleted the home")
	}
	if !reflect.DeepEqual(r.ssh.forgot, []string{"dev"}) {
		t.Errorf("reset didn't forget the old machine's host key: %v", r.ssh.forgot)
	}
	if e, _ := store.Load("dev"); !reflect.DeepEqual(e.Agents, agents) || e.TailnetName == "" {
		t.Errorf("after reset: agents %v, tailnet %q", e.Agents, e.TailnetName)
	}
	if !strings.Contains(rec.String(), "done Join tailnet: already joined") {
		t.Errorf("reset re-enrolled instead of keeping the identity:\n%s", rec)
	}

	// Wipe needs a key again, deletes the device and starts a fresh home.
	if _, err := Reset(ctx, r.deps, "dev", ResetOptions{Wipe: true}, progress.Nop{}); KindOf(err) != NeedsAuthKey {
		t.Fatalf("wipe without a key: err = %v", err)
	}
	r.key = keyText("k2")
	r.enrolled = map[string]bool{} // a wiped home has no enrollment marker
	if _, err := Reset(ctx, r.deps, "dev", ResetOptions{Wipe: true}, progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	if r.enrollIn != "k2" {
		t.Error("wiped environment didn't join the tailnet again")
	}
	if devs, _ := r.deps.Devices.Devices(ctx); len(devs) != 0 {
		t.Errorf("old device not deleted: %+v", devs)
	}

	// rm --keep-home leaves the volume for a later create.
	if _, err := Remove(ctx, r.deps, "dev", true, progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	if !r.vm.Volumes["regent-dev-home"] {
		t.Error("--keep-home deleted the home")
	}
	rec = &progress.Recorder{}
	if _, err := Create(ctx, r.deps, o, rec); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rec.String(), "kept from before") {
		t.Errorf("create didn't reuse the kept home:\n%s", rec)
	}
	if _, err := Remove(ctx, r.deps, "dev", false, progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	if r.vm.Volumes["regent-dev-home"] {
		t.Error("rm left the home behind")
	}
}

func TestResetOldEnvironmentNeedsWipe(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	if _, err := Create(ctx, r.deps, opts("dev"), progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	e, _ := store.Load("dev")
	e.HomeVolume = "" // as made before persistent homes
	e.Save()
	if _, err := Reset(ctx, r.deps, "dev", ResetOptions{}, progress.Nop{}); KindOf(err) != NoHome {
		t.Fatalf("err = %v, want NoHome", err)
	}
	if _, err := Reset(ctx, r.deps, "dev", ResetOptions{Wipe: true}, progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	if e, _ := store.Load("dev"); e.HomeVolume != "regent-dev-home" {
		t.Errorf("wipe didn't give it a home volume: %q", e.HomeVolume)
	}
}

func TestSharedItemsAreMountedOnlyWhereChosen(t *testing.T) {
	r := newRig(t)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	ctx := context.Background()
	o := opts("dev")
	o.Share = []string{"claude-code"}
	if err := share.WriteGitIdentity("Ada", "ada@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(ctx, r.deps, o, progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	spec := r.vm.Machines["regent-dev"].Spec
	var shared []string
	for _, v := range spec.Volumes {
		if strings.Contains(v, ":/regent-shared/") {
			shared = append(shared, v[strings.Index(v, ":/")+1:])
		}
	}
	if want := []string{"/regent-shared/claude-code", "/regent-shared/git"}; !reflect.DeepEqual(shared, want) {
		t.Errorf("shared mounts = %v, want %v", shared, want)
	}
	if !strings.Contains(spec.Env["REGENT_SHARE_ENV"], "CLAUDE_CONFIG_DIR=/regent-shared/claude-code") {
		t.Errorf("REGENT_SHARE_ENV = %q", spec.Env["REGENT_SHARE_ENV"])
	}

	// Another environment without sharing gets only the git identity.
	if _, err := Create(ctx, r.deps, opts("other"), progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	for _, v := range r.vm.Machines["regent-other"].Spec.Volumes {
		if strings.Contains(v, "regent-shared") && !strings.HasSuffix(v, ":/regent-shared/git") {
			t.Errorf("unshared environment got %s", v)
		}
	}

	// Reset can change what's shared.
	none := []string{}
	if _, err := Reset(ctx, r.deps, "dev", ResetOptions{Share: &none}, progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	if env := r.vm.Machines["regent-dev"].Spec.Env["REGENT_SHARE_ENV"]; env != "GIT_CONFIG_GLOBAL=/regent-shared/git/config" {
		t.Errorf("after reset --share none: %q, want only the git identity", env)
	}
}

type failingHosts struct{ removed []string }

func (f *failingHosts) Noun() string { return "herdr machine" }
func (f *failingHosts) Add(context.Context, *store.Env, []string) error {
	return errors.New("herdr: no route\nmore detail")
}
func (f *failingHosts) Remove(_ context.Context, name string) error {
	f.removed = append(f.removed, name)
	return nil
}

func TestIntegrationsAreOptional(t *testing.T) {
	r := newRig(t)
	r.deps.Hosts = nil // neither Rex nor herdr on this Mac
	rec := &progress.Recorder{}
	if _, err := Create(context.Background(), r.deps, opts("bare"), rec); err != nil {
		t.Fatalf("create without integrations: %v", err)
	}
	if _, err := Remove(context.Background(), r.deps, "bare", false, &progress.Recorder{}); err != nil {
		t.Fatalf("rm without integrations: %v", err)
	}

	// One that fails is reported and the environment is still created (and the others run).
	bad := &failingHosts{}
	r.deps.Hosts = []Integration{bad, r.rex}
	rec = &progress.Recorder{}
	if _, err := Create(context.Background(), r.deps, opts("dev"), rec); err != nil {
		t.Fatalf("a failing integration failed create: %v", err)
	}
	if r.rex.hosts["dev"] == nil {
		t.Error("the integration after the failing one didn't run")
	}
	if !strings.Contains(rec.String(), "fail Register herdr machine: herdr: no route") {
		t.Errorf("failure not reported:\n%s", rec.String())
	}
	if _, err := Remove(context.Background(), r.deps, "dev", false, &progress.Recorder{}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(bad.removed, []string{"dev"}) {
		t.Errorf("removed from integrations = %v", bad.removed)
	}
}

// downBackend is a backend whose service can't be reached: every machine looks missing.
type downBackend struct{ *fake.Backend }

func (downBackend) Ready(context.Context) bool { return false }
func (downBackend) Inspect(context.Context, string) (vm.Info, bool, error) {
	return vm.Info{}, false, nil
}

func TestListSaysUnknownWhenTheBackendIsDown(t *testing.T) {
	r := newRig(t)
	if _, err := Create(context.Background(), r.deps, opts("dev"), &progress.Recorder{}); err != nil {
		t.Fatal(err)
	}
	d := r.deps
	d.VM = downBackend{r.vm}
	rows, err := List(context.Background(), d)
	if err != nil || len(rows) != 1 || rows[0].State != "unknown" {
		t.Fatalf("rows = %+v, err = %v; want one unknown", rows, err)
	}
}

func TestImageInUseKeepsMachines(t *testing.T) {
	newRig(t)
	for _, e := range []*store.Env{
		{Name: "snap-ios", Backend: "tart", Image: "regent-macos-0123456789ab"},
		{Name: "macos-abcdefabcdef", Backend: "tart", Image: "regent-macos-0123456789ab"},
	} {
		if err := e.Save(); err != nil {
			t.Fatal(err)
		}
	}
	for img, want := range map[string]bool{
		"regent-snap-ios":           true, // snap-ios's machine
		"regent-macos-abcdefabcdef": true, // a machine named like a built image
		"regent-macos-0123456789ab": true, // their image
		"regent-macos-ffffffffffff": false,
		"regent-snap_dev_before":    false,
	} {
		if got := ImageInUse(img, ""); got != want {
			t.Errorf("ImageInUse(%q) = %v, want %v", img, got, want)
		}
	}
}

func TestSnapshotImagesDontCollide(t *testing.T) {
	for _, backend := range []string{"container", "tart"} {
		a := snapshotImage(&store.Env{Name: "web", Backend: backend}, "dev-x1")
		b := snapshotImage(&store.Env{Name: "web-dev", Backend: backend}, "x1")
		if a == b {
			t.Errorf("%s: web/dev-x1 and web-dev/x1 both get %q", backend, a)
		}
		if m := (&store.Env{Name: "snap-web"}).ContainerName(); a == m || b == m {
			t.Errorf("%s: snapshot image %q is a machine name", backend, a)
		}
	}
}

// A create that fails after saving leaves nothing that would make regent rm (and with it a
// kept home) the only way out: what it made is undone, and a home kept from before stays.
func TestCreateFailureRollsBack(t *testing.T) {
	for _, kept := range []bool{false, true} {
		r := newRig(t)
		if kept {
			r.vm.Volumes[HomeVolume("dev")] = true // regent rm dev --keep-home, earlier
		}
		r.vm.Fail["run"] = errors.New("boom")
		if _, err := Create(context.Background(), r.deps, opts("dev"), progress.Nop{}); err == nil {
			t.Fatal("create succeeded")
		}
		if _, err := store.Load("dev"); err == nil {
			t.Errorf("kept=%v: env.json left behind", kept)
		}
		if got := r.vm.Volumes[HomeVolume("dev")]; got != kept {
			t.Errorf("kept=%v: home volume exists = %v", kept, got)
		}
		// And the name can be created again.
		delete(r.vm.Fail, "run")
		if _, err := Create(context.Background(), r.deps, opts("dev"), progress.Nop{}); err != nil {
			t.Errorf("kept=%v: create again: %v", kept, err)
		}
	}
}

// A fork onto a name whose home was kept would overwrite that home with the snapshot's.
func TestCreateFromSnapshotRefusesKeptHome(t *testing.T) {
	r := newRig(t)
	r.vm.Volumes[HomeVolume("dev2")] = true
	o := opts("dev2")
	o.HomeFrom = filepath.Join(t.TempDir(), "home.img")
	if _, err := Create(context.Background(), r.deps, o, progress.Nop{}); err == nil {
		t.Fatal("fork over a kept home succeeded")
	}
	if !r.vm.Volumes[HomeVolume("dev2")] {
		t.Error("kept home deleted")
	}
}

// A macOS environment's Desktop means its own screen, not the Linux desktop add-on: a
// reset mustn't build that into a macOS image.
func TestResetMacKeepsLinuxDesktopOut(t *testing.T) {
	r := newRig(t)
	r.deps.Mac = r.vm
	e := &store.Env{Name: "mac", Profile: "macos", Backend: "tart", Image: "regent-macos-000000000000",
		Desktop: true, Agents: []string{}, User: "admin", CPUs: 4, Memory: "8G"}
	if err := e.Save(); err != nil {
		t.Fatal(err)
	}
	if _, err := Reset(context.Background(), r.deps, "mac", ResetOptions{Wipe: true}, progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	if len(r.vm.Builds) != 1 {
		t.Fatalf("builds = %d, want 1", len(r.vm.Builds))
	}
	list, _ := os.ReadFile(filepath.Join(r.vm.Builds[0].Dir, "features.list"))
	if strings.Contains(string(list), "desktop") {
		t.Errorf("macOS image built with the Linux desktop: features.list = %q", list)
	}
}

// A record regent can't read might use any image: prune refuses, and rm keeps images.
func TestUnreadableRecordKeepsImages(t *testing.T) {
	r := newRig(t)
	r.vm.Images["regent/linux:aaaaaaaaaaaa"] = true
	os.MkdirAll(store.Dir("bad"), 0o700)
	os.WriteFile(filepath.Join(store.Dir("bad"), "env.json"), []byte("{"), 0o600)
	if !ImageInUse("regent/linux:aaaaaaaaaaaa", "") {
		t.Error("image counted unused while a record can't be read")
	}
	if _, err := Prune(context.Background(), r.deps); err == nil {
		t.Error("prune ran with an unreadable record")
	}
}

// An image a create holds (building it, or about to save the environment that uses it)
// is left alone by prune; once released, an unused image goes.
func TestPruneSkipsLockedImages(t *testing.T) {
	r := newRig(t)
	const img = "regent/linux:aaaaaaaaaaaa"
	r.vm.Images[img] = true
	release, err := store.LockImage(context.Background(), img)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Prune(context.Background(), r.deps); err != nil {
		t.Fatal(err)
	}
	if !r.vm.Images[img] {
		t.Fatal("prune deleted an image a create holds")
	}
	release()
	if _, err := Prune(context.Background(), r.deps); err != nil {
		t.Fatal(err)
	}
	if r.vm.Images[img] {
		t.Error("prune kept an unused, free image")
	}
}

// A reset onto a new image deletes the old one once nothing uses it (macOS images are
// 30-70 GB), and keeps it while another environment does.
func TestResetDeletesOldImage(t *testing.T) {
	for _, shared := range []bool{false, true} {
		r := newRig(t)
		const old = "regent/linux:000000000000"
		r.vm.Images[old] = true
		for _, n := range []string{"dev", "other"} {
			if n == "other" && !shared {
				continue
			}
			e := &store.Env{Name: n, Profile: "linux", Backend: "container", Image: old, Agents: []string{},
				HomeVolume: HomeVolume(n), CPUs: 2, Memory: "4G"}
			if err := e.Save(); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := Reset(context.Background(), r.deps, "dev", ResetOptions{}, progress.Nop{}); err != nil {
			t.Fatal(err)
		}
		if got := r.vm.Images[old]; got != shared {
			t.Errorf("shared=%v: old image kept = %v", shared, got)
		}
	}
}

// With the backend down, rm, start and reset stop before changing anything.
func TestBackendDownKeepsEnvironment(t *testing.T) {
	r := newRig(t)
	if _, err := Create(context.Background(), r.deps, opts("dev"), progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	r.vm.NotReady = true
	if _, err := Remove(context.Background(), r.deps, "dev", false, progress.Nop{}); !isKind(err, BackendDown) {
		t.Errorf("rm: %v, want BackendDown", err)
	}
	if _, err := Start(context.Background(), r.deps, "dev", false, progress.Nop{}); !isKind(err, BackendDown) {
		t.Errorf("start: %v, want BackendDown", err)
	}
	if _, err := Reset(context.Background(), r.deps, "dev", ResetOptions{}, progress.Nop{}); !isKind(err, BackendDown) {
		t.Errorf("reset: %v, want BackendDown", err)
	}
	if _, err := store.Load("dev"); err != nil {
		t.Errorf("record gone: %v", err)
	}
}

// A fork to a taken or invalid name fails before a snapshot is taken; a fork that fails
// later deletes the snapshot it took.
func TestForkChecksFirst(t *testing.T) {
	r := newRig(t)
	for _, n := range []string{"dev", "web"} {
		if _, err := Create(context.Background(), r.deps, opts(n), progress.Nop{}); err != nil {
			t.Fatal(err)
		}
	}
	for _, bad := range []string{"web", "Bad_Name"} {
		if _, err := Fork(context.Background(), r.deps, "dev", "", bad, progress.Nop{}); err == nil {
			t.Errorf("fork to %q succeeded", bad)
		}
	}
	r.vm.Fail["run"] = errors.New("boom")
	if _, err := Fork(context.Background(), r.deps, "dev", "", "api", progress.Nop{}); err == nil {
		t.Fatal("fork succeeded with run failing")
	}
	if snaps, _ := Snapshots("dev"); len(snaps) != 0 {
		t.Errorf("snapshots left: %v", snaps)
	}
}

// Restoring a snapshot whose system is gone fails before the environment is touched.
func TestRestoreChecksImage(t *testing.T) {
	r := newRig(t)
	if _, err := Create(context.Background(), r.deps, opts("dev"), progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	s, err := TakeSnapshot(context.Background(), r.deps, "dev", "one", progress.Nop{})
	if err != nil {
		t.Fatal(err)
	}
	delete(r.vm.Images, s.Image)
	before, _ := store.Load("dev")
	if _, err := RestoreSnapshot(context.Background(), r.deps, "dev", "one", progress.Nop{}); err == nil {
		t.Fatal("restore succeeded without the snapshot's image")
	}
	after, _ := store.Load("dev")
	if after.Image != before.Image || len(r.vm.Machines) != 1 {
		t.Error("restore changed the environment before failing")
	}
}

func isKind(err error, k Kind) bool {
	var e *Error
	return errors.As(err, &e) && e.Kind == k
}

func TestGuardedDropsSharedLogins(t *testing.T) {
	e := &store.Env{Egress: true, Share: []string{"claude-code"}}
	dropGuardedShares(e, progress.Nop{})
	if len(e.Share) != 0 {
		t.Errorf("guarded environment kept shares %v", e.Share)
	}
	open := &store.Env{Share: []string{"claude-code"}}
	dropGuardedShares(open, progress.Nop{})
	if len(open.Share) != 1 {
		t.Error("open environment lost its shares")
	}
}

// reset --refresh builds a new image without the cache and drops the old one; a plain
// reset afterwards keeps the refreshed image.
func TestResetRefresh(t *testing.T) {
	r := newRig(t)
	if _, err := Create(context.Background(), r.deps, opts("dev"), progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	before, _ := store.Load("dev")
	if _, err := Reset(context.Background(), r.deps, "dev", ResetOptions{Refresh: true}, progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	after, _ := store.Load("dev")
	if !strings.HasPrefix(after.Image, before.Image+"-r") {
		t.Fatalf("refreshed image = %s, want %s-r...", after.Image, before.Image)
	}
	if last := r.vm.Builds[len(r.vm.Builds)-1]; !last.NoCache || last.Tag != after.Image {
		t.Errorf("last build = %+v, want a no-cache build of %s", last, after.Image)
	}
	if r.vm.Images[before.Image] {
		t.Error("the old image is still there")
	}
	if _, err := Reset(context.Background(), r.deps, "dev", ResetOptions{}, progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	if again, _ := store.Load("dev"); again.Image != after.Image {
		t.Errorf("plain reset moved to %s, want to keep %s", again.Image, after.Image)
	}
	if !cacheEntry.MatchString("linux-0123456789ab-r202612021720") || cacheEntry.FindStringSubmatch("linux-0123456789ab")[1] != "linux" {
		t.Error("cacheEntry doesn't parse build context names")
	}
}

func TestImageOutdated(t *testing.T) {
	r := newRig(t)
	if _, err := Create(context.Background(), r.deps, opts("dev"), progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	e, _ := store.Load("dev")
	if ImageOutdated(e) {
		t.Fatalf("a fresh environment (%s) counted outdated", e.Image)
	}
	for img, want := range map[string]bool{
		e.Image + "-r202612021720":  false, // --refresh
		"regent/linux:000000000000": true,  // an older regent's
		"docker.io/" + e.Image:      false,
		"regent/snapshot:web_one":   false, // restored from a snapshot
		"regent-snap_web_one":       false,
	} {
		e.Image = img
		if got := ImageOutdated(e); got != want {
			t.Errorf("%s: outdated = %v, want %v", img, got, want)
		}
	}
}
