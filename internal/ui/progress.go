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

	"github.com/frkcn/regent/internal/progress"
)

// Mode is how much a Progress shows.
type Mode int

const (
	// Full shows every step as a line (design option A). A folding group collapses to
	// one line when it completes.
	Full Mode = iota
	// Quiet shows one live line; each finished group or step leaves one line behind
	// (design option C).
	Quiet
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

// Task is one step of a Progress.
type Task struct {
	p      *Progress
	group  *Group
	label  string
	state  state
	start  time.Time
	end    time.Time
	note   string // shown after the label when finished
	detail string // latest activity, shown dimmed under a running task
}

// Group is a phase made of several tasks, such as the image build stages.
type Group struct {
	p         *Progress
	label     string // while running, e.g. "Image"
	doneLabel string // when complete, e.g. "Image built"
	fold      bool   // in Full mode, collapse to one line when complete
	tasks     []*Task
	committed bool // Quiet mode: its line has been printed
}

// Progress is a list of tasks drawn to stderr.
type Progress struct {
	mu      sync.Mutex
	out     io.Writer
	theme   Theme
	mode    Mode
	tasks   []*Task
	drawn   int
	stopped bool
	ticker  *time.Ticker
	quit    chan struct{}
	wg      sync.WaitGroup
}

var ansiRE = regexp.MustCompile("\x1b\\[[0-9;]*[A-Za-z]")

// New starts a progress display on stderr.
func New(mode Mode) *Progress {
	p := &Progress{out: os.Stderr, theme: Stderr, mode: mode}
	if p.theme.TTY {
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

// Step implements progress.Reporter.
func (p *Progress) Step(label string) progress.Step { return p.add(label) }

// Phase implements progress.Reporter.
func (p *Progress) Phase(label, doneLabel string, fold bool) progress.Phase {
	return &Group{p: p, label: label, doneLabel: doneLabel, fold: fold}
}

func (p *Progress) add(label string) *Task {
	p.mu.Lock()
	defer p.mu.Unlock()
	t := &Task{p: p, label: label}
	p.tasks = append(p.tasks, t)
	return t
}

// Step appends a task to the group.
func (g *Group) Step(label string) progress.Step {
	t := g.p.add(label)
	g.p.mu.Lock()
	t.group = g
	g.tasks = append(g.tasks, t)
	g.p.mu.Unlock()
	return t
}

// Stop draws the final state and stops animating. Safe to call more than once.
func (p *Progress) Stop() {
	if p.quit != nil {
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
	if p.theme.TTY {
		p.redraw()
		p.drawn = 0
	}
	p.stopped = true
}

// Logf prints a message above the live lines.
func (p *Progress) Logf(format string, a ...any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.clear()
	fmt.Fprintf(p.out, format+"\n", a...)
	p.redraw()
}

// Start marks the task running. A finished task stays finished.
func (t *Task) Start() {
	p := t.p
	p.mu.Lock()
	defer p.mu.Unlock()
	if t.state != pending {
		return
	}
	t.state, t.start = running, time.Now()
	if !p.theme.TTY && p.mode == Full {
		fmt.Fprintf(p.out, "%s %s\n", p.theme.Dim(p.theme.G(GEllipsis)), t.label)
	}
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
	p := t.p
	p.mu.Lock()
	defer p.mu.Unlock()
	if t.state != running && t.state != pending {
		return
	}
	if t.state == pending {
		t.start = time.Now()
	}
	t.state, t.end, t.note, t.detail = s, time.Now(), note, ""
	switch {
	case p.mode == Quiet:
		p.commitQuiet(t)
	case !p.theme.TTY:
		fmt.Fprintln(p.out, p.taskLine(t, 0))
	default:
		p.redraw()
	}
}

// commitQuiet prints the permanent line for a finished task or group in Quiet mode.
func (p *Progress) commitQuiet(t *Task) {
	var line string
	if g := t.group; g != nil {
		if t.state == failed {
			line = p.taskLine(t, 0)
		} else if g.complete() && !g.committed {
			g.committed = true
			line = p.groupLine(g)
		}
	} else {
		line = p.taskLine(t, 0)
	}
	if line == "" {
		return
	}
	p.clear()
	if !p.theme.Color {
		line = ansiRE.ReplaceAllString(line, "")
	}
	fmt.Fprintln(p.out, strings.TrimPrefix(line, "  "))
	p.redraw()
}

func (g *Group) complete() bool {
	for _, t := range g.tasks {
		if t.state != done && t.state != cached && t.state != skipped {
			return false
		}
	}
	return len(g.tasks) > 0
}

func (g *Group) span() (time.Duration, bool) {
	var first, last time.Time
	work := false
	for _, t := range g.tasks {
		if t.state == done {
			work = true
		}
		if first.IsZero() || t.start.Before(first) {
			first = t.start
		}
		if t.end.After(last) {
			last = t.end
		}
	}
	return last.Sub(first), work
}

func (p *Progress) groupLine(g *Group) string {
	th := p.theme
	d, work := g.span()
	note := "cached"
	if work {
		note = fmtDur(d)
		if g.fold {
			note = fmt.Sprintf("%s, %d stages", fmtDur(d), len(g.tasks))
		}
	}
	return "  " + th.Paint(Success, th.G(GDone)) + " " + g.doneLabel + " " + th.Dim("("+note+")")
}

func (p *Progress) taskLine(t *Task, tick int) string {
	th := p.theme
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
		note = " " + th.Dim("("+note+")")
	}
	switch t.state {
	case pending:
		return "  " + th.Dim(th.G(GPending)+" "+t.label)
	case running:
		return "  " + th.Paint(Info, th.Spinner(tick)) + " " + t.label + note
	case done, cached:
		return "  " + th.Paint(Success, th.G(GDone)) + " " + t.label + note
	case skipped:
		return "  " + th.Dim(th.G(GSkipped)+" "+t.label) + note
	default:
		return "  " + th.Paint(Error, th.G(GFailed)) + " " + t.label + note
	}
}

func fmtDur(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
}

func (p *Progress) clear() {
	if !p.theme.TTY || p.drawn == 0 {
		return
	}
	fmt.Fprintf(p.out, "\033[%dA\033[J", p.drawn)
	p.drawn = 0
}

// lines returns what the live area shows now.
func (p *Progress) lines(tick, width int) []string {
	var out []string
	if p.mode == Quiet {
		for _, t := range p.tasks {
			if t.state != running {
				continue
			}
			th := p.theme
			if g := t.group; g != nil {
				n := 0
				for _, x := range g.tasks {
					if x.state != pending && x.state != running {
						n++
					}
				}
				out = append(out, truncate(fmt.Sprintf("%s %s %s %d/%d %s %s %s", th.Paint(Info, th.Spinner(tick)), g.label, th.Bar(n, len(g.tasks), 20), n, len(g.tasks), th.Dim("·"), t.label, th.Dim(fmtDur(time.Since(g.tasks[0].start)))), width))
			} else {
				out = append(out, truncate(fmt.Sprintf("%s %s %s", th.Paint(Info, th.Spinner(tick)), t.label, th.Dim(fmtDur(time.Since(t.start)))), width))
			}
			break
		}
		return out
	}
	shown := map[*Group]bool{}
	for _, t := range p.tasks {
		if g := t.group; g != nil && g.fold && g.complete() {
			if !shown[g] {
				shown[g] = true
				out = append(out, p.groupLine(g))
			}
			continue
		}
		out = append(out, p.taskLine(t, tick))
		if t.state == running && t.detail != "" {
			out = append(out, "      "+p.theme.Dim(truncate(t.detail, width-8)))
		}
	}
	return out
}

func (p *Progress) redraw() {
	if !p.theme.TTY || p.stopped {
		return
	}
	width := 100
	if w, _, err := term.GetSize(int(os.Stderr.Fd())); err == nil && w > 20 {
		width = w
	}
	ls := p.lines(int(time.Now().UnixMilli()/100), width)
	var b strings.Builder
	if p.drawn > 0 {
		fmt.Fprintf(&b, "\033[%dA", p.drawn)
	}
	for _, l := range ls {
		b.WriteString(l)
		b.WriteString("\033[K\n")
	}
	if len(ls) < p.drawn {
		b.WriteString("\033[J")
	}
	fmt.Fprint(p.out, b.String())
	p.drawn = len(ls)
}

// truncate shortens s to n visible characters (ANSI sequences don't count).
func truncate(s string, n int) string {
	plain := ansiRE.ReplaceAllString(s, "")
	if n < 1 || utf8.RuneCountInString(plain) <= n {
		return s
	}
	if plain != s {
		// Colored text: drop color rather than cut inside an escape sequence.
		s = plain
	}
	s = strings.Map(func(r rune) rune {
		if r < 0x20 {
			return ' '
		}
		return r
	}, s)
	r := []rune(s)
	return string(r[:n-1]) + "…"
}
