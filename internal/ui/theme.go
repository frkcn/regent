package ui

import (
	"fmt"
	"os"
	"strings"

	"golang.org/x/term"
)

// Role is a semantic color. Commands ask for a role, never a color.
type Role int

const (
	Accent  Role = iota // brand mark, focused item, the command to run next
	Success             // done, healthy
	Warning             // needs attention, still works
	Error               // failed
	Info                // running, spinner
	Muted               // timings, hints, metadata, pending
)

// ANSI palette indexes (follow the user's terminal theme) and truecolor values, used only
// when COLORTERM says the terminal supports them.
var roleANSI = map[Role]string{Accent: "95", Success: "92", Warning: "93", Error: "91", Info: "96", Muted: "90"}
var roleRGB = map[Role]string{Accent: "180;156;255", Success: "94;224;138", Warning: "245;196;81", Error: "255;128;128", Info: "86;212;232", Muted: "142;152;167"}

// ANSIIndex is the 16-color index of a role, for libraries that take one (lipgloss).
func ANSIIndex(r Role) string {
	switch r {
	case Accent:
		return "13"
	case Success:
		return "10"
	case Warning:
		return "11"
	case Error:
		return "9"
	case Info:
		return "14"
	default:
		return "8"
	}
}

// Theme decides colors and glyphs for one output stream.
type Theme struct {
	TTY       bool // the stream is a terminal: live redraw allowed
	Color     bool
	TrueColor bool
	ASCII     bool
}

// Detect builds the theme for a stream from the environment:
// NO_COLOR disables color, TERM=dumb disables color and live output and uses ASCII
// glyphs, REGENT_ASCII=1 uses ASCII glyphs.
func Detect(f *os.File) Theme {
	tty := term.IsTerminal(int(f.Fd()))
	dumb := os.Getenv("TERM") == "dumb"
	ct := strings.ToLower(os.Getenv("COLORTERM"))
	return Theme{
		TTY:       tty && !dumb,
		Color:     tty && !dumb && os.Getenv("NO_COLOR") == "",
		TrueColor: ct == "truecolor" || ct == "24bit",
		ASCII:     dumb || os.Getenv("REGENT_ASCII") == "1",
	}
}

// Stderr and Stdout are the themes of the two streams. Progress, prompts and
// diagnostics go to stderr; results go to stdout.
var (
	Stderr = Detect(os.Stderr)
	Stdout = Detect(os.Stdout)
)

// Paint colors s with a role.
func (t Theme) Paint(r Role, s string) string {
	if !t.Color || s == "" {
		return s
	}
	code := roleANSI[r]
	if t.TrueColor {
		code = "38;2;" + roleRGB[r]
	}
	return "\033[" + code + "m" + s + "\033[39m"
}

// Tint paints s with role r's color mixed toward white (k > 0) or toward a dark
// background (k < 0), by |k| up to 1: for animations that change only the color. Without
// truecolor it's Paint.
func (t Theme) Tint(r Role, k float64, s string) string {
	if !t.Color || s == "" {
		return s
	}
	if !t.TrueColor {
		return t.Paint(r, s)
	}
	var c [3]float64
	fmt.Sscanf(roleRGB[r], "%f;%f;%f", &c[0], &c[1], &c[2])
	target := [3]float64{255, 255, 255}
	if k < 0 {
		target, k = [3]float64{28, 32, 38}, -k
	}
	if k > 1 {
		k = 1
	}
	for i := range c {
		c[i] += (target[i] - c[i]) * k
	}
	return fmt.Sprintf("\033[38;2;%d;%d;%dm%s\033[39m", int(c[0]+0.5), int(c[1]+0.5), int(c[2]+0.5), s)
}

// Bold is for names: environment, host, command.
func (t Theme) Bold(s string) string {
	if !t.Color || s == "" {
		return s
	}
	return "\033[1m" + s + "\033[22m"
}

// Dim is Muted.
func (t Theme) Dim(s string) string { return t.Paint(Muted, s) }

// Glyph names.
type Glyph int

const (
	GDone Glyph = iota
	GPending
	GSkipped
	GFailed
	GWarning
	GFocus
	GBrand
	GArrow
	GRunning
	GBarFull
	GBarEmpty
	GEllipsis
)

var glyphs = map[Glyph][2]string{
	GDone:     {"✓", "ok"},
	GPending:  {"○", "."},
	GSkipped:  {"–", "-"},
	GFailed:   {"✗", "x"},
	GWarning:  {"!", "!"},
	GFocus:    {"›", ">"},
	GBrand:    {"◆", "*"},
	GArrow:    {"→", "->"},
	GRunning:  {"●", "*"},
	GEllipsis: {"…", "..."},
	GBarFull:  {"━", "#"},
	GBarEmpty: {"─", "-"},
}

var spinUnicode = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
var spinASCII = []string{"-", "\\", "|", "/"}

// G returns a glyph, or its ASCII fallback.
func (t Theme) G(g Glyph) string {
	if t.ASCII {
		return glyphs[g][1]
	}
	return glyphs[g][0]
}

// Spinner returns the spinner frame for a tick.
func (t Theme) Spinner(tick int) string {
	f := spinUnicode
	if t.ASCII {
		f = spinASCII
	}
	return f[tick%len(f)]
}

// Bar draws a progress bar of width cells.
func (t Theme) Bar(done, total, width int) string {
	if total <= 0 {
		total = 1
	}
	n := done * width / total
	return t.Paint(Accent, strings.Repeat(t.G(GBarFull), n)) + t.Dim(strings.Repeat(t.G(GBarEmpty), width-n))
}

// Header is the first line of a long command: what runs, on what.
func Header(command, meta string) {
	t := Stderr
	fmt.Fprintf(os.Stderr, "%s  %s  %s\n", t.Paint(Accent, t.Bold(t.G(GBrand)+" regent")), t.Bold(command), t.Dim(meta))
}

// Problem is an error with the shape every regent error has: what failed, why, and the
// command that fixes it.
type Problem struct {
	What string
	Why  string
	Fix  string
}

func (p *Problem) Error() string {
	s := p.What
	if p.Why != "" {
		s += ": " + p.Why
	}
	return s
}

// PrintError writes an error to stderr in the standard shape.
func PrintError(err error) {
	t := Stderr
	var p *Problem
	if pp, ok := err.(*Problem); ok {
		p = pp
	} else {
		p = &Problem{What: err.Error()}
	}
	what, rest, _ := strings.Cut(p.What, "\n")
	fmt.Fprintf(os.Stderr, "%s %s\n", t.Paint(Error, t.Bold(t.G(GFailed))), t.Bold(what))
	for _, block := range []string{rest, p.Why} {
		for _, line := range strings.Split(strings.TrimRight(block, "\n"), "\n") {
			if strings.TrimSpace(line) != "" {
				fmt.Fprintf(os.Stderr, "  %s\n", line)
			}
		}
	}
	if p.Fix != "" {
		for i, line := range strings.Split(p.Fix, "\n") {
			prefix := "  " + t.Dim(t.G(GArrow)) + " "
			if i > 0 {
				prefix = "    "
			}
			fmt.Fprintf(os.Stderr, "%s%s\n", prefix, line)
		}
	}
}

// Callout prints a hint or warning: glyph, message and an optional fix line.
func Callout(r Role, msg, fix string) {
	t := Stderr
	g := t.G(GWarning)
	if r == Info {
		g = "hint"
	}
	fmt.Fprintf(os.Stderr, "%s  %s\n", t.Paint(r, t.Bold(g)), msg)
	if fix != "" {
		fmt.Fprintf(os.Stderr, "   %s %s\n", t.Dim(t.G(GArrow)), t.Dim(fix))
	}
}
