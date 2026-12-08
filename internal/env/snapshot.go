package env

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"time"

	"github.com/frkcn/regent/internal/progress"
	"github.com/frkcn/regent/internal/store"
)

// Snapshot is a saved copy of an environment: its system as an image (Linux: committed
// container; macOS: a stopped clone of the VM) and, on Linux, its home volume as an APFS
// clone of the volume's disk image. Snapshots live outside the environment, so rm keeps
// them.
type Snapshot struct {
	Env      string    `json:"env"`
	Name     string    `json:"name"`
	Created  time.Time `json:"created"`
	Image    string    `json:"image"`
	HomeFile string    `json:"home_file,omitempty"`
	Source   store.Env `json:"source"` // the environment as it was
}

// Snapshotter is what a backend needs for snapshots.
type Snapshotter interface {
	// Commit saves a stopped machine's system as image ref.
	Commit(ctx context.Context, machine, ref string) error
	// DeleteImage removes an image Commit made.
	DeleteImage(ctx context.Context, ref string) error
}

// VolumeFiles is implemented by backends whose volumes are disk image files.
type VolumeFiles interface {
	VolumePath(ctx context.Context, volume string) (string, error)
}

// SnapshotsDir holds every snapshot: <state root>/_snapshots/<env>/<snapshot>.
func SnapshotsDir() string { return filepath.Join(store.StateRoot(), "_snapshots") }

func snapDir(env, snap string) string { return filepath.Join(SnapshotsDir(), env, snap) }

// Snapshots lists snapshots, of one environment or (env "") all, oldest first. Ones that
// can't be read are left out (see snapshots).
func Snapshots(env string) ([]Snapshot, error) {
	out, _, err := snapshots(env)
	return out, err
}

// snapshots is Snapshots, with the errors of the snapshots it couldn't read.
func snapshots(env string) ([]Snapshot, []error, error) {
	var out []Snapshot
	var broken []error
	envs := []string{env}
	if env == "" {
		entries, err := os.ReadDir(SnapshotsDir())
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil, nil
		}
		if err != nil {
			return nil, nil, err
		}
		envs = nil
		for _, e := range entries {
			envs = append(envs, e.Name())
		}
	}
	for _, en := range envs {
		entries, _ := os.ReadDir(filepath.Join(SnapshotsDir(), en))
		for _, s := range entries {
			if sn, err := LoadSnapshot(en, s.Name()); err == nil {
				out = append(out, *sn)
			} else {
				broken = append(broken, err)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	return out, broken, nil
}

// LoadSnapshot reads one snapshot.
func LoadSnapshot(env, snap string) (*Snapshot, error) {
	data, err := os.ReadFile(filepath.Join(snapDir(env, snap), "snapshot.json"))
	if err != nil {
		return nil, fmt.Errorf("no snapshot %q of %s (see: regent snapshot ls %s)", snap, env, env)
	}
	var s Snapshot
	return &s, json.Unmarshal(data, &s)
}

// TakeSnapshot saves environment name as snapshot snap: it stops the environment for a
// consistent copy (seconds) and starts it again if it was running.
func TakeSnapshot(ctx context.Context, d Deps, name, snap string, rep progress.Reporter) (*Snapshot, error) {
	// Held while the machine is stopped and its home copied: an ssh session reconnecting
	// meanwhile (ssh-proxy starts the machine) waits instead of writing to the home.
	release, err := lockExisting(ctx, name)
	if err != nil {
		return nil, &Error{Op: "snapshot", Env: name, Err: err}
	}
	defer release()
	e, err := load("snapshot", name)
	if err != nil {
		return nil, err
	}
	d = d.forEnv(e)
	if err := store.ValidName(snap); err != nil {
		return nil, &Error{Op: "snapshot", Env: name, Kind: Invalid, Err: fmt.Errorf("snapshot name: %w", err)}
	}
	if _, err := LoadSnapshot(name, snap); err == nil {
		return nil, &Error{Op: "snapshot", Env: name, Err: fmt.Errorf("a snapshot %q of %s already exists", snap, name)}
	}
	sn, ok := d.VM.(Snapshotter)
	if !ok {
		return nil, &Error{Op: "snapshot", Env: name, Err: errors.New("this kind of environment can't be snapshotted")}
	}
	if !d.VM.Ready(ctx) {
		return nil, &Error{Op: "snapshot", Env: name, Kind: BackendDown}
	}
	info, exists, err := d.VM.Inspect(ctx, e.ContainerName())
	if err != nil {
		return nil, &Error{Op: "snapshot", Env: name, Err: err}
	}
	if !exists {
		return nil, &Error{Op: "snapshot", Env: name, Err: errors.New("its machine is missing")}
	}
	image := snapshotImage(e, snap)
	if d.VM.ImageExists(ctx, image) {
		// A deleted snapshot of that name whose image a fork still runs from.
		return nil, &Error{Op: "snapshot", Env: name, Kind: Invalid,
			Err: fmt.Errorf("an earlier snapshot %q left its image, which a fork still uses; choose another name", snap)}
	}
	wasRunning := info.State == "running"
	if wasRunning {
		st := rep.Step("Stop " + e.ContainerName())
		st.Start()
		if err := d.VM.Stop(ctx, e.ContainerName()); err != nil {
			st.Fail("")
			return nil, &Error{Op: "snapshot", Env: name, Err: err}
		}
		st.Done("for a consistent copy")
	}
	s := &Snapshot{Env: name, Name: snap, Created: time.Now().UTC(), Source: *e, Image: image}
	dir := snapDir(name, snap)
	committed := false
	fail := func(err error) (*Snapshot, error) {
		_ = os.RemoveAll(dir)
		if committed { // only the image this call made
			_ = sn.DeleteImage(context.WithoutCancel(ctx), s.Image)
		}
		if wasRunning {
			// start, not Start: this call holds the lock.
			_, _ = start(context.WithoutCancel(ctx), d, name, false, true, progress.Nop{})
		}
		return nil, &Error{Op: "snapshot", Env: name, Err: err}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fail(err)
	}
	st := rep.Step("Save the system")
	st.Start()
	if err := sn.Commit(ctx, e.ContainerName(), s.Image); err != nil {
		st.Fail("")
		return fail(err)
	}
	committed = true
	st.Done(s.Image)
	if e.HomeVolume != "" {
		vf, ok := d.VM.(VolumeFiles)
		if !ok {
			return fail(errors.New("the home volume can't be copied"))
		}
		hs := rep.Step("Save the home")
		hs.Start()
		src, err := vf.VolumePath(ctx, e.HomeVolume)
		if err != nil {
			hs.Fail("")
			return fail(err)
		}
		s.HomeFile = filepath.Join(dir, "home.img")
		if err := cloneFile(ctx, src, s.HomeFile); err != nil {
			hs.Fail("")
			return fail(err)
		}
		hs.Done("APFS clone")
	}
	data, _ := json.MarshalIndent(s, "", "  ")
	if err := store.WriteFile(filepath.Join(dir, "snapshot.json"), data, 0o600); err != nil {
		return fail(err)
	}
	if wasRunning {
		if _, err := start(ctx, d, name, false, true, rep); err != nil {
			return s, err
		}
	}
	return s, nil
}

// DeleteSnapshot removes a snapshot. An environment forked from it keeps working on Linux
// (its image stays while in use); on macOS a fork is an independent clone.
func DeleteSnapshot(ctx context.Context, d Deps, env, snap string) error {
	s, err := LoadSnapshot(env, snap)
	if err != nil {
		return err
	}
	if sn, ok := d.backend(s.Source.Backend).(Snapshotter); ok {
		if inUse(s.Image) {
			// Linux forks run from the snapshot's image: keep it while they exist.
		} else if err := sn.DeleteImage(ctx, s.Image); err != nil {
			return err
		}
	}
	return os.RemoveAll(snapDir(env, snap))
}

func inUse(image string) bool {
	envs, _ := store.List()
	for _, e := range envs {
		if e.Image == image {
			return true
		}
	}
	return false
}

// RestoreSnapshot puts environment name back to snapshot snap: system and home.
func RestoreSnapshot(ctx context.Context, d Deps, name, snap string, rep progress.Reporter) (*Result, error) {
	s, err := LoadSnapshot(name, snap)
	if err != nil {
		return nil, &Error{Op: "restore", Env: name, Kind: Invalid, Err: err}
	}
	e, err := load("restore", name)
	if err != nil {
		return nil, err
	}
	// Checked before Reset deletes anything: the environment must still be the kind the
	// snapshot was taken of, and the snapshot's system must still be there.
	if s.Source.Backend != e.Backend {
		return nil, &Error{Op: "restore", Env: name, Kind: Invalid,
			Err: fmt.Errorf("snapshot %s was taken of a %s environment; %s is now a %s one", snap, backendNoun(s.Source.Backend), name, backendNoun(e.Backend))}
	}
	b := d.backend(e.Backend)
	if !b.Ready(ctx) {
		return nil, &Error{Op: "restore", Env: name, Kind: BackendDown}
	}
	if !b.ImageExists(ctx, s.Image) {
		return nil, &Error{Op: "restore", Env: name, Kind: Invalid,
			Err: fmt.Errorf("snapshot %s's system (%s) is gone; delete the snapshot with regent snapshot rm %s %s", snap, s.Image, name, snap)}
	}
	// The snapshot's system is a VM (tart) or an image; Reset runs a machine from it.
	return Reset(ctx, d, name, ResetOptions{Image: s.Image, HomeFrom: s.HomeFile}, rep)
}

// Fork creates environment newName from snapshot snap of src (taken now when snap is "").
func Fork(ctx context.Context, d Deps, src, snap, newName string, rep progress.Reporter) (*Result, error) {
	var s *Snapshot
	var err, srcErr error
	// The new name is checked before a snapshot is taken for it.
	if err := store.ValidName(newName); err != nil {
		return nil, &Error{Op: "fork", Env: newName, Kind: Invalid, Err: err}
	}
	if _, err := store.Load(newName); err == nil {
		return nil, &Error{Op: "fork", Env: newName, Kind: Exists}
	}
	auto := snap == ""
	if auto {
		// fork-NEW, when that's a valid snapshot name (NEW can be up to 32 characters).
		snap = "fork-" + newName
		if store.ValidName(snap) != nil {
			snap = "fork-" + time.Now().UTC().Format("20060102-150405")
		}
		s, err = TakeSnapshot(ctx, d, src, snap, rep)
		switch {
		case err != nil && s != nil && KindOf(err) == Project:
			// Saved, and src runs again but a project command failed in it: fork it, then
			// say so.
			srcErr = err
		case err != nil && s != nil:
			_ = DeleteSnapshot(context.WithoutCancel(ctx), d, src, snap)
			return nil, err
		case err != nil:
			return nil, err
		}
	} else if s, err = LoadSnapshot(src, snap); err != nil {
		return nil, &Error{Op: "fork", Env: src, Kind: Invalid, Err: err}
	}
	o := s.Source
	res, err := Create(ctx, d, CreateOptions{
		Name: newName, Profile: o.Profile, CPUs: o.CPUs, Memory: o.Memory, DNS: o.DNS,
		Mounts: o.Mounts, Volumes: o.Volumes, Agents: o.Agents, Share: o.Share,
		Tailscale: o.Tailscale, Desktop: o.Desktop,
		Egress: o.Egress, Allow: o.Allow, Secrets: o.Secrets,
		FromImage: s.Image, HomeFrom: s.HomeFile,
		Steps: stepsOf(&o), Project: o.Project, Ports: o.Ports,
	}, rep)
	if err != nil && auto && KindOf(err) != Project {
		// The snapshot was only for this fork. (A fork whose own project command failed is
		// kept, as create keeps it, and so is its snapshot.)
		_ = DeleteSnapshot(context.WithoutCancel(ctx), d, src, snap)
	}
	if err == nil {
		err = srcErr
	}
	return res, err
}

func backendNoun(b string) string {
	if b == "tart" {
		return "macOS"
	}
	return "Linux"
}

// snapshotImage names a snapshot's image. Names can't contain "_", so ENV_SNAP is unique
// (web + dev-x1 and web-dev + x1 differ) and never a machine's name (regent-NAME).
// Snapshots taken before keep the image named in their snapshot.json.
func snapshotImage(e *store.Env, snap string) string {
	if e.Backend == "tart" {
		return "regent-snap_" + e.Name + "_" + snap
	}
	return "regent/snapshot:" + e.Name + "_" + snap
}

// cloneHomeFrom makes volume's disk image a copy of file (the volume isn't attached).
func cloneHomeFrom(ctx context.Context, d Deps, volume, file string) error {
	vf, ok := d.VM.(VolumeFiles)
	if !ok {
		return errors.New("this kind of environment has no home volume to restore")
	}
	dst, err := vf.VolumePath(ctx, volume)
	if err != nil {
		return err
	}
	return cloneFile(ctx, file, dst)
}

// cloneFile copies src to dst as an APFS clone (instant; blocks are shared until changed).
func cloneFile(ctx context.Context, src, dst string) error {
	tmp := dst + ".regent-tmp"
	_ = os.Remove(tmp)
	if out, err := exec.CommandContext(ctx, "cp", "-c", src, tmp).CombinedOutput(); err != nil {
		return fmt.Errorf("copy %s: %v: %s", filepath.Base(src), err, out)
	}
	return os.Rename(tmp, dst)
}
