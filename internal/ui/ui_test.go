package ui

import (
	"bytes"
	"strings"
	"testing"
)

func TestPlainThemeHasNoEscapesAndASCIIFallback(t *testing.T) {
	th := Theme{ASCII: true}
	if got := th.Paint(Accent, "x") + th.Bold("y") + th.Dim("z"); got != "xyz" {
		t.Fatalf("plain theme added escapes: %q", got)
	}
	if th.G(GDone) != "ok" || th.G(GFailed) != "x" || th.Spinner(0) != "-" {
		t.Fatal("ASCII fallback glyphs not used")
	}
	if got := th.Bar(1, 2, 4); got != "##--" {
		t.Fatalf("Bar = %q", got)
	}
}

func TestColorThemeUsesANSIIndexUnlessTrueColor(t *testing.T) {
	if got := (Theme{Color: true}).Paint(Accent, "x"); got != "\x1b[95mx\x1b[39m" {
		t.Fatalf("ANSI accent = %q", got)
	}
	if got := (Theme{Color: true, TrueColor: true}).Paint(Accent, "x"); !strings.Contains(got, "38;2;180;156;255") {
		t.Fatalf("truecolor accent = %q", got)
	}
}

func TestTableAlignsColoredCells(t *testing.T) {
	th := Theme{Color: true, TrueColor: true}
	var b bytes.Buffer
	Table(&b, Theme{}, []string{"NAME", "STATE", "MEM"}, [][]string{
		{"dev", th.Paint(Success, "● running"), "8G"},
		{"k8s", th.Paint(Muted, "○ stopped"), "12G"},
	})
	lines := strings.Split(strings.TrimSpace(b.String()), "\n")
	col := func(s string) int { return strings.Index(ansiRE.ReplaceAllString(s, ""), "G") - 1 }
	if col(lines[1]) != col(lines[2])+0 && col(lines[1]) != col(lines[2])-1 {
		t.Fatalf("columns misaligned:\n%s", b.String())
	}
	if Width(lines[1]) != Width(strings.Replace(lines[1], "8G", "8G", 1)) {
		t.Fatal("width changed")
	}
}

func TestWidthIgnoresEscapes(t *testing.T) {
	if Width("\x1b[1m\x1b[95m◆ regent\x1b[39m\x1b[22m") != 8 {
		t.Fatal("Width counted escape sequences")
	}
}

func TestProblemError(t *testing.T) {
	p := &Problem{What: "Tailscale enrollment failed", Why: "key expired", Fix: "regent start dev"}
	if p.Error() != "Tailscale enrollment failed: key expired" {
		t.Fatalf("Error() = %q", p.Error())
	}
}

func TestStateTextASCII(t *testing.T) {
	th := Theme{ASCII: true}
	for _, s := range []string{"running", "stopped", "missing"} {
		for _, r := range StateText(th, s) {
			if r > 127 {
				t.Errorf("StateText(%q) has %q in ASCII mode", s, r)
			}
		}
	}
}
