// Package progress defines how long-running work reports what it is doing, without
// knowing who is watching: a terminal, a JSON stream, or a test.
package progress

import (
	"fmt"
	"strings"
	"sync"
)

// Reporter receives the steps of an operation.
type Reporter interface {
	// Step announces a step outside any phase.
	Step(label string) Step
	// Phase groups steps, e.g. the image build stages. fold asks displays to collapse the
	// phase into one line (doneLabel) once all its steps finished.
	Phase(label, doneLabel string, fold bool) Phase
	// Logf reports a message that isn't a step.
	Logf(format string, a ...any)
}

// Phase is a group of steps.
type Phase interface {
	Step(label string) Step
}

// Step is one unit of work. Start it, optionally update its detail, then finish it once
// with Done, Cached, Skip or Fail.
type Step interface {
	Start()
	Detail(s string)
	Done(note string)
	Cached()
	Skip(reason string)
	Fail(note string)
	Running() bool
}

// Nop discards everything.
type Nop struct{}

func (Nop) Step(string) Step                 { return nopStep{} }
func (Nop) Phase(string, string, bool) Phase { return Nop{} }
func (Nop) Logf(string, ...any)              {}

type nopStep struct{}

func (nopStep) Start()        {}
func (nopStep) Detail(string) {}
func (nopStep) Done(string)   {}
func (nopStep) Cached()       {}
func (nopStep) Skip(string)   {}
func (nopStep) Fail(string)   {}
func (nopStep) Running() bool { return false }

// Recorder keeps a log of events, for tests: "start Connect over ssh", "done Connect over
// ssh: 192.168.64.2", "fail Join tailnet", "log ...".
type Recorder struct {
	mu     sync.Mutex
	Events []string
}

func (r *Recorder) add(s string) {
	r.mu.Lock()
	r.Events = append(r.Events, s)
	r.mu.Unlock()
}

// Step implements Reporter.
func (r *Recorder) Step(label string) Step { return &recStep{r: r, label: label} }

// Phase implements Reporter.
func (r *Recorder) Phase(label, _ string, _ bool) Phase { r.add("phase " + label); return r }

// Logf implements Reporter.
func (r *Recorder) Logf(format string, a ...any) { r.add("log " + fmt.Sprintf(format, a...)) }

// String is the event log, one per line.
func (r *Recorder) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.Events, "\n")
}

type recStep struct {
	r       *Recorder
	label   string
	running bool
}

func (s *recStep) Start()        { s.running = true; s.r.add("start " + s.label) }
func (s *recStep) Detail(string) {}
func (s *recStep) Done(n string) { s.end("done", n) }
func (s *recStep) Cached()       { s.end("cached", "") }
func (s *recStep) Skip(n string) { s.end("skip", n) }
func (s *recStep) Fail(n string) { s.end("fail", n) }
func (s *recStep) Running() bool { return s.running }

func (s *recStep) end(kind, note string) {
	s.running = false
	if note != "" {
		s.r.add(kind + " " + s.label + ": " + note)
		return
	}
	s.r.add(kind + " " + s.label)
}
