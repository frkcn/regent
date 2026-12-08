// Package env is regent's core: the lifecycle of an environment (create, start, stop,
// remove, list) over small interfaces. It knows nothing about terminals or flags; it
// reports progress through a progress.Reporter and returns *Error values.
package env

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/frkcn/regent/internal/guest"
	"github.com/frkcn/regent/internal/image"
	"github.com/frkcn/regent/internal/portfwd"
	"github.com/frkcn/regent/internal/progress"
	"github.com/frkcn/regent/internal/share"
	"github.com/frkcn/regent/internal/store"
	"github.com/frkcn/regent/internal/tailnet"
	"github.com/frkcn/regent/internal/vm"
	"github.com/frkcn/regent/profiles"
)

// Tags every environment's tailnet node carries. Lock them down in the tailnet policy.
var Tags = []string{"tag:regent"}

// Integration is an app on this Mac that keeps a list of machines to open: Rex (its
// hosts), herdr (its saved SSH machines). Each one is optional; regent uses the ones
// installed. Add runs on create and start, and again when the tailnet address arrives, so
// it must be safe to repeat.
type Integration interface {
	Noun() string // "Rex host", "herdr machine"
	Add(ctx context.Context, e *store.Env, endpoints []string) error
	Remove(ctx context.Context, name string) error
}

// SSH is what env needs for the ssh endpoint.
type SSH interface {
	EnsureInclude() (added bool, err error)
	Write(env *store.Env, ip string) error
	Remove(name string) error
	Keygen(ctx context.Context, name string) (string, error)
	WaitReady(ctx context.Context, alias string, timeout time.Duration) error
	// ForgetHostKey drops the guest's known host key: a new machine has new keys.
	ForgetHostKey(name string)
}

// KeySource is where the tailnet auth key comes from.
type KeySource interface {
	String() string
	Open(ctx context.Context) (io.ReadCloser, error)
}

// Devices is the tailnet's device list, through the Tailscale API (optional).
type Devices interface {
	Devices(ctx context.Context) ([]tailnet.Device, error)
	DeleteDevice(ctx context.Context, id string) error
}

// Deps are env's collaborators.
type Deps struct {
	VM    vm.Backend
	Mac   vm.Backend // macOS guests (tart); nil when not set up
	Guard *Guard     // regent's egress proxy, for guarded environments; nil when not set up
	// KeepImages stops rm from deleting the environment's image when nothing else uses it.
	KeepImages bool
	Hosts      []Integration // the apps on this Mac that list environments (Rex, herdr)
	SSH        SSH
	FindKey    func(ctx context.Context) (KeySource, bool)
	Devices    Devices // nil without an OAuth client: devices can't be deleted
	CacheDir   string  // image build contexts and logs
}

// Kind classifies errors so callers can explain them.
type Kind int

const (
	Other        Kind = iota
	Invalid           // bad input
	NotFound          // no such environment
	Exists            // name taken
	Unmanaged         // a machine with the name exists but regent doesn't know it
	BackendDown       // the VM backend's services aren't running
	NeedsAuthKey      // Tailscale wanted, no auth key configured
	Enroll            // tailnet enrollment failed; the environment runs, reachable over ssh
	Gone              // regent knows the environment, but its machine is gone
	NoHome            // made before persistent homes: a reset would lose the home
	Protected         // protected: what would delete its home or system state refuses
	Project           // a project command (provision, boot, ready) failed; the environment runs
)

// Error is an operation that failed.
type Error struct {
	Op   string // "create", "start", ...
	Env  string
	Kind Kind
	Err  error
}

func (e *Error) Error() string {
	if e.Err == nil {
		return fmt.Sprintf("%s %s", e.Op, e.Env)
	}
	return fmt.Sprintf("%s %s: %v", e.Op, e.Env, e.Err)
}

func (e *Error) Unwrap() error { return e.Err }

// KindOf returns err's Kind, or Other.
func KindOf(err error) Kind {
	var e *Error
	if errors.As(err, &e) {
		return e.Kind
	}
	return Other
}

// CreateOptions describe a new environment.
type CreateOptions struct {
	Name      string
	Profile   string
	CPUs      int
	Memory    string
	DNS       string
	Mounts    []string // as given by the user, kept in the store
	Volumes   []string // backend volume specs for Mounts
	Agents    []string // feature IDs
	Share     []string // shared items (internal/share), mounted from the Mac's store
	Tailscale bool
	Desktop   bool // the Linux desktop add-on
	// Refresh builds a new image without the build cache (image.Name): newer system
	// packages and agents than the cached image's.
	Refresh bool
	// FromImage and HomeFrom create the environment from a snapshot (regent fork).
	FromImage string
	HomeFrom  string
	// Egress guards the environment: outbound only through regent's proxy, to Allow,
	// with Secrets injected by the proxy.
	Egress  bool
	Allow   []string
	Secrets []string
	// WaitHTTPS waits for the tailnet HTTPS certificate before returning. Otherwise the
	// environment is registered with ssh only and Result.HTTPSPending is set; call
	// AwaitHTTPS (in the background) to add the tailnet endpoint once it's ready.
	WaitHTTPS bool
	// Protected makes rm, reset --wipe and snapshot restore refuse it (SetProtected).
	Protected bool
	// Steps are the project's commands, and Project the regent.toml they came from.
	Steps   Steps
	Project string
	// Ports "auto" forwards its listening ports to this Mac (internal/portfwd).
	Ports string
}

// Result is a reachable environment.
type Result struct {
	Env       *store.Env
	Endpoints []string
	Versions  []AgentVersion
	// HTTPSPending means the tailnet certificate isn't issued yet: Rex only has the ssh
	// endpoint until AwaitHTTPS adds the https one. Rex is never given a tailnet address
	// without a valid certificate.
	HTTPSPending bool
}

// How long create and start look for the certificate when not asked to wait: enough for
// a node whose certificate is already cached, not enough to block on a new one.
const (
	quickHTTPS = 3 * time.Second
	fullHTTPS  = 5 * time.Minute
)

// AgentVersion is an installed agent's version check.
type AgentVersion struct {
	Name, Output string
	OK           bool
}

// Create builds (or reuses) the image, starts the machine and makes it reachable from Rex.
// If only joining the tailnet fails, the environment is still registered over ssh: the
// error has Kind Enroll and the Result is returned with it.
func Create(ctx context.Context, d Deps, o CreateOptions, rep progress.Reporter) (*Result, error) {
	fail := func(k Kind, err error) (*Result, error) {
		return nil, &Error{Op: "create", Env: o.Name, Kind: k, Err: err}
	}
	if err := store.ValidName(o.Name); err != nil {
		return fail(Invalid, err)
	}
	release, err := store.Lock(ctx, o.Name)
	if err != nil {
		return fail(Other, err)
	}
	defer release()
	if _, err := store.Load(o.Name); err == nil {
		return fail(Exists, nil)
	}
	prof, err := profiles.Get(o.Profile)
	if err != nil {
		return fail(Invalid, err)
	}
	d.VM = d.backend(prof.Backend)
	if d.VM == nil || !d.VM.Ready(ctx) {
		return fail(BackendDown, nil)
	}
	if _, ok, _ := d.VM.Inspect(ctx, store.ContainerName(o.Name)); ok {
		return fail(Unmanaged, nil)
	}
	if prof.Backend == "tart" {
		o.Desktop = false // macOS has its own screen (set below), not the Linux add-on
	}
	if err := checkMacSlots(ctx, d.VM); err != nil {
		return fail(Other, err)
	}
	var key KeySource
	if o.Tailscale {
		var ok bool
		if key, ok = d.FindKey(ctx); !ok {
			return fail(NeedsAuthKey, nil)
		}
	}
	features, err := profiles.Resolve(addOns(o.Agents, o.Desktop))
	if err != nil {
		return fail(Invalid, err)
	}
	var keyBytes []byte
	if key != nil {
		// Read the key before anything is built or started: a password manager may wait
		// for approval, and that prompt shouldn't sit behind a running build.
		if keyBytes, err = readKey(ctx, key, rep); err != nil {
			return fail(NeedsAuthKey, err)
		}
	}
	img := o.FromImage
	if img == "" {
		if img, err = image.Name(prof, features, refreshTime(o.Refresh)); err != nil {
			return fail(Invalid, err)
		}
	}
	// Held from the build (or finding the image) until env.json names it: rm and prune
	// leave it alone meanwhile, and a second build of it waits for this one.
	releaseImage, err := store.LockImage(ctx, img)
	if err != nil {
		return fail(Other, err)
	}
	defer releaseImage()
	if o.FromImage == "" {
		if img, err = image.Ensure(ctx, d.VM, rep, prof, features, img, o.DNS, d.CacheDir); err != nil {
			return fail(Other, err)
		}
	}
	e := &store.Env{
		Name: o.Name, Profile: prof.Name, Backend: prof.Backend, Image: img,
		CPUs: o.CPUs, Memory: o.Memory, DNS: o.DNS, Mounts: o.Mounts, Volumes: o.Volumes,
		Agents: o.Agents, Share: o.Share, Tailscale: o.Tailscale, Created: time.Now().UTC(),
		HomeVolume: HomeVolume(o.Name), Desktop: o.Desktop, User: prof.User, NodeID: randomID(),
		Egress: o.Egress, Allow: o.Allow, Secrets: o.Secrets, Protected: o.Protected,
		Project: o.Project, Ports: o.Ports,
	}
	setSteps(e, o.Steps)
	if e.Egress && (prof.Backend != "container" || d.Guard == nil) {
		return fail(Invalid, fmt.Errorf("guarded egress is for Linux environments, with regent's proxy set up"))
	}
	dropGuardedShares(e, rep)
	if prof.Backend == "tart" {
		e.HomeVolume = "" // macOS environments keep their home in the machine
		e.Desktop = true  // macOS has a screen: regent desktop opens it with Screen Relay
		e.DesktopToken = randomID() + randomID() + randomID() + randomID()
	}
	if e.Agents == nil {
		e.Agents = []string{}
	}
	if o.HomeFrom != "" && e.HomeVolume != "" && d.VM.VolumeExists(ctx, e.HomeVolume) {
		return fail(Invalid, fmt.Errorf("a home kept from an earlier %s (%s) exists, and the snapshot's home would replace it: "+
			"choose another name, or delete that home first (container volume rm %s)", o.Name, e.HomeVolume, e.HomeVolume))
	}
	if err := e.Save(); err != nil {
		return fail(Other, err)
	}
	// From here a failure undoes what this create made, so the name is free again and
	// nothing points people at regent rm, which would also delete a home kept from before.
	madeHome := false
	undo := func(err error) (*Result, error) {
		rollback(ctx, d, e, madeHome)
		return fail(Other, err)
	}
	ph := rep.Phase("Environment", "Environment ready", false)
	if e.HomeVolume != "" {
		if madeHome, err = ensureHome(ctx, d, e, ph); err != nil {
			return undo(err)
		}
		if o.HomeFrom != "" {
			hs := ph.Step("Home from the snapshot")
			hs.Start()
			if err := cloneHomeFrom(ctx, d, e.HomeVolume, o.HomeFrom); err != nil {
				hs.Fail("")
				return undo(err)
			}
			hs.Done("")
		}
	}
	if err := runMachine(ctx, d, e, ph); err != nil {
		return undo(err)
	}
	if o.FromImage != "" {
		// A fork: forget the source's tailnet identity, even where the snapshot's system
		// predates the entrypoint doing it.
		g := guest.Guest{VM: d.VM, Name: e.ContainerName(), User: e.GuestUser()}
		if _, err := g.Sh(ctx, `rm -rf ~/.local/share/tailscale ~/.config/regent/tailscale-enrolled "$HOME/Library/Application Support/rex/tailscale"`); err == nil {
			_ = g.RestartRex(ctx)
		}
	}
	res, err := connect(ctx, d, e, keyBytes, key, httpsWait(o.WaitHTTPS), ph, rep, true)
	if err != nil {
		if KindOf(err) != Enroll { // only the tailnet failed: the environment works over ssh
			rollback(ctx, d, e, madeHome)
			return res, wrap("create", o.Name, err)
		}
		err = wrap("create", o.Name, err)
	}
	// A fork's system already ran the provision commands.
	return withSteps(ctx, "create", d, e, o.FromImage == "", true, rep, res, err)
}

// rollback undoes a failed create: the machine, its registrations and metadata, and the
// home volume if the create made it (never one kept from before). It runs even after
// Ctrl-C, with its own time limit.
func rollback(ctx context.Context, d Deps, e *store.Env, madeHome bool) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	if _, ok, _ := d.VM.Inspect(ctx, e.ContainerName()); ok {
		_ = d.VM.Delete(ctx, e.ContainerName())
	}
	if madeHome {
		_ = d.VM.DeleteVolume(ctx, e.HomeVolume)
	}
	for _, h := range d.Hosts {
		_ = h.Remove(ctx, e.Name)
	}
	if d.SSH != nil {
		_ = d.SSH.Remove(e.Name)
	}
	_ = store.Remove(e.Name)
}

// HomeVolume names an environment's persistent home volume.
func HomeVolume(name string) string { return store.ContainerName(name) + "-home" }

// ensureHome creates the home volume, or reuses one kept by rm --keep-home; made says
// which.
func ensureHome(ctx context.Context, d Deps, e *store.Env, ph progress.Phase) (made bool, err error) {
	st := ph.Step("Home volume " + e.HomeVolume)
	st.Start()
	if d.VM.VolumeExists(ctx, e.HomeVolume) {
		st.Done("kept from before")
		return false, nil
	}
	if err := d.VM.CreateVolume(ctx, e.HomeVolume); err != nil {
		st.Fail("")
		return false, err
	}
	st.Done("new")
	return true, nil
}

// runMachine creates and starts the environment's machine from e (image, resources,
// mounts and home volume).
func runMachine(ctx context.Context, d Deps, e *store.Env, ph progress.Phase) error {
	pub, err := d.SSH.Keygen(ctx, e.Name)
	if err != nil {
		return err
	}
	volumes := append([]string(nil), e.Volumes...)
	if e.HomeVolume != "" {
		volumes = append(volumes, e.HomeVolume+":/home/regent")
	}
	shared := share.WithGit(e.Share) // the git identity goes to every environment
	if e.Egress {
		// A guarded environment holds no tokens: only the git identity (a name and an
		// email) goes in. Its API keys come through the proxy (regent secret).
		shared = share.WithGit(nil)
	}
	if err := share.Ensure(shared); err != nil {
		return err
	}
	shareEnv, shareVolumes := share.GuestAt(shared, shareRoot(e))
	volumes = append(volumes, shareVolumes...)
	runEnv := map[string]string{
		"REGENT_AUTHORIZED_KEY": pub,
		"REGENT_TS_HOSTNAME":    e.ContainerName(),
		"REGENT_TS_TAGS":        strings.Join(Tags, " "),
	}
	for k, v := range shareEnv {
		runEnv[k] = v
	}
	if e.Backend == "tart" && e.DesktopToken != "" { // macOS: Screen Relay's token
		runEnv["REGENT_DESKTOP_TOKEN"] = e.DesktopToken
	}
	if e.NodeID != "" {
		runEnv["REGENT_NODE_ID"] = e.NodeID
	}
	network := ""
	if e.Egress {
		if d.Guard == nil {
			return errors.New("guarded egress needs regent's proxy (regent egress setup)")
		}
		network = d.Guard.Network
		if d.Guard.Sync != nil {
			if err := d.Guard.Sync(); err != nil {
				return err
			}
		}
		runEnv["REGENT_PROXY"] = d.Guard.ProxyURL
		runEnv["REGENT_PROXY_CA"] = d.Guard.CAPEM
		var ph []string
		for _, s := range e.Secrets {
			if v, ok := d.Guard.Placeholders[s]; ok {
				ph = append(ph, v)
			}
		}
		if len(ph) > 0 {
			runEnv["REGENT_SECRET_ENV"] = strings.Join(ph, ";")
		}
	}
	st := ph.Step("Start " + e.ContainerName())
	st.Start()
	err = d.VM.Run(ctx, vm.RunSpec{
		Name: e.ContainerName(), Image: e.Image, CPUs: e.CPUs, Memory: e.Memory, DNS: e.DNS,
		// The default MTU (1280) is below what Tailscale's WireGuard packets need (1360).
		MTU:     1500,
		Network: network,
		Env:     runEnv,
		Labels:  map[string]string{"dev.regent.name": e.Name, "dev.regent.profile": e.Profile},
		Volumes: volumes,
	})
	if err != nil {
		st.Fail("")
		return err
	}
	st.Done("")
	return nil
}

// ResetOptions change what Reset does.
type ResetOptions struct {
	// Wipe also replaces the home volume: logins, history and files are lost, and the
	// environment joins the tailnet again as a new device.
	Wipe bool
	// Agents, when set, replaces the environment's agents.
	Agents *[]string
	// Share, when set, replaces the environment's shared items.
	Share *[]string
	// Desktop, when set, adds or removes the Linux desktop add-on.
	Desktop *bool
	// Image and HomeFrom restore a snapshot: the machine starts from Image (no build) and
	// the home volume becomes a copy of the file HomeFrom.
	Image    string
	HomeFrom string
	// Egress, Allow and Secrets, when set, change the environment's guard.
	Egress  *bool
	Allow   *[]string
	Secrets *[]string
	// WaitHTTPS: see CreateOptions.
	WaitHTTPS bool
	// Refresh builds a new image without the build cache (image.Name).
	Refresh bool
	// Steps, when set, replaces the project's commands (regent.toml read again).
	Steps *Steps
}

// Reset recreates an environment's machine from a fresh image: the system goes back to
// the profile, with the current agents (or new ones), while the home volume, and with it
// logins, history and the tailnet identity, stays.
func Reset(ctx context.Context, d Deps, name string, o ResetOptions, rep progress.Reporter) (*Result, error) {
	fail := func(k Kind, err error) (*Result, error) {
		return nil, &Error{Op: "reset", Env: name, Kind: k, Err: err}
	}
	release, err := lockExisting(ctx, name)
	if err != nil {
		return nil, &Error{Op: "reset", Env: name, Kind: Other, Err: err}
	}
	defer release()
	e, err := load("reset", name)
	if err != nil {
		return nil, err
	}
	// A plain reset keeps the home; a wipe or a snapshot's home would replace it.
	if e.Protected && (o.Wipe || o.Image != "" || o.HomeFrom != "") {
		return fail(Protected, nil)
	}
	d = d.forEnv(e)
	if !d.VM.Ready(ctx) {
		return fail(BackendDown, nil)
	}
	if e.HomeVolume == "" && !o.Wipe && o.Image == "" {
		return fail(NoHome, nil)
	}
	if o.Agents != nil {
		e.Agents = *o.Agents
	}
	if o.Share != nil {
		e.Share = *o.Share
	}
	if o.Desktop != nil {
		e.Desktop = *o.Desktop
	}
	if o.Egress != nil {
		e.Egress = *o.Egress
	}
	dropGuardedShares(e, rep)
	if o.Allow != nil {
		e.Allow = *o.Allow
	}
	if o.Secrets != nil {
		e.Secrets = *o.Secrets
	}
	if e.Backend == "tart" && e.DesktopToken == "" {
		e.DesktopToken = randomID() + randomID() + randomID() + randomID()
	}
	if o.Steps != nil {
		setSteps(e, *o.Steps)
	}
	prof, err := profiles.Get(e.Profile)
	if err != nil {
		return fail(Invalid, err)
	}
	// A macOS environment's Desktop is its own screen, not the Linux add-on (as in Create).
	features, err := profiles.Resolve(addOns(e.Agents, e.Desktop && e.Backend != "tart"))
	if err != nil {
		return fail(Invalid, err)
	}
	// A wiped home loses the tailnet identity: the environment joins again.
	var key KeySource
	var keyBytes []byte
	if o.Wipe && e.Tailscale {
		var ok bool
		if key, ok = d.FindKey(ctx); !ok {
			return fail(NeedsAuthKey, nil)
		}
		if keyBytes, err = readKey(ctx, key, rep); err != nil {
			return fail(NeedsAuthKey, err)
		}
	}
	img := o.Image // restore: the snapshot's system
	if img == "" {
		if img, err = image.Name(prof, features, refreshTime(o.Refresh)); err != nil {
			return fail(Invalid, err)
		}
		// A plain reset keeps a refreshed image of the same setup rather than going back to
		// the older cached one.
		if !o.Refresh && strings.HasPrefix(normImage(e.Image), img+"-r") && d.VM.ImageExists(ctx, e.Image) {
			img = e.Image
		}
	}
	releaseImage, err := store.LockImage(ctx, img) // as in Create
	if err != nil {
		return fail(Other, err)
	}
	defer releaseImage()
	if o.Image == "" {
		if img, err = image.Ensure(ctx, d.VM, rep, prof, features, img, e.DNS, d.CacheDir); err != nil {
			return fail(Other, err)
		}
	}

	ph := rep.Phase("Environment", "Environment ready", false)
	st := ph.Step("Remove the old machine")
	st.Start()
	if _, ok, _ := d.VM.Inspect(ctx, e.ContainerName()); ok {
		if err := d.VM.Delete(ctx, e.ContainerName()); err != nil {
			st.Fail("")
			return fail(Other, err)
		}
	}
	st.Done("")
	// The new machine has new host keys. Forget the old one, or every ssh check fails
	// verification, and the guest's sshd then penalizes the Mac's address
	// (PerSourcePenalties) and resets every connection from it for a while.
	d.SSH.ForgetHostKey(name)
	if o.Wipe {
		if e.Tailscale && d.Devices != nil {
			ds := ph.Step("Delete tailnet device")
			ds.Start()
			if dev, err := deviceOf(ctx, d.Devices, e); err == nil && dev != nil {
				if err := d.Devices.DeleteDevice(ctx, dev.ID); err != nil {
					ds.Fail(err.Error())
				} else {
					ds.Done(dev.Name)
				}
			} else {
				ds.Skip("not in the tailnet")
			}
		}
		e.TailnetName, e.TailnetURL = "", ""
		if e.HomeVolume != "" && d.VM.VolumeExists(ctx, e.HomeVolume) {
			ws := ph.Step("Wipe home")
			ws.Start()
			if err := d.VM.DeleteVolume(ctx, e.HomeVolume); err != nil {
				ws.Fail("")
				return fail(Other, err)
			}
			ws.Done("")
		}
		if e.Backend != "tart" {
			e.HomeVolume = HomeVolume(name)
		}
	}
	oldImage := e.Image
	e.Image = img
	if err := e.Save(); err != nil {
		return fail(Other, err)
	}
	if e.HomeVolume != "" {
		if _, err := ensureHome(ctx, d, e, ph); err != nil {
			return fail(Other, err)
		}
		if o.HomeFrom != "" {
			hs := ph.Step("Home from the snapshot")
			hs.Start()
			if err := cloneHomeFrom(ctx, d, e.HomeVolume, o.HomeFrom); err != nil {
				hs.Fail("")
				return fail(Other, err)
			}
			hs.Done("")
		}
	}
	if err := runMachine(ctx, d, e, ph); err != nil {
		return fail(Other, err)
	}
	if oldImage != "" && oldImage != img && !d.KeepImages {
		deleteUnusedImage(ctx, d, oldImage, ph.Step("Delete the old image "+oldImage))
	}
	res, err := connect(ctx, d, e, keyBytes, key, httpsWait(o.WaitHTTPS), ph, rep, true)
	if err != nil {
		err = wrap("reset", name, err)
	}
	// A snapshot's system already ran the provision commands.
	return withSteps(ctx, "reset", d, e, o.Image == "", true, rep, res, err)
}

// deleteUnusedImage deletes image when no environment or snapshot uses it and no create
// holds it, reporting on st. A failure doesn't fail the caller: regent prune tries again.
func deleteUnusedImage(ctx context.Context, d Deps, image string, st progress.Step) {
	deleteUnusedImageExcept(ctx, d, image, "", st)
}

// deleteUnusedImageExcept is deleteUnusedImage, not counting environment except (one
// being removed).
func deleteUnusedImageExcept(ctx context.Context, d Deps, image, except string, st progress.Step) {
	sn, ok := d.VM.(Snapshotter)
	if !ok {
		return
	}
	st.Start()
	release, free := store.TryLockImage(image)
	if !free {
		st.Skip("a create is using it")
		return
	}
	defer release()
	switch {
	case ImageInUse(image, except):
		st.Skip("still in use")
	default:
		if err := sn.DeleteImage(ctx, image); err != nil {
			st.Fail(err.Error())
			return
		}
		st.Done("nothing uses it now")
	}
}

// Start starts a stopped environment and makes it reachable again (its IP changes).
func Start(ctx context.Context, d Deps, name string, waitHTTPS bool, rep progress.Reporter) (*Result, error) {
	release, err := lockExisting(ctx, name)
	if err != nil {
		return nil, &Error{Op: "start", Env: name, Kind: Other, Err: err}
	}
	defer release()
	return start(ctx, d, name, waitHTTPS, true, rep)
}

// Wake is Start for a connection that's waiting (regent ssh-proxy): the project's boot
// commands run, as on any start, but not its ready check, which could take longer than
// the connection waits. A failing boot command is a Project error; the machine runs.
func Wake(ctx context.Context, d Deps, name string) (*Result, error) {
	release, err := lockExisting(ctx, name)
	if err != nil {
		return nil, &Error{Op: "start", Env: name, Kind: Other, Err: err}
	}
	defer release()
	return start(ctx, d, name, false, false, progress.Nop{})
}

// start is Start for a caller that holds name's lock; ready runs the project's ready
// check.
func start(ctx context.Context, d Deps, name string, waitHTTPS, ready bool, rep progress.Reporter) (*Result, error) {
	e, err := load("start", name)
	if err != nil {
		return nil, err
	}
	d = d.forEnv(e)
	if !d.VM.Ready(ctx) {
		return nil, &Error{Op: "start", Env: name, Kind: BackendDown}
	}
	info, ok, err := d.VM.Inspect(ctx, e.ContainerName())
	if err != nil {
		return nil, &Error{Op: "start", Env: name, Err: err}
	}
	if !ok {
		return nil, &Error{Op: "start", Env: name, Kind: Gone}
	}
	ph := rep.Phase("Environment", "Environment ready", false)
	if info.State != "running" {
		st := ph.Step("Start " + e.ContainerName())
		st.Start()
		if err := checkMacSlots(ctx, d.VM); err != nil {
			return nil, &Error{Op: "start", Env: name, Err: err}
		}
		if err := d.VM.Start(ctx, e.ContainerName()); err != nil {
			st.Fail("")
			return nil, &Error{Op: "start", Env: name, Err: err}
		}
		st.Done("")
	}
	var key KeySource
	if e.Tailscale {
		key, _ = d.FindKey(ctx) // only needed if the guest never joined
	}
	res, err := connect(ctx, d, e, nil, key, httpsWait(waitHTTPS), ph, rep, false)
	if err != nil {
		err = wrap("start", name, err)
	}
	if info.State == "running" {
		return res, err // already booted: its boot commands ran then
	}
	return withSteps(ctx, "start", d, e, false, ready, rep, res, err)
}

func httpsWait(wait bool) time.Duration {
	if wait {
		return fullHTTPS
	}
	return quickHTTPS
}

func load(op, name string) (*store.Env, error) {
	e, err := store.Load(name)
	if errors.Is(err, store.ErrNotFound) {
		return nil, &Error{Op: op, Env: name, Kind: NotFound}
	}
	if err != nil {
		return nil, &Error{Op: op, Env: name, Err: err}
	}
	return e, nil
}

func wrap(op, name string, err error) error {
	var e *Error
	if errors.As(err, &e) {
		return err
	}
	return &Error{Op: op, Env: name, Err: err}
}

// connect makes a running environment reachable: ssh entry for its current IP, tailnet
// enrollment if needed, then its entry in each integration (Rex, herdr). The ssh, tailnet
// and agent steps run concurrently; the integrations come once they're done.
// keyBytes is the auth key when already read; otherwise key is read only if the guest
// hasn't joined yet.
func connect(ctx context.Context, d Deps, e *store.Env, keyBytes []byte, key KeySource, httpsTimeout time.Duration, envPhase progress.Phase, rep progress.Reporter, checkAgents bool) (*Result, error) {
	g := guest.Guest{VM: d.VM, Name: e.ContainerName(), User: e.GuestUser()}
	res := &Result{Env: e}

	// Declare every step up front so displays keep a stable order.
	sshStep := envPhase.Step("Connect over ssh")
	var joinStep, httpsStep progress.Step
	hostSteps := make([]progress.Step, len(d.Hosts))
	if e.Tailscale || len(d.Hosts) > 0 {
		net := rep.Phase("Network", "Reachable", false)
		if e.Tailscale {
			joinStep = net.Step("Join tailnet")
			httpsStep = net.Step("Tailnet HTTPS certificate")
		}
		for i, h := range d.Hosts {
			hostSteps[i] = net.Step("Register " + h.Noun())
		}
	}
	var agentStep progress.Step
	if checkAgents && len(e.Agents) > 0 {
		agentStep = rep.Step("Check agents")
	}

	var wg sync.WaitGroup
	errs := make([]error, 3)
	wg.Add(1)
	go func() { defer wg.Done(); errs[0] = connectSSH(ctx, d, e, sshStep, rep) }()
	if e.Tailscale {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[1] = joinTailnet(ctx, g, e, keyBytes, key, httpsTimeout, joinStep, httpsStep)
		}()
	}
	if agentStep != nil {
		wg.Add(1)
		go func() { defer wg.Done(); res.Versions = checkVersions(ctx, g, e, agentStep) }()
	}
	wg.Wait()
	if errs[0] != nil {
		return nil, errs[0]
	}
	// A tailnet failure leaves the environment usable over ssh: register that, then report.
	netErr := errs[1]
	if errors.Is(netErr, errHTTPSPending) {
		res.HTTPSPending, netErr = true, nil
	}

	if e.TailnetURL != "" {
		res.Endpoints = append(res.Endpoints, e.TailnetURL)
	}
	res.Endpoints = append(res.Endpoints, "ssh://"+e.ContainerName())
	// The integrations are conveniences: one that fails leaves the environment usable (over
	// ssh, and from the others), so it's reported, not fatal.
	for i, h := range d.Hosts {
		st := hostSteps[i]
		st.Start()
		hctx, cancel := context.WithTimeout(ctx, time.Minute)
		err := h.Add(hctx, e, res.Endpoints)
		cancel()
		if err != nil {
			st.Fail(oneLine(err.Error()))
			continue
		}
		st.Done(e.Name)
	}
	if netErr != nil {
		return res, netErr
	}
	return res, nil
}

func connectSSH(ctx context.Context, d Deps, e *store.Env, st progress.Step, rep progress.Reporter) error {
	st.Start()
	ip, err := waitIP(ctx, d.VM, e.ContainerName(), 15*time.Second)
	if err != nil {
		st.Fail("")
		return err
	}
	if added, err := d.SSH.EnsureInclude(); err != nil {
		st.Fail("")
		return err
	} else if added {
		rep.Logf("Added an Include line to the top of ~/.ssh/config (backup: ~/.ssh/config.before-regent)")
	}
	if err := d.SSH.Write(e, ip); err != nil {
		st.Fail("")
		return err
	}
	st.Detail("waiting for sshd at " + ip)
	if err := d.SSH.WaitReady(ctx, e.ContainerName(), 30*time.Second); err != nil {
		st.Fail("")
		return err
	}
	st.Done(ip)
	return nil
}

func joinTailnet(ctx context.Context, g guest.Guest, e *store.Env, keyBytes []byte, key KeySource, httpsTimeout time.Duration, join, https progress.Step) error {
	join.Start()
	join.Detail("waiting for Rex in the guest")
	if err := g.WaitRex(ctx, 30*time.Second); err != nil {
		join.Fail("")
		return err
	}
	if g.Enrolled(ctx) {
		join.Done("already joined")
		if st, err := g.Status(ctx); err == nil && st != nil && st.DNSName != "" && e.TailnetName != st.DNSName {
			e.TailnetName = st.DNSName
			_ = e.Save()
		}
	} else {
		if keyBytes == nil {
			if key == nil {
				join.Fail("no auth key")
				return &Error{Op: "join tailnet", Env: e.Name, Kind: NeedsAuthKey}
			}
			join.Detail("reading the auth key from " + key.String() + "; approve it there if asked")
			var err error
			if keyBytes, err = readAll(ctx, key); err != nil {
				join.Fail("")
				return &Error{Op: "join tailnet", Env: e.Name, Kind: NeedsAuthKey, Err: err}
			}
		}
		join.Detail("enrolling")
		if err := g.Enroll(ctx, e.ContainerName(), Tags, bytes.NewReader(keyBytes)); err != nil {
			join.Fail("")
			return &Error{Op: "join tailnet", Env: e.Name, Kind: Enroll, Err: err}
		}
		// Restart only once the node is logged in, or the restarted server starts over
		// without an identity.
		join.Detail("waiting for the tailnet login")
		if err := g.WaitOnline(ctx, 60*time.Second); err != nil {
			join.Fail("")
			return &Error{Op: "join tailnet", Env: e.Name, Kind: Enroll, Err: err}
		}
		if st, err := g.Status(ctx); err == nil && st != nil && st.DNSName != "" {
			e.TailnetName = st.DNSName
			if err := e.Save(); err != nil {
				join.Fail("")
				return err
			}
		}
		join.Detail("restarting Rex in the guest")
		if err := g.RestartRex(ctx); err != nil {
			join.Fail("")
			return &Error{Op: "join tailnet", Env: e.Name, Kind: Enroll, Err: err}
		}
		time.Sleep(500 * time.Millisecond) // let the old server exit before probing
		if err := g.WaitRex(ctx, 30*time.Second); err != nil {
			join.Fail("")
			return &Error{Op: "join tailnet", Env: e.Name, Kind: Enroll, Err: err}
		}
		join.Done(strings.Join(Tags, ","))
	}
	https.Start()
	st, err := g.WaitHTTPS(ctx, httpsTimeout, https.Detail)
	if err != nil {
		if errors.Is(err, guest.ErrHTTPSTimeout) {
			https.Skip("pending; Rex uses ssh until it's issued")
			e.TailnetURL = ""
			return errHTTPSPending
		}
		https.Fail("")
		return err
	}
	https.Done(st.DNSName)
	e.TailnetURL = "https://" + st.DNSName
	return e.Save()
}

// errHTTPSPending is joinTailnet's way of saying "joined, certificate still coming".
var errHTTPSPending = errors.New("tailnet HTTPS certificate pending")

// readKey reads the auth key as a visible step.
func readKey(ctx context.Context, key KeySource, rep progress.Reporter) ([]byte, error) {
	st := rep.Step("Read Tailscale auth key")
	st.Start()
	st.Detail("from " + key.String() + "; approve it there if asked")
	b, err := readAll(ctx, key)
	if err != nil {
		st.Fail("")
		return nil, err
	}
	st.Done(key.String())
	return b, nil
}

func readAll(ctx context.Context, key KeySource) ([]byte, error) {
	r, err := key.Open(ctx)
	if err != nil {
		return nil, fmt.Errorf("auth key from %s: %w", key, err)
	}
	b, err := io.ReadAll(r)
	if cerr := r.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, fmt.Errorf("auth key from %s: %w", key, err)
	}
	b = bytes.TrimSpace(b)
	if len(b) == 0 {
		return nil, fmt.Errorf("the auth key from %s is empty (was the password manager locked, or the prompt dismissed?)", key)
	}
	return b, nil
}

func checkVersions(ctx context.Context, g guest.Guest, e *store.Env, st progress.Step) []AgentVersion {
	st.Start()
	feats, err := profiles.Resolve(e.Agents)
	if err != nil {
		st.Fail(err.Error())
		return nil
	}
	var ids []string
	cmds := map[string]string{}
	names := map[string]string{}
	for _, f := range feats {
		if !f.Hidden {
			ids = append(ids, f.ID)
			cmds[f.ID], names[f.ID] = f.Version, f.Name
		}
	}
	vs, err := g.Versions(ctx, ids, cmds)
	if err != nil {
		st.Fail(err.Error())
		return nil
	}
	var out []AgentVersion
	bad := 0
	for _, v := range vs {
		if !v.OK {
			bad++
		}
		out = append(out, AgentVersion{Name: names[v.ID], Output: v.Output, OK: v.OK})
	}
	if bad > 0 {
		st.Fail(fmt.Sprintf("%d not working", bad))
	} else {
		st.Done(fmt.Sprintf("%d ready", len(out)))
	}
	return out
}

func waitIP(ctx context.Context, b vm.Backend, name string, timeout time.Duration) (string, error) {
	deadline := time.Now().Add(timeout)
	for {
		if info, ok, _ := b.Inspect(ctx, name); ok && info.IP != "" {
			return info.IP, nil
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("%s has no IP address after %s", name, timeout)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// AwaitHTTPS waits for the tailnet certificate of a running environment and then puts
// the https endpoint in front of ssh in its Rex host. It's meant to run in the
// background after Create or Start returned with HTTPSPending.
func AwaitHTTPS(ctx context.Context, d Deps, name string, timeout time.Duration) error {
	e, err := load("tailnet", name)
	if err != nil {
		return err
	}
	d = d.forEnv(e)
	g := guest.Guest{VM: d.VM, Name: e.ContainerName(), User: e.GuestUser()}
	st, err := g.WaitHTTPS(ctx, timeout, nil)
	if err != nil {
		return &Error{Op: "tailnet", Env: name, Err: err}
	}
	// Reload: the environment may have been removed while we waited.
	if e, err = load("tailnet", name); err != nil {
		return err
	}
	e.TailnetURL = "https://" + st.DNSName
	if err := e.Save(); err != nil {
		return &Error{Op: "tailnet", Env: name, Err: err}
	}
	var errs []error
	for _, h := range d.Hosts {
		errs = append(errs, h.Add(ctx, e, []string{e.TailnetURL, "ssh://" + e.ContainerName()}))
	}
	return errors.Join(errs...)
}

// Stop stops an environment. Its disk, Rex sessions and tailnet node are kept.
func Stop(ctx context.Context, d Deps, name string, rep progress.Reporter) error {
	release, err := lockExisting(ctx, name)
	if err != nil {
		return &Error{Op: "stop", Env: name, Kind: Other, Err: err}
	}
	defer release()
	e, err := load("stop", name)
	if err != nil {
		return err
	}
	d = d.forEnv(e)
	st := rep.Step("Stop " + e.ContainerName())
	st.Start()
	if err := d.VM.Stop(ctx, e.ContainerName()); err != nil {
		st.Fail("")
		return &Error{Op: "stop", Env: name, Err: err}
	}
	st.Done("")
	return nil
}

// SetProtected turns an environment's protection on or off. A protected environment can't
// be removed, wiped or restored to a snapshot until it's turned off again.
func SetProtected(ctx context.Context, name string, on bool) error {
	release, err := lockExisting(ctx, name)
	if err != nil {
		return &Error{Op: "protect", Env: name, Err: err}
	}
	defer release()
	e, err := load("protect", name)
	if err != nil {
		return err
	}
	if e.Protected == on {
		return nil
	}
	e.Protected = on
	if err := e.Save(); err != nil {
		return &Error{Op: "protect", Env: name, Err: err}
	}
	return nil
}

// Removed reports what Remove did.
type Removed struct {
	Env           *store.Env
	LoggedOut     bool // signed out without an OAuth client (the device stays listed)
	DeviceDeleted bool // removed from the tailnet through the API
}

// deviceOf finds an environment's tailnet device: by its recorded name, else by host
// name. Only devices carrying regent's tag qualify, so nothing else can ever match.
func deviceOf(ctx context.Context, api Devices, e *store.Env) (*tailnet.Device, error) {
	devs, err := api.Devices(ctx)
	if err != nil {
		return nil, err
	}
	for _, dv := range devs {
		if !hasAll(dv, Tags) {
			continue
		}
		if (e.TailnetName != "" && dv.Name == e.TailnetName) || (e.TailnetName == "" && dv.Hostname == e.ContainerName()) {
			return &dv, nil
		}
	}
	return nil, nil
}

func hasAll(d tailnet.Device, tags []string) bool {
	for _, t := range tags {
		if !d.HasTag(t) {
			return false
		}
	}
	return true
}

// Orphans returns tailnet devices with regent's tag that belong to no environment regent
// knows: leftovers of environments removed without the API, or of failed creates.
func Orphans(ctx context.Context, d Deps) ([]tailnet.Device, error) {
	if d.Devices == nil {
		return nil, errors.New("no Tailscale OAuth client configured")
	}
	envs, err := store.List()
	if err != nil {
		return nil, err
	}
	names, hosts := map[string]bool{}, map[string]bool{}
	for _, e := range envs {
		// A recreated environment's old device keeps the host name but gets a -1 name, so
		// match by host name only while the device name isn't known yet.
		if e.TailnetName != "" {
			names[e.TailnetName] = true
		} else {
			hosts[e.ContainerName()] = true
		}
	}
	devs, err := d.Devices.Devices(ctx)
	if err != nil {
		return nil, err
	}
	var out []tailnet.Device
	for _, dv := range devs {
		if !hasAll(dv, Tags) || names[dv.Name] || hosts[dv.Hostname] {
			continue
		}
		out = append(out, dv)
	}
	return out, nil
}

// Remove deletes an environment's machine, home volume (unless keepHome), Rex host, ssh
// entry, keys and state. A kept home is reused by a later create with the same name.
func Remove(ctx context.Context, d Deps, name string, keepHome bool, rep progress.Reporter) (*Removed, error) {
	release, err := lockExisting(ctx, name)
	if err != nil {
		return nil, &Error{Op: "rm", Env: name, Kind: Other, Err: err}
	}
	defer release()
	e, err := load("rm", name)
	if err != nil {
		return nil, err
	}
	if e.Protected {
		return nil, &Error{Op: "rm", Env: name, Kind: Protected}
	}
	d = d.forEnv(e)
	out := &Removed{Env: e}
	// With the backend down, rm can't tell a missing machine from one it can't see: it
	// would forget an environment whose machine and home still exist.
	if !d.VM.Ready(ctx) {
		return nil, &Error{Op: "rm", Env: name, Kind: BackendDown}
	}
	info, exists, err := d.VM.Inspect(ctx, e.ContainerName())
	if err != nil {
		return nil, &Error{Op: "rm", Env: name, Err: err}
	}
	if e.Tailscale && d.Devices != nil {
		st := rep.Step("Delete tailnet device")
		st.Start()
		dev, err := deviceOf(ctx, d.Devices, e)
		switch {
		case err != nil:
			st.Fail(err.Error())
		case dev == nil:
			st.Skip("not in the tailnet")
			out.DeviceDeleted = true
		default:
			if err := d.Devices.DeleteDevice(ctx, dev.ID); err != nil {
				st.Fail(err.Error())
			} else {
				out.DeviceDeleted = true
				st.Done(dev.Name)
			}
		}
	} else if e.Tailscale {
		st := rep.Step("Sign out of the tailnet")
		st.Start()
		g := guest.Guest{VM: d.VM, Name: e.ContainerName(), User: e.GuestUser()}
		if exists && info.State == "running" && g.Logout(ctx) == nil {
			out.LoggedOut = true
			st.Done("")
		} else {
			st.Skip("not running")
		}
	}
	st := rep.Step("Delete " + e.ContainerName())
	st.Start()
	if exists {
		if err := d.VM.Delete(ctx, e.ContainerName()); err != nil {
			st.Fail("")
			return nil, &Error{Op: "rm", Env: name, Err: err}
		}
	}
	st.Done("")
	if e.HomeVolume != "" && !keepHome && d.VM.VolumeExists(ctx, e.HomeVolume) {
		hs := rep.Step("Delete home " + e.HomeVolume)
		hs.Start()
		if err := d.VM.DeleteVolume(ctx, e.HomeVolume); err != nil {
			hs.Fail("")
			return nil, &Error{Op: "rm", Env: name, Err: err}
		}
		hs.Done("")
	}
	if !d.KeepImages && e.Image != "" && !ImageInUse(e.Image, name) {
		// Once its metadata is gone below, ImageInUse would no longer see this environment;
		// deleteUnusedImage checks for every other user, and leaves an image a create holds.
		deleteUnusedImageExcept(ctx, d, e.Image, name, rep.Step("Delete image "+e.Image))
	}
	var nouns []string
	for _, h := range d.Hosts {
		nouns = append(nouns, h.Noun())
	}
	st = rep.Step("Remove " + strings.Join(append(nouns, "ssh config and keys"), ", "))
	st.Start()
	for _, h := range d.Hosts {
		_ = h.Remove(ctx, name)
	}
	if err := d.SSH.Remove(name); err != nil {
		st.Fail("")
		return nil, &Error{Op: "rm", Env: name, Err: err}
	}
	if err := store.Remove(name); err != nil {
		st.Fail("")
		return nil, &Error{Op: "rm", Env: name, Err: err}
	}
	st.Done("")
	return out, nil
}

// Row is an environment with its live machine state.
type Row struct {
	Name       string    `json:"name"`
	State      string    `json:"state"` // running, stopped, ..., or missing
	IP         string    `json:"ip,omitempty"`
	Profile    string    `json:"profile"`
	Agents     []string  `json:"agents"`
	Tailscale  bool      `json:"tailscale"`
	TailnetURL string    `json:"tailnet_url,omitempty"`
	CPUs       int       `json:"cpus"`
	Memory     string    `json:"memory"`
	Image      string    `json:"image"`
	Mounts     []string  `json:"mounts"`
	Desktop    bool      `json:"desktop"`
	Created    time.Time `json:"created"`
	// DesktopPort is the local port its desktop is forwarded to (0: never opened).
	DesktopPort int `json:"desktop_port,omitempty"`
	// Outdated: its image isn't the one this regent builds for its setup (an older regent
	// built it); regent reset moves it to the new one.
	Outdated bool `json:"outdated"`
	// Protected: rm, reset --wipe and snapshot restore refuse it.
	Protected bool `json:"protected"`
	// Project is the regent.toml it was made from.
	Project string `json:"project,omitempty"`
	// AutoPorts: its listening ports are forwarded to this Mac as they open; Ports are the
	// ones forwarded now (http://localhost:PORT).
	AutoPorts bool  `json:"auto_ports"`
	Ports     []int `json:"ports,omitempty"`
}

// List returns every environment regent knows, with live state.
func List(ctx context.Context, d Deps) ([]Row, error) {
	rows, envs, err := saved()
	if err != nil {
		return nil, err
	}
	// Each machine is asked at once: the slowest one sets the time, not their sum.
	var wg sync.WaitGroup
	for i, e := range envs {
		rows[i].State = "missing"
		if b := d.backend(e.Backend); b != nil {
			wg.Add(1)
			go func(i int, b vm.Backend, name string) {
				defer wg.Done()
				if info, ok, _ := b.Inspect(ctx, name); ok {
					rows[i].State, rows[i].IP = info.State, info.IP
				}
			}(i, b, e.ContainerName())
		}
	}
	wg.Wait()
	for i, e := range envs {
		if rows[i].State == "running" && e.Ports == "auto" {
			if st, ok := portfwd.Load(e.Name); ok {
				rows[i].Ports = st.Forwarded
			}
		}
	}
	// "missing" is only true if the backend answered: a machine looks missing too when its
	// backend can't be reached (container's services stopped, a sandbox), and then it's
	// unknown.
	ready := map[vm.Backend]bool{}
	for i, e := range envs {
		if rows[i].State != "missing" {
			continue
		}
		b := d.backend(e.Backend)
		r, ok := b.(interface{ Ready(context.Context) bool })
		if !ok {
			continue
		}
		up, asked := ready[b]
		if !asked {
			up = r.Ready(ctx)
			ready[b] = up
		}
		if !up {
			rows[i].State = "unknown"
		}
	}
	return rows, nil
}

// Saved is the environments as regent saved them, without asking their machines: State
// and IP are empty. It's instant, for showing the list while List runs.
func Saved() ([]Row, error) {
	rows, _, err := saved()
	return rows, err
}

func saved() ([]Row, []*store.Env, error) {
	envs, err := store.List()
	if err != nil {
		return nil, nil, err
	}
	rows := make([]Row, len(envs))
	for i, e := range envs {
		r := Row{Name: e.Name, Profile: e.Profile, Agents: e.Agents, Tailscale: e.Tailscale,
			TailnetURL: e.TailnetURL, CPUs: e.CPUs, Memory: e.Memory, Image: e.Image, Mounts: e.Mounts, Desktop: e.Desktop, Created: e.Created, DesktopPort: e.DesktopPort,
			Protected: e.Protected, Project: e.Project, AutoPorts: e.Ports == "auto"}
		if r.Agents == nil {
			r.Agents = []string{}
		}
		if r.Mounts == nil {
			r.Mounts = []string{}
		}
		r.Outdated = ImageOutdated(e)
		rows[i] = r
	}
	return rows, envs, nil
}

// oneLine is the first line of s, for a step's failure detail.
func oneLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}

// FindKey adapts tailnet.Find to Deps.FindKey.
func FindKey(ctx context.Context) (KeySource, bool) {
	s, ok := tailnet.Find(ctx)
	if !ok {
		return nil, false
	}
	return s, true
}

// addOns is the image's add-ons: the agents, plus the desktop when chosen.
func addOns(agents []string, desktop bool) []string {
	ids := append([]string(nil), agents...)
	if desktop {
		ids = append(ids, "desktop")
	}
	return ids
}

// backend is the VM backend for a profile's or environment's backend name.
func (d Deps) backend(name string) vm.Backend {
	if name == "tart" {
		return d.Mac
	}
	return d.VM
}

// forEnv is d with VM set to e's backend.
func (d Deps) forEnv(e *store.Env) Deps {
	d.VM = d.backend(e.Backend)
	return d
}

// shareRoot is where shared items are mounted in e's guest: tart mounts --dir shares in
// /Volumes/My Shared Files (macOS's root volume is read-only).
func shareRoot(e *store.Env) string {
	if e.Backend == "tart" {
		return "/Volumes/My Shared Files"
	}
	return share.GuestRoot
}

// ErrMacLimit means Apple's limit of running macOS VMs is reached.
var ErrMacLimit = errors.New("two macOS VMs are already running on this Mac, Apple's limit")

// checkMacSlots refuses to start another macOS VM past Apple's limit of two.
func checkMacSlots(ctx context.Context, b vm.Backend) error {
	c, ok := b.(interface {
		Running(context.Context) (int, error)
	})
	if !ok {
		return nil
	}
	if n, err := c.Running(ctx); err == nil && n >= 2 {
		return ErrMacLimit
	}
	return nil
}

func randomID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return fmt.Sprintf("%x", b)
}

// Guard is what guarded environments get from regent's egress proxy.
type Guard struct {
	Network      string            // the host-only network
	ProxyURL     string            // http://gateway:port
	CAPEM        string            // the proxy's CA, for the guest to trust
	Placeholders map[string]string // secret name → "ENV=placeholder"
	// Sync updates the proxy's rules from regent's state; called before a guarded machine
	// starts, so its tunnel is up in time (the proxy picks rules up within seconds).
	Sync func() error
}

// lockExisting takes name's lock (store.Lock) when name is a valid environment name; an
// invalid one has no lock and fails later as not found.
func lockExisting(ctx context.Context, name string) (func(), error) {
	if store.ValidName(name) != nil {
		return func() {}, nil
	}
	return store.Lock(ctx, name)
}

// dropGuardedShares takes the shared logins off a guarded environment (their tokens would
// sit inside it, where the proxy can't keep them), saying so on rep.
func dropGuardedShares(e *store.Env, rep progress.Reporter) {
	if !e.Egress || len(e.Share) == 0 {
		return
	}
	e.Share = nil
	rep.Step("Shared logins").Skip("not for guarded environments: give API keys with regent secret")
}

func refreshTime(refresh bool) time.Time {
	if refresh {
		return time.Now()
	}
	return time.Time{}
}

// ImageOutdated reports whether e runs an image other than the one this regent builds
// for its profile and add-ons (or a --refresh build of it). An environment restored or
// forked from a snapshot runs the snapshot's image, and isn't counted.
func ImageOutdated(e *store.Env) bool {
	img := normImage(e.Image)
	if img == "" || strings.HasPrefix(img, "regent/snapshot:") || strings.HasPrefix(img, "regent-snap") {
		return false
	}
	prof, err := profiles.Get(e.Profile)
	if err != nil {
		return false
	}
	features, err := profiles.Resolve(addOns(e.Agents, e.Desktop && e.Backend != "tart"))
	if err != nil {
		return false
	}
	want, err := prof.Image(features)
	if err != nil {
		return false
	}
	return img != want && !strings.HasPrefix(img, want+"-r")
}
