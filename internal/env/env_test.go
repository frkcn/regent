package env

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/frkcn/regent/internal/guest"
	"github.com/frkcn/regent/internal/progress"
	"github.com/frkcn/regent/internal/share"
	"github.com/frkcn/regent/internal/store"
	"github.com/frkcn/regent/internal/vm"
	"github.com/frkcn/regent/internal/vm/fake"
)

// rig is a regent with every collaborator faked.
type rig struct {
	vm        *fake.Backend
	rex       *fakeRex
	ssh       *fakeSSH
	enrolled  map[string]bool   // the guest's marker that it joined
	node      map[string]string // the guest's Tailscale node: "" (off), needs_login or running
	links     []string          // sign-in links opened
	away      bool              // nobody signs in at the links
	pending   bool              // the HTTPS certificate isn't issued yet
	enrollErr error
	deps      Deps
}

func newRig(t *testing.T) *rig {
	t.Setenv("XDG_DATA_HOME", t.TempDir()) // never the real shared store
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	r := &rig{vm: fake.New(), rex: &fakeRex{}, ssh: &fakeSSH{}, enrolled: map[string]bool{}, node: map[string]string{}}
	r.vm.ExecFunc = r.exec
	r.vm.VolumeDir = filepath.Join(dir, "volumes")
	r.deps = Deps{
		VM: r.vm, Hosts: []Integration{r.rex}, SSH: r.ssh, CacheDir: filepath.Join(dir, "cache"),
	}
	r.deps.SignIn = func(_ context.Context, url string) {
		r.links = append(r.links, url)
		if !r.away {
			r.node[strings.TrimPrefix(url, signInURL)] = "running"
		}
	}
	return r
}

// signInURL and a machine name make the fake guest's sign-in link.
const signInURL = "https://login.tailscale.com/a/"

// exec plays the guest: the Rex server, the enrollment marker and agent versions.
func (r *rig) exec(name, user, stdin string, argv []string) (string, error) {
	line := fake.Line(argv)
	switch {
	case line == "rex server status --json":
		switch r.node[name] {
		case "":
			return `{"tailscale":{"state":"disabled","allow_tailnet_members":false}}`, nil
		case "needs_login":
			return `{"tailscale":{"state":"needs_login","auth_url":"` + signInURL + name + `","https":{"state":"pending"}}}`, nil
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
		if strings.Contains(line, "key") || stdin != "" {
			return "", errors.New("joining takes a sign-in, not a key: " + line)
		}
		if r.enrollErr != nil {
			return "", r.enrollErr
		}
		if r.node[name] == "" {
			r.node[name] = "needs_login"
		}
		return "{}", nil
	case strings.HasPrefix(line, "sh -c mkdir"):
		r.enrolled[name] = true
		return "", nil
	case line == "rex server tailscale logout":
		r.node[name] = "needs_login"
		return "", nil
	case strings.HasPrefix(line, "pkill"):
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

func (f *fakeRex) Add(ctx context.Context, e *store.Env, eps []string) error {
	if err := ctx.Err(); err != nil {
		return err // as the real ones, which run a command
	}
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
	if want := []string{signInURL + "regent-dev"}; !reflect.DeepEqual(r.links, want) {
		t.Errorf("sign-in links opened = %v, want %v", r.links, want)
	}
	if !r.enrolled["regent-dev"] {
		t.Error("not marked as joined: the next boot would leave Tailscale off")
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
	r.enrollErr = errors.New("tailscale is turned off by policy")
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
	if !out.SignedOut {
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

// With nobody at the terminal, create doesn't wait for a sign-in: the environment is kept,
// reachable over ssh, and the error has the link. Once the person signed in, start joins.
func TestSignInWithoutTerminal(t *testing.T) {
	r := newRig(t)
	signIn := r.deps.SignIn
	r.deps.SignIn = nil
	ctx := context.Background()
	o := opts("dev")
	o.Tailscale = true
	_, err := Create(ctx, r.deps, o, progress.Nop{})
	var needed *guest.SignInNeeded
	if KindOf(err) != Enroll || !errors.As(err, &needed) || needed.URL != signInURL+"regent-dev" {
		t.Fatalf("err = %v, want Enroll with the sign-in link", err)
	}
	if got := r.rex.hosts["dev"]; !reflect.DeepEqual(got, []string{"ssh://regent-dev"}) {
		t.Errorf("endpoints = %v, want ssh only", got)
	}
	if r.enrolled["regent-dev"] {
		t.Error("marked as joined before the sign-in")
	}

	signIn(ctx, needed.URL)
	if _, err := Start(ctx, r.deps, "dev", false, progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	want := []string{"https://regent-dev.tail1234.ts.net", "ssh://regent-dev"}
	if got := r.rex.hosts["dev"]; !reflect.DeepEqual(got, want) {
		t.Errorf("after the sign-in: endpoints = %v, want %v", got, want)
	}
}

// Ctrl-C while regent waits for the sign-in keeps the environment.
func TestSignInInterrupted(t *testing.T) {
	r := newRig(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r.deps.SignIn = func(context.Context, string) { cancel() }
	o := opts("dev")
	o.Tailscale = true
	if _, err := Create(ctx, r.deps, o, progress.Nop{}); KindOf(err) != Enroll || !errors.Is(err, context.Canceled) || !errors.As(err, new(*guest.SignInNeeded)) {
		t.Fatalf("err = %v, want Enroll for a cancelled wait, with the link", err)
	}
	if _, ok := r.vm.Machines["regent-dev"]; !ok {
		t.Error("the environment was rolled back")
	}
	if got := r.rex.hosts["dev"]; !reflect.DeepEqual(got, []string{"ssh://regent-dev"}) {
		t.Errorf("endpoints = %v, want ssh: the environment is kept, so Rex lists it", got)
	}
}

// A node whose sign-in expired asks again on start; a connection that wakes the
// environment neither waits for that nor opens a browser.
func TestExpiredSignIn(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	o := opts("dev")
	o.Tailscale = true
	if _, err := Create(ctx, r.deps, o, progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	if err := Stop(ctx, r.deps, "dev", progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	r.node["regent-dev"], r.links = "needs_login", nil

	if _, err := Wake(ctx, r.deps, "dev"); KindOf(err) != Enroll {
		t.Fatalf("wake: err = %v, want Enroll", err)
	}
	if len(r.links) != 0 {
		t.Errorf("wake opened %v", r.links)
	}
	if got := r.rex.hosts["dev"]; !reflect.DeepEqual(got, []string{"ssh://regent-dev"}) {
		t.Errorf("endpoints while signed out = %v, want ssh only", got)
	}

	rec := &progress.Recorder{}
	if _, err := Start(ctx, r.deps, "dev", false, rec); err != nil {
		t.Fatal(err)
	}
	if len(r.links) != 1 || !strings.Contains(rec.String(), "done Join tailnet: signed in again") {
		t.Errorf("start: links %v, events:\n%s", r.links, rec)
	}
	if e, _ := store.Load("dev"); e.TailnetURL == "" {
		t.Error("no tailnet URL after signing in again")
	}
}

func TestPendingCertificateRegistersSSHOnly(t *testing.T) {
	r := newRig(t)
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

func TestHomeSurvivesResetAndWipe(t *testing.T) {
	r := newRig(t)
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

	// Reset keeps the home (and so the tailnet identity: no new sign-in).
	r.links = nil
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
	if len(r.links) != 0 || !strings.Contains(rec.String(), "done Join tailnet: already joined") {
		t.Errorf("reset joined again instead of keeping the identity:\n%s", rec)
	}

	// Wipe signs the old node out and starts a fresh home, which needs a new sign-in.
	r.vm.ExecFunc = func(name, user, stdin string, argv []string) (string, error) {
		if fake.Line(argv) == "rex server tailscale logout" {
			r.enrolled, r.node = map[string]bool{}, map[string]string{} // the home goes next
			return "", nil
		}
		return r.exec(name, user, stdin, argv)
	}
	rec = &progress.Recorder{}
	if _, err := Reset(ctx, r.deps, "dev", ResetOptions{Wipe: true}, rec); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rec.String(), "done Sign out of the tailnet") {
		t.Errorf("wipe left the old node signed in:\n%s", rec)
	}
	if len(r.links) != 1 {
		t.Errorf("sign-in links after a wipe = %v, want one", r.links)
	}
	r.vm.ExecFunc = r.exec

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
// Signing out inside a running environment turns Tailscale off there, though it's still
// marked as joined: start turns it on again and asks for the sign-in.
func TestStartAfterSigningOutInside(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	o := opts("dev")
	o.Tailscale = true
	if _, err := Create(ctx, r.deps, o, progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	r.node["regent-dev"], r.links = "", nil
	rec := &progress.Recorder{}
	if _, err := Start(ctx, r.deps, "dev", false, rec); err != nil {
		t.Fatal(err)
	}
	if len(r.links) != 1 || !strings.Contains(rec.String(), "done Join tailnet: signed in again") {
		t.Errorf("links %v, events:\n%s", r.links, rec)
	}
}

// A source that isn't signed in to Tailscale can be forked: the fork asks for its own
// sign-in, and is kept without one.
func TestForkWithoutSignIn(t *testing.T) {
	r := newRig(t)
	r.deps.SignIn = nil
	ctx := context.Background()
	o := opts("dev")
	o.Tailscale = true
	if _, err := Create(ctx, r.deps, o, progress.Nop{}); KindOf(err) != Enroll {
		t.Fatalf("create: err = %v, want Enroll", err)
	}
	res, err := Fork(ctx, r.deps, "dev", "", "dev2", progress.Nop{})
	var needed *guest.SignInNeeded
	if res == nil || !errors.As(err, &needed) || needed.URL != signInURL+"regent-dev2" {
		t.Fatalf("Fork = %v, %v; want the fork and its own sign-in link", res, err)
	}
	if _, err := LoadSnapshot("dev", "fork-dev2"); err != nil {
		t.Errorf("the fork's snapshot is gone: %v", err)
	}
}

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
