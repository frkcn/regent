// Package run is the one place regent starts external processes. Everything that talks
// to container, rex, ssh, op or security goes through a Runner, so it can be traced and
// replaced in tests.
package run

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Cmd is a process to run.
type Cmd struct {
	Name  string
	Args  []string
	Stdin io.Reader // secrets travel here, never in Args
}

// Command builds a Cmd.
func Command(name string, args ...string) Cmd { return Cmd{Name: name, Args: args} }

// WithStdin returns c reading stdin from r.
func (c Cmd) WithStdin(r io.Reader) Cmd { c.Stdin = r; return c }

// String is the command line, for messages and traces.
func (c Cmd) String() string { return strings.TrimSpace(c.Name + " " + strings.Join(c.Args, " ")) }

// Runner runs commands.
type Runner interface {
	// Output runs c and returns its trimmed stdout. A failure's error includes stderr.
	Output(ctx context.Context, c Cmd) (string, error)
	// Stream runs c, calling line for every line of combined output.
	Stream(ctx context.Context, c Cmd, line func(string)) error
}

// Error is a command that failed.
type Error struct {
	Cmd    string
	Err    error
	Stderr string
}

func (e *Error) Error() string {
	msg := fmt.Sprintf("%s: %v", e.Cmd, e.Err)
	if e.Stderr != "" {
		msg += ": " + e.Stderr
	}
	return msg
}

func (e *Error) Unwrap() error { return e.Err }

// OS runs real processes. Verbose echoes each command to stderr; Trace records spans.
type OS struct {
	Verbose bool
	Trace   *Trace
}

// Output implements Runner.
func (r OS) Output(ctx context.Context, c Cmd) (string, error) {
	done := r.begin(c)
	cmd := exec.CommandContext(ctx, c.Name, c.Args...)
	cmd.Stdin = c.Stdin
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	done(err)
	if err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = strings.TrimSpace(out.String())
		}
		if len(msg) > 2000 {
			msg = "…" + msg[len(msg)-2000:]
		}
		return "", &Error{Cmd: c.String(), Err: err, Stderr: msg}
	}
	return strings.TrimSpace(out.String()), nil
}

// Stream implements Runner.
func (r OS) Stream(ctx context.Context, c Cmd, line func(string)) error {
	done := r.begin(c)
	cmd := exec.CommandContext(ctx, c.Name, c.Args...)
	cmd.Stdin = c.Stdin
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	if err := cmd.Start(); err != nil {
		done(err)
		return &Error{Cmd: c.String(), Err: err}
	}
	scanned := make(chan struct{})
	go func() {
		defer close(scanned)
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			line(sc.Text())
		}
		_, _ = io.Copy(io.Discard, pr)
	}()
	err := cmd.Wait()
	pw.Close()
	<-scanned
	done(err)
	if err != nil {
		return &Error{Cmd: c.String(), Err: err}
	}
	return nil
}

func (r OS) begin(c Cmd) func(error) {
	if r.Verbose {
		fmt.Fprintf(os.Stderr, "+ %s\n", c)
	}
	if r.Trace == nil {
		return func(error) {}
	}
	return r.Trace.Begin("exec", c.String())
}

// Has reports whether a program is on PATH.
func Has(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

// Trace records timed spans: external commands and regent's own steps.
type Trace struct {
	mu    sync.Mutex
	start time.Time
	spans []Span
}

// Span is one timed piece of work.
type Span struct {
	Kind  string        `json:"kind"` // "exec" or "step"
	Name  string        `json:"name"`
	Start time.Duration `json:"start_ns"` // since the trace began
	Dur   time.Duration `json:"dur_ns"`
	Err   string        `json:"err,omitempty"`
}

// NewTrace starts a trace.
func NewTrace() *Trace { return &Trace{start: time.Now()} }

// Begin starts a span; call the returned func with the outcome.
func (t *Trace) Begin(kind, name string) func(error) {
	if t == nil {
		return func(error) {}
	}
	s := time.Now()
	return func(err error) {
		sp := Span{Kind: kind, Name: name, Start: s.Sub(t.start), Dur: time.Since(s)}
		if err != nil {
			sp.Err = err.Error()
		}
		t.mu.Lock()
		t.spans = append(t.spans, sp)
		t.mu.Unlock()
	}
}

// Spans returns the recorded spans in start order.
func (t *Trace) Spans() []Span {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := append([]Span(nil), t.spans...)
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].Start < out[j-1].Start; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}
