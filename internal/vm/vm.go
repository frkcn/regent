// Package vm defines what regent needs from a virtual machine backend. Apple container
// (Linux) is the first implementation; Tart (macOS) will be the second.
package vm

import (
	"context"
	"io"
)

// Backend runs environments.
type Backend interface {
	// Ready reports whether the backend's services are up.
	Ready(ctx context.Context) bool
	// ImageExists reports whether a local image reference exists.
	ImageExists(ctx context.Context, ref string) bool
	// Build builds an image from a build context directory, calling line for each line
	// of build output.
	Build(ctx context.Context, b BuildSpec, line func(string)) error
	// Run creates and starts a machine.
	Run(ctx context.Context, s RunSpec) error
	Start(ctx context.Context, name string) error
	Stop(ctx context.Context, name string) error
	Delete(ctx context.Context, name string) error
	// Inspect returns a machine's state; ok is false when it doesn't exist.
	Inspect(ctx context.Context, name string) (info Info, ok bool, err error)
	// CreateVolume creates a named disk volume; VolumeExists and DeleteVolume manage it.
	CreateVolume(ctx context.Context, name string) error
	VolumeExists(ctx context.Context, name string) bool
	DeleteVolume(ctx context.Context, name string) error
	// Exec runs a command in a running machine as user, with an optional stdin, and
	// returns its stdout.
	Exec(ctx context.Context, name, user string, stdin io.Reader, argv ...string) (string, error)
}

// BuildSpec is an image build.
type BuildSpec struct {
	Dir string // build context
	Tag string
	DNS string
	// From is the base image, for backends that build from one (tart).
	From string
	// NoCache builds every step again (tart builds always do).
	NoCache bool
	// Files are host files or directories to copy into the image, keyed by guest
	// directory (tart: the Rex app).
	Files map[string]string
}

// RunSpec is a new machine.
type RunSpec struct {
	Name    string
	Image   string
	CPUs    int
	Memory  string
	DNS     string
	MTU     int
	Network string // backend network; default the backend's default
	Env     map[string]string
	Labels  map[string]string
	Volumes []string // "host-path:guest-path[:ro]"
}

// Info is a machine's live state.
type Info struct {
	State string // "running", "stopped", ...
	IP    string // IPv4 without prefix length; empty when stopped
}
