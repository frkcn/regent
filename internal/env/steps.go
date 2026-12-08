package env

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/frkcn/regent/internal/guest"
	"github.com/frkcn/regent/internal/progress"
	"github.com/frkcn/regent/internal/run"
	"github.com/frkcn/regent/internal/store"
)

// Steps are a project's commands (regent.toml), run in the guest as its user, in a login
// shell, from its home.
type Steps struct {
	// Provision runs once per new system: on create and reset, not on a fork or a snapshot
	// restore, whose system already ran it.
	Provision []string
	// Boot runs on every start, after Provision: there is no init system in a Linux
	// environment, so this is what starts its services again.
	Boot []string
	// Ready is a check run until it passes, for at most ReadyTimeout.
	Ready        string
	ReadyTimeout time.Duration
}

func (s Steps) empty() bool { return len(s.Provision) == 0 && len(s.Boot) == 0 && s.Ready == "" }

// stepsOf is what e keeps of its project's steps.
func stepsOf(e *store.Env) Steps {
	s := Steps{Provision: e.Provision, Boot: e.Boot, Ready: e.Ready}
	s.ReadyTimeout, _ = time.ParseDuration(e.ReadyTimeout)
	return s
}

// setSteps keeps s in e.
func setSteps(e *store.Env, s Steps) {
	e.Provision, e.Boot, e.Ready, e.ReadyTimeout = s.Provision, s.Boot, s.Ready, ""
	if s.Ready != "" && s.ReadyTimeout > 0 {
		e.ReadyTimeout = s.ReadyTimeout.String()
	}
}

// defaultReady is how long Ready may take when nothing says.
const defaultReady = 2 * time.Minute

// StepError is a project command that failed in a running environment. The environment
// is kept: it's what someone needs to see what went wrong.
type StepError struct {
	Stage   string // "provision", "boot" or "ready"
	Command string
	Output  string // the end of its output
	Log     string // the whole output, on this Mac
	Err     error
}

func (e *StepError) Error() string {
	return fmt.Sprintf("%s command %q: %v", e.Stage, e.Command, e.Err)
}

func (e *StepError) Unwrap() error { return e.Err }

// LogPath is where an environment's project commands write their output.
func LogPath(name string) string { return filepath.Join(store.Dir(name), "project.log") }

// runSteps runs e's provision (when provision is set), boot and ready (when ready is set)
// commands.
func runSteps(ctx context.Context, d Deps, e *store.Env, provision, ready bool, rep progress.Reporter) error {
	s := stepsOf(e)
	if !provision {
		s.Provision = nil
	}
	if !ready {
		s.Ready = ""
	}
	if s.empty() {
		return nil
	}
	g := guest.Guest{VM: d.VM, Name: e.ContainerName(), User: e.GuestUser()}
	logf, err := os.OpenFile(LogPath(e.Name), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer logf.Close()
	ph := rep.Phase("Project", "Project ready", false)
	run := func(stage, cmd string) error {
		st := ph.Step(stepLabel(stage, cmd))
		st.Start()
		fmt.Fprintf(logf, "\n== %s %s: %s\n", time.Now().Format(time.RFC3339), stage, cmd)
		out, err := shOutput(ctx, g, cmd)
		logf.WriteString(out)
		if err != nil {
			fmt.Fprintf(logf, "\n(%v)\n", err)
			st.Fail("")
			return &StepError{Stage: stage, Command: cmd, Output: tail(out, 15) + "\n(" + err.Error() + ")", Log: LogPath(e.Name), Err: err}
		}
		st.Done("")
		return nil
	}
	for _, c := range s.Provision {
		if err := run("provision", c); err != nil {
			return err
		}
	}
	for _, c := range s.Boot {
		if err := run("boot", c); err != nil {
			return err
		}
	}
	if s.Ready == "" {
		return nil
	}
	timeout := s.ReadyTimeout
	if timeout <= 0 {
		timeout = defaultReady
	}
	st := ph.Step(stepLabel("ready", s.Ready))
	st.Start()
	fmt.Fprintf(logf, "\n== %s ready: %s (up to %s)\n", time.Now().Format(time.RFC3339), s.Ready, timeout)
	// Every 2s, or more often for a short timeout.
	every := min(2*time.Second, max(timeout/10, 10*time.Millisecond))
	// A check that hangs is stopped at the deadline too; ctx stays the caller's, so an
	// interrupt isn't reported as a check that didn't pass.
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var out string
	for try := 1; ; try++ {
		got, gerr := shOutput(rctx, g, s.Ready)
		if gerr == nil {
			st.Done("")
			return nil
		}
		if ctx.Err() != nil {
			st.Fail("")
			return ctx.Err()
		}
		if out, err = got, gerr; errors.Is(gerr, context.DeadlineExceeded) {
			err = fmt.Errorf("still running after %s", timeout)
		}
		if rctx.Err() == nil {
			st.Detail(fmt.Sprintf("waiting (try %d)", try))
			select {
			case <-rctx.Done():
			case <-time.After(every):
			}
			if ctx.Err() != nil {
				st.Fail("")
				return ctx.Err()
			}
		}
		if rctx.Err() != nil {
			// The last try that ran says why.
			logf.WriteString(out)
			fmt.Fprintf(logf, "\n(%v)\n", err)
			st.Fail("")
			return &StepError{Stage: "ready", Command: s.Ready, Output: tail(out, 15) + "\n(" + err.Error() + ")", Log: LogPath(e.Name),
				Err: fmt.Errorf("not passing after %s: %w", timeout, err)}
		}
	}
}

// exitMark ends a project command's output with its exit status.
var exitMark = regexp.MustCompile(`\n?regent-exit:(\d+)\s*$`)

// shOutput runs a project command and returns all its output (stdout and stderr) whether
// it passes or not, and on failure only how it ended ("exit status 2"), not the exec line.
// The script always exits 0 and prints the command's status last: a backend's exec keeps
// only the end of a failing command's output.
func shOutput(ctx context.Context, g guest.Guest, cmd string) (string, error) {
	out, err := g.Sh(ctx, "cd && exec 2>&1\n(\n"+cmd+"\n)\nprintf '\\nregent-exit:%d\\n' $?")
	if err != nil {
		// The command didn't finish: exec failed, or it was stopped.
		var re *run.Error
		if errors.As(err, &re) {
			if out == "" {
				out = re.Stderr
			}
			err = re.Err
		}
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return exitMark.ReplaceAllString(out, ""), err
	}
	m := exitMark.FindStringSubmatch(out)
	if m == nil {
		return out, nil
	}
	out = strings.TrimRight(out[:len(out)-len(m[0])], "\n")
	if m[1] != "0" {
		return out, fmt.Errorf("exit status %s", m[1])
	}
	return out, nil
}

// stepLabel is a command as a progress step: its first line, shortened.
func stepLabel(stage, cmd string) string {
	line, _, more := strings.Cut(cmd, "\n")
	if more || len(line) > 60 {
		if len(line) > 60 {
			line = line[:57]
		}
		line += "…"
	}
	return capitalize(stage) + ": " + line
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// tail is the last n lines of s.
func tail(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// withSteps runs e's steps after a connect that returned res and err: when only the
// tailnet failed, the environment works over ssh, so they run then too. A step's error
// comes before the tailnet's.
func withSteps(ctx context.Context, op string, d Deps, e *store.Env, provision, ready bool, rep progress.Reporter, res *Result, err error) (*Result, error) {
	if err != nil && KindOf(err) != Enroll {
		return res, err
	}
	if serr := runSteps(ctx, d, e, provision, ready, rep); serr != nil {
		var se *StepError
		if errors.As(serr, &se) {
			return res, &Error{Op: op, Env: e.Name, Kind: Project, Err: se}
		}
		return res, &Error{Op: op, Env: e.Name, Err: serr}
	}
	return res, err
}
