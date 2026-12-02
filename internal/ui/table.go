package ui

import (
	"io"
	"strings"
	"unicode/utf8"
)

// Width is the visible width of s (ANSI sequences don't count).
func Width(s string) int { return utf8.RuneCountInString(ansiRE.ReplaceAllString(s, "")) }

// Pad right-pads s with spaces to visible width w.
func Pad(s string, w int) string {
	if n := Width(s); n < w {
		return s + strings.Repeat(" ", w-n)
	}
	return s
}

// StateText shows a machine state with its role color: running, stopped, missing.
func StateText(t Theme, s string) string {
	switch s {
	case "running":
		return t.Paint(Success, t.G(GRunning)+" running")
	case "missing":
		return t.Paint(Error, t.G(GFailed)+" missing")
	default:
		return t.Dim(t.G(GPending) + " " + s)
	}
}

// Table writes rows in columns two spaces apart, aligned by visible width, so colored
// cells line up. The header row is drawn muted.
func Table(w io.Writer, t Theme, header []string, rows [][]string) {
	widths := make([]int, len(header))
	for i, h := range header {
		widths[i] = Width(h)
	}
	for _, r := range rows {
		for i, c := range r {
			if i < len(widths) && Width(c) > widths[i] {
				widths[i] = Width(c)
			}
		}
	}
	line := func(cells []string, dim bool) {
		var b strings.Builder
		for i, c := range cells {
			if i == len(cells)-1 {
				b.WriteString(c)
			} else {
				b.WriteString(Pad(c, widths[i]+2))
			}
		}
		s := strings.TrimRight(b.String(), " ")
		if dim {
			s = t.Dim(s)
		}
		io.WriteString(w, s+"\n")
	}
	line(header, true)
	for _, r := range rows {
		line(r, false)
	}
}
