package env

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/frkcn/regent/internal/progress"
	"github.com/frkcn/regent/internal/run"
	"github.com/frkcn/regent/internal/store"
)

// guestSteps records the project commands a rig's guest runs, and fails the ones in fail.
type guestSteps struct {
	mu     sync.Mutex
	ran    []string
	fail   map[string]error // the command exits 3
	hang   map[string]bool  // the command never ends
	broken map[string]error // exec itself fails
}

func (g *guestSteps) attach(r *rig) {
	base := r.vm.ExecFunc
	r.vm.ExecFunc = func(name, user, stdin string, argv []string) (string, error) {
		last := argv[len(argv)-1]
		if cmd, ok := strings.CutPrefix(last, "cd && exec 2>&1\n(\n"); ok {
			cmd, _, _ = strings.Cut(cmd, "\n)\nprintf")
			g.mu.Lock()
			g.ran = append(g.ran, cmd)
			fail, hang, broken := g.fail[cmd], g.hang[cmd], g.broken[cmd]
			g.mu.Unlock()
			switch {
			case hang:
				select {} // ended by the exec's context
			case broken != nil:
				// exec itself failed, as run.OS reports it: the output in the error.
				return "", &run.Error{Cmd: "container exec ...", Err: broken, Stderr: "exec: no such container"}
			case fail != nil:
				// The script always exits 0 and prints the command's status last.
				return long + "some output\nthe last line\nregent-exit:3\n", nil
			}
			return "ok " + cmd + "\nregent-exit:0", nil
		}
		return base(name, user, stdin, argv)
	}
}

// long is output longer than an exec keeps of a failing command: the log has all of it.
var long = strings.Repeat("early output\n", 300)

func (g *guestSteps) take() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := g.ran
	g.ran = nil
	return out
}

var projectSteps = Steps{Provision: []string{"p1", "p2"}, Boot: []string{"b1"}, Ready: "ready", ReadyTimeout: time.Second}

func TestStepsRunWhenTheyShould(t *testing.T) {
	r := newRig(t)
	g := &guestSteps{}
	g.attach(r)
	ctx := context.Background()
	o := opts("dev")
	o.Steps, o.Project = projectSteps, "/code/api/regent.toml"
	if _, err := Create(ctx, r.deps, o, progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	want := func(when string, cmds ...string) {
		t.Helper()
		if got := g.take(); strings.Join(got, ",") != strings.Join(cmds, ",") {
			t.Errorf("%s ran %q, want %q", when, got, cmds)
		}
	}
	want("create", "p1", "p2", "b1", "ready")
	if e, _ := store.Load("dev"); e.Project != o.Project || e.ReadyTimeout != "1s" || len(e.Provision) != 2 {
		t.Errorf("steps not kept: %+v", e)
	}
	if err := Stop(ctx, r.deps, "dev", progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	if _, err := Start(ctx, r.deps, "dev", false, progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	want("start", "b1", "ready")
	if _, err := Start(ctx, r.deps, "dev", false, progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	want("start while running (boot ran already)")
	if err := Stop(ctx, r.deps, "dev", progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	if _, err := Wake(ctx, r.deps, "dev"); err != nil {
		t.Fatal(err)
	}
	want("wake (no ready check: a connection is waiting)", "b1")
	if _, err := Reset(ctx, r.deps, "dev", ResetOptions{}, progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	want("reset", "p1", "p2", "b1", "ready")
	next := projectSteps
	next.Provision = []string{"new"}
	if _, err := Reset(ctx, r.deps, "dev", ResetOptions{Steps: &next}, progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	want("reset with new steps", "new", "b1", "ready")
	if _, err := TakeSnapshot(ctx, r.deps, "dev", "one", progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	g.take()
	if _, err := Fork(ctx, r.deps, "dev", "one", "dev2", progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	want("fork (its system already ran provision)", "b1", "ready")
	if _, err := RestoreSnapshot(ctx, r.deps, "dev", "one", progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	want("restore (its system already ran provision)", "b1", "ready")
}

func TestNoStepsRunNothing(t *testing.T) {
	r := newRig(t)
	g := &guestSteps{}
	g.attach(r)
	if _, err := Create(context.Background(), r.deps, opts("dev"), progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	if ran := g.take(); len(ran) != 0 {
		t.Errorf("ran %q without a project", ran)
	}
	if _, err := os.Stat(LogPath("dev")); !os.IsNotExist(err) {
		t.Error("wrote a project log without a project")
	}
}

func TestFailingStepKeepsTheEnvironment(t *testing.T) {
	for _, tt := range []struct {
		fail    string
		stage   string
		ranNext bool
	}{
		{"p1", "provision", false},
		{"b1", "boot", false},
		{"ready", "ready", false},
	} {
		t.Run(tt.fail, func(t *testing.T) {
			r := newRig(t)
			g := &guestSteps{fail: map[string]error{tt.fail: errors.New("exit status 3")}}
			g.attach(r)
			o := opts("dev")
			o.Steps = Steps{Provision: []string{"p1", "p2"}, Boot: []string{"b1"}, Ready: "ready", ReadyTimeout: 20 * time.Millisecond}
			res, err := Create(context.Background(), r.deps, o, progress.Nop{})
			if KindOf(err) != Project {
				t.Fatalf("err = %v, want kind Project", err)
			}
			var se *StepError
			if !errors.As(err, &se) || se.Stage != tt.stage || se.Command != tt.fail || !strings.Contains(se.Output, "the last line") {
				t.Fatalf("step error = %+v", se)
			}
			if res == nil {
				t.Error("no result: the environment works and should be reported")
			}
			if _, ok := r.vm.Machines["regent-dev"]; !ok {
				t.Error("the machine was rolled back; it should stay for debugging")
			}
			if _, err := store.Load("dev"); err != nil {
				t.Error("the environment was forgotten")
			}
			if strings.Contains(se.Output, "container exec") {
				t.Errorf("output repeats the exec command line: %q", se.Output)
			}
			if b, _ := os.ReadFile(se.Log); !strings.Contains(string(b), long+"some output") {
				t.Errorf("log %s lacks the whole output", se.Log)
			}
			if !strings.Contains(se.Output, "exit status 3") || strings.Contains(se.Output, "regent-exit") {
				t.Errorf("output doesn't end with how it ended: %q", se.Output)
			}
		})
	}
}

func TestWakeWithAFailingBootStillRuns(t *testing.T) {
	r := newRig(t)
	g := &guestSteps{}
	g.attach(r)
	ctx := context.Background()
	o := opts("dev")
	o.Steps = Steps{Boot: []string{"b1"}}
	if _, err := Create(ctx, r.deps, o, progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	if err := Stop(ctx, r.deps, "dev", progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	g.fail = map[string]error{"b1": errors.New("exit status 1")}
	_, err := Wake(ctx, r.deps, "dev")
	if KindOf(err) != Project {
		t.Fatalf("err = %v, want kind Project", err)
	}
	if m := r.vm.Machines["regent-dev"]; m == nil || m.State != "running" {
		t.Fatal("the machine isn't running after a failed boot command")
	}
}

func TestHangingReadyStopsAtItsTimeout(t *testing.T) {
	r := newRig(t)
	g := &guestSteps{hang: map[string]bool{"ready": true}}
	g.attach(r)
	o := opts("dev")
	o.Steps = Steps{Ready: "ready", ReadyTimeout: 50 * time.Millisecond}
	done := make(chan error, 1)
	go func() {
		_, err := Create(context.Background(), r.deps, o, progress.Nop{})
		done <- err
	}()
	select {
	case err := <-done:
		var se *StepError
		if !errors.As(err, &se) || se.Stage != "ready" {
			t.Fatalf("err = %v, want a ready StepError", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("create still waits on a ready check that hangs")
	}
}

func TestBrokenExecIsAStepError(t *testing.T) {
	r := newRig(t)
	g := &guestSteps{broken: map[string]error{"b1": errors.New("exit status 125")}}
	g.attach(r)
	o := opts("dev")
	o.Steps = Steps{Boot: []string{"b1"}}
	_, err := Create(context.Background(), r.deps, o, progress.Nop{})
	var se *StepError
	if !errors.As(err, &se) || !strings.Contains(se.Output, "no such container") || strings.Contains(se.Output, "container exec ...") {
		t.Fatalf("err = %v (%+v)", err, se)
	}
}

// A fork whose project command fails is kept, as create keeps it, and so is the snapshot
// taken for it.
func TestForkWithAFailingStepKeepsItsSnapshot(t *testing.T) {
	r := newRig(t)
	g := &guestSteps{}
	g.attach(r)
	ctx := context.Background()
	o := opts("dev")
	o.Steps = Steps{Boot: []string{"b1"}}
	if _, err := Create(ctx, r.deps, o, progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	if err := Stop(ctx, r.deps, "dev", progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	g.fail = map[string]error{"b1": errors.New("exit status 1")}
	res, err := Fork(ctx, r.deps, "dev", "", "dev2", progress.Nop{})
	if KindOf(err) != Project || res == nil {
		t.Fatalf("Fork = %v, %v; want the fork and a Project error", res, err)
	}
	if _, err := LoadSnapshot("dev", "fork-dev2"); err != nil {
		t.Errorf("the fork's snapshot is gone: %v", err)
	}
}

func TestReadyRetriesUntilItPasses(t *testing.T) {
	r := newRig(t)
	tries := 0
	base := r.vm.ExecFunc
	r.vm.ExecFunc = func(name, user, stdin string, argv []string) (string, error) {
		if strings.Contains(argv[len(argv)-1], "\n(\nready\n)") {
			if tries++; tries < 3 {
				return "regent-exit:1", nil
			}
			return "regent-exit:0", nil
		}
		return base(name, user, stdin, argv)
	}
	o := opts("dev")
	o.Steps = Steps{Ready: "ready", ReadyTimeout: 2 * time.Second}
	if _, err := Create(context.Background(), r.deps, o, progress.Nop{}); err != nil {
		t.Fatal(err)
	}
	if tries != 3 {
		t.Errorf("ready tried %d times, want 3", tries)
	}
}

func TestStepLabel(t *testing.T) {
	for _, tt := range []struct{ stage, cmd, want string }{
		{"provision", "npm ci", "Provision: npm ci"},
		{"boot", "a\nb", "Boot: a…"},
		{"ready", strings.Repeat("x", 70), "Ready: " + strings.Repeat("x", 57) + "…"},
	} {
		if got := stepLabel(tt.stage, tt.cmd); got != tt.want {
			t.Errorf("stepLabel(%q, %q) = %q, want %q", tt.stage, tt.cmd, got, tt.want)
		}
	}
}
