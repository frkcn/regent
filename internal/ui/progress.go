// Package ui renders task progress: a live checklist with spinners and timers in a
// terminal, plain lines otherwise.
package ui

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/term"
)

type state int

const (
	pending state = iota
	running
	done
	cached
	failed
	skipped
)

// Task is one line of a Progress.
type Task struct {
	p      *Progress
	label  string
	state  state
	start  time.Time
	end    time.Time
	note   string // shown after the label when finished, e.g. "cached" or a version
	detail string // latest activity, shown dimmed while running
}

// Progress is a list of tasks drawn to a writer (normally stderr).
type Progress struct {
	mu      sync.Mutex
	out     io.Writer
	tty     bool
	tasks   []*Task
	drawn   int // lines drawn last time (tty only)
	stopped bool
	ticker  *time.Ticker
	quit    chan struct{}
	wg      sync.WaitGroup
}

var ansi = regexp.MustCompile("\x1b\\[[0-9;]*[A-Za-z]")

var frames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// New starts a progress display on stderr.
func New() *Progress {
	p := &Progress{out: os.Stderr, tty: term.IsTerminal(int(os.Stderr.Fd())) && os.Getenv("TERM") != "dumb"}
	if p.tty {
		p.ticker = time.NewTicker(100 * time.Millisecond)
		p.quit = make(chan struct{})
		p.wg.Add(1)
		go func() {
			defer p.wg.Done()
			for {
				select {
				case <-p.ticker.C:
					p.mu.Lock()
					p.redraw()
					p.mu.Unlock()
				case <-p.quit:
					return
				}
			}
		}()
	}
	return p
}

// Add appends a pending task.
func (p *Progress) Add(label string) *Task {
	p.mu.Lock()
	defer p.mu.Unlock()
	t := &Task{p: p, label: label}
	p.tasks = append(p.tasks, t)
	return t
}

// Stop draws the final state and stops animating. Safe to call more than once.
func (p *Progress) Stop() {
	if p.tty && p.quit != nil {
		close(p.quit)
		p.wg.Wait()
		p.ticker.Stop()
		p.quit = nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped {
		return
	}
	if p.tty {
		p.redraw()
		p.drawn = 0 // keep what's on screen
	}
	p.stopped = true
}

// Logf prints a message above the task list.
func (p *Progress) Logf(format string, a ...any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.stopped {
		p.clear()
	}
	fmt.Fprintf(p.out, format+"\n", a...)
	p.redraw()
}

// Start marks the task running.
func (t *Task) Start() *Task {
	t.p.mu.Lock()
	defer t.p.mu.Unlock()
	if t.state != pending && t.state != running {
		return t // finished stages don't restart
	}
	if t.state == running {
		return t
	}
	wasPending := t.state == pending
	if wasPending {
		t.start = time.Now()
	}
	t.state = running
	if !t.p.tty && wasPending {
		fmt.Fprintf(t.p.out, "… %s\n", t.label)
	}
	return t
}

// Detail sets the dimmed activity line of a running task.
func (t *Task) Detail(s string) {
	t.p.mu.Lock()
	t.detail = s
	t.p.mu.Unlock()
}

// Done marks the task finished, with an optional note.
func (t *Task) Done(note string) { t.finish(done, note) }

// Cached marks the task as not needing work.
func (t *Task) Cached() { t.finish(cached, "cached") }

// Skip marks the task as not run, with a reason.
func (t *Task) Skip(reason string) { t.finish(skipped, reason) }

// Fail marks the task failed.
func (t *Task) Fail(note string) { t.finish(failed, note) }

// Running reports whether the task has started and not finished.
func (t *Task) Running() bool {
	t.p.mu.Lock()
	defer t.p.mu.Unlock()
	return t.state == running
}

func (t *Task) finish(s state, note string) {
	t.p.mu.Lock()
	defer t.p.mu.Unlock()
	if t.state != running {
		if t.state != pending {
			return // already finished (e.g. a stage BuildKit reports twice)
		}
		t.start = time.Now()
	}
	t.state, t.end, t.note, t.detail = s, time.Now(), note, ""
	if !t.p.tty {
		fmt.Fprintln(t.p.out, ansi.ReplaceAllString(t.line(0), ""))
	} else {
		t.p.redraw()
	}
}

const (
	dim   = "\033[2m"
	green = "\033[32m"
	red   = "\033[31m"
	cyan  = "\033[36m"
	reset = "\033[0m"
)

func (t *Task) line(frame int) string {
	el := ""
	switch t.state {
	case running:
		el = fmtDur(time.Since(t.start))
	case done, failed:
		el = fmtDur(t.end.Sub(t.start))
	}
	note := t.note
	if el != "" && note != "" {
		note = el + ", " + note
	} else if el != "" {
		note = el
	}
	if note != "" {
		note = " " + dim + "(" + note + ")" + reset
	}
	switch t.state {
	case pending:
		return "  " + dim + "○ " + t.label + reset
	case running:
		return "  " + cyan + frames[frame%len(frames)] + reset + " " + t.label + note
	case done:
		return "  " + green + "✓" + reset + " " + t.label + note
	case cached:
		return "  " + green + "✓" + reset + " " + t.label + note
	case skipped:
		return "  " + dim + "– " + t.label + note + reset
	default:
		return "  " + red + "✗" + reset + " " + t.label + note
	}
}

func fmtDur(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
}

func (p *Progress) clear() {
	if !p.tty || p.drawn == 0 {
		return
	}
	fmt.Fprintf(p.out, "\033[%dA\033[J", p.drawn)
	p.drawn = 0
}

func (p *Progress) redraw() {
	if !p.tty || p.stopped {
		return
	}
	width := 100
	if w, _, err := term.GetSize(int(os.Stderr.Fd())); err == nil && w > 20 {
		width = w
	}
	frame := int(time.Now().UnixMilli() / 100)
	var b strings.Builder
	n := 0
	for _, t := range p.tasks {
		b.WriteString(t.line(frame))
		b.WriteString("\033[K\n")
		n++
		if t.state == running && t.detail != "" {
			b.WriteString("      " + dim + truncate(t.detail, width-8) + reset + "\033[K\n")
			n++
		}
	}
	if p.drawn > 0 {
		fmt.Fprintf(p.out, "\033[%dA", p.drawn)
	}
	fmt.Fprint(p.out, b.String())
	if n < p.drawn {
		fmt.Fprint(p.out, "\033[J")
	}
	p.drawn = n
}

func truncate(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 {
			return ' '
		}
		return r
	}, s)
	if n < 1 || utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}
