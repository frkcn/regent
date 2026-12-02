package main

import (
	"context"
	"fmt"
	"runtime"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/frkcn/regent/profiles"
)

// The machine questions create asks (in a terminal and in Rex's New Environment): the
// kind of environment, its size, and how it may use the network and when it stops.

// profileOptions are the kinds of environment, with what choosing one takes first.
func profileOptions(ctx context.Context) []rexOption {
	var out []rexOption
	for _, n := range []string{"linux", "macos", "xcode"} {
		p, err := profiles.Get(n)
		if err != nil {
			continue
		}
		o := rexOption{ID: n, Name: p.Summary}
		if p.Backend == "tart" {
			switch {
			case !hasTart():
				o.Note = "installs Tart first"
			case !hasImage(ctx, p.Base):
				o.Note = fmt.Sprintf("downloads about %d GB first", p.BaseGB)
			}
		}
		out = append(out, o)
	}
	return out
}

// kindLabel names a profile for people.
func kindLabel(id string) string {
	switch id {
	case "linux":
		return "Linux (Debian)"
	case "macos":
		return "macOS"
	case "xcode":
		return "macOS with Xcode and the simulators"
	}
	return id
}

// hostCPUs and hostMemoryGB are this Mac's.
func hostCPUs() int { return runtime.NumCPU() }

func hostMemoryGB() int {
	b, err := unix.SysctlUint64("hw.memsize")
	if err != nil {
		return 16
	}
	return int(b >> 30)
}

// cpuChoices are the CPU counts to offer: up to this Mac's.
func cpuChoices() []int {
	var out []int
	for _, n := range []int{2, 4, 6, 8, 12, 16} {
		if n <= hostCPUs() {
			out = append(out, n)
		}
	}
	return out
}

// memoryChoices are the sizes to offer: up to three quarters of this Mac's memory.
func memoryChoices() []string {
	var out []string
	for _, gb := range []int{4, 8, 12, 16, 24, 32, 48, 64} {
		if gb <= hostMemoryGB()*3/4 {
			out = append(out, fmt.Sprintf("%dG", gb))
		}
	}
	return out
}

// memLabel shows 8G as 8 GB.
func memLabel(m string) string {
	if n, err := strconv.Atoi(strings.TrimSuffix(strings.ToUpper(m), "G")); err == nil {
		return fmt.Sprintf("%d GB", n)
	}
	return m
}

// idleChoices are the idle stops to offer.
var idleChoices = []rexOption{
	{ID: "off", Name: "Never"},
	{ID: "15m", Name: "After 15 minutes idle"},
	{ID: "30m", Name: "After 30 minutes idle"},
	{ID: "1h", Name: "After an hour idle"},
	{ID: "2h", Name: "After 2 hours idle"},
}

// idleLabel names an idle stop for people.
func idleLabel(v string) string {
	for _, o := range idleChoices {
		if o.ID == v {
			return o.Name
		}
	}
	if v == "" {
		return "Never"
	}
	return "After " + v + " idle"
}

// accessLabel names an internet access choice.
func accessLabel(v string) string {
	if v == "guarded" {
		return "guarded: allowed hosts only, through regent's proxy"
	}
	return "open"
}
