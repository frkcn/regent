// Package container drives Apple's `container` CLI.
package container

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/frkcn/regent/internal/execx"
)

const bin = "container"

// SystemRunning reports whether the container services are up.
func SystemRunning(ctx context.Context) bool {
	return execx.Run(ctx, bin, "system", "status") == nil
}

// ImageExists reports whether a local image reference exists.
func ImageExists(ctx context.Context, ref string) bool {
	return execx.Run(ctx, bin, "image", "inspect", ref) == nil
}

// Build builds an image from a build context directory.
func Build(ctx context.Context, dir, tag, dns string) error {
	args := []string{"build", "-t", tag}
	if dns != "" {
		args = append(args, "--dns", dns)
	}
	return execx.Run(ctx, bin, append(args, dir)...)
}

// BuildStream builds an image with plain progress output, calling onLine for every output
// line and writing the whole log to logPath.
func BuildStream(ctx context.Context, dir, tag, dns, logPath string, onLine func(string)) error {
	args := []string{"build", "--progress", "plain", "-t", tag}
	if dns != "" {
		args = append(args, "--dns", dns)
	}
	args = append(args, dir)
	if execx.Verbose {
		fmt.Fprintf(os.Stderr, "+ %s %s\n", bin, strings.Join(args, " "))
	}
	logf, err := os.Create(logPath)
	if err != nil {
		return err
	}
	defer logf.Close()
	cmd := exec.CommandContext(ctx, bin, args...)
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	if err := cmd.Start(); err != nil {
		return err
	}
	scanDone := make(chan struct{})
	go func() {
		defer close(scanDone)
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			line := sc.Text()
			fmt.Fprintln(logf, line)
			if onLine != nil {
				onLine(line)
			}
		}
		_, _ = io.Copy(io.Discard, pr)
	}()
	err = cmd.Wait()
	pw.Close()
	<-scanDone
	if err != nil {
		return fmt.Errorf("image build failed (%w); full log: %s", err, logPath)
	}
	return nil
}

// RunOptions describes a new container.
type RunOptions struct {
	Name    string
	Image   string
	CPUs    int
	Memory  string
	DNS     string
	MTU     int
	Env     map[string]string
	Labels  map[string]string
	Volumes []string // "host-path:guest-path[:ro]"
}

// Run creates and starts a detached container.
func Run(ctx context.Context, o RunOptions) error {
	args := []string{"run", "-d", "--name", o.Name}
	if o.DNS != "" {
		args = append(args, "--dns", o.DNS)
	}
	network := "default"
	if o.MTU > 0 {
		network = fmt.Sprintf("default,mtu=%d", o.MTU)
	}
	args = append(args, "--network", network)
	if o.CPUs > 0 {
		args = append(args, "-c", fmt.Sprint(o.CPUs))
	}
	if o.Memory != "" {
		args = append(args, "-m", o.Memory)
	}
	for k, v := range o.Env {
		args = append(args, "-e", k+"="+v)
	}
	for k, v := range o.Labels {
		args = append(args, "-l", k+"="+v)
	}
	for _, v := range o.Volumes {
		args = append(args, "-v", v)
	}
	args = append(args, o.Image)
	return execx.Run(ctx, bin, args...)
}

// Start, Stop and Delete act on an existing container.
func Start(ctx context.Context, name string) error { return execx.Run(ctx, bin, "start", name) }
func Stop(ctx context.Context, name string) error  { return execx.Run(ctx, bin, "stop", name) }
func Delete(ctx context.Context, name string) error {
	return execx.Run(ctx, bin, "delete", "--force", name)
}

// Info is what regent needs from `container inspect`.
type Info struct {
	State string // "running", "stopped", ...
	IP    string // IPv4 without prefix length; empty when stopped
}

type inspectJSON struct {
	Status struct {
		State    string `json:"state"`
		Networks []struct {
			IPv4Address string `json:"ipv4Address"`
		} `json:"networks"`
	} `json:"status"`
}

// Inspect returns the container's state, or ok=false when it doesn't exist.
func Inspect(ctx context.Context, name string) (info Info, ok bool, err error) {
	out, err := execx.Output(ctx, bin, "inspect", name)
	if err != nil {
		// container exits non-zero for an unknown name.
		return Info{}, false, nil
	}
	var res []inspectJSON
	if err := json.Unmarshal([]byte(out), &res); err != nil || len(res) == 0 {
		return Info{}, false, fmt.Errorf("parsing container inspect %s: %v", name, err)
	}
	info.State = res[0].Status.State
	if n := res[0].Status.Networks; len(n) > 0 {
		info.IP, _, _ = strings.Cut(n[0].IPv4Address, "/")
	}
	return info, true, nil
}

// WaitIP waits until a running container has an IPv4 address.
func WaitIP(ctx context.Context, name string, timeout time.Duration) (string, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if info, ok, _ := Inspect(ctx, name); ok && info.IP != "" {
			return info.IP, nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return "", fmt.Errorf("%s has no IP address after %s", name, timeout)
}
