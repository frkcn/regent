package tui

import (
	"context"
	"fmt"
	"net"
	"regexp"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/frkcn/regent/internal/env"
	"github.com/frkcn/regent/internal/ui"
)

func newDash(rows ...env.Row) dashModel {
	m := dashModel{ctx: context.Background(), t: ui.Stdout, busy: map[string]string{}, settled: map[string]bool{}, desktops: map[string]*desktop{}, opening: map[string]bool{},
		list: func(context.Context) ([]env.Row, error) { return nil, nil }, width: 100, height: 30}
	nm, _ := m.Update(rowsMsg{rows: rows})
	return nm.(dashModel)
}

func send(m dashModel, msg tea.Msg) dashModel {
	nm, _ := m.Update(msg)
	return nm.(dashModel)
}

func names(m dashModel) string {
	var s []string
	for _, r := range m.rows {
		s = append(s, r.Name)
	}
	return strings.Join(s, ",")
}

func TestDeletedEnvironmentLeavesAtOnce(t *testing.T) {
	m := newDash(env.Row{Name: "a", State: "running"}, env.Row{Name: "b", State: "running"})
	m.busy["a"] = "deleting"
	if !strings.Contains(m.View(), "deleting…") {
		t.Error("no deleting state while rm runs")
	}
	m = send(m, actionMsg{name: "a", verb: "Delete"})
	if names(m) != "b" {
		t.Fatalf("rows after delete = %s, want b", names(m))
	}
	// A list started before rm finished still has it: dropped.
	m = send(m, rowsMsg{rows: []env.Row{{Name: "a", State: "running"}, {Name: "b", State: "running"}}, gen: 0})
	if names(m) != "b" {
		t.Errorf("a stale list brought the deleted environment back: %s", names(m))
	}
	m = send(m, rowsMsg{rows: []env.Row{{Name: "b", State: "running"}}, gen: m.gen})
	if names(m) != "b" || m.cursor != 0 {
		t.Errorf("rows %s, cursor %d", names(m), m.cursor)
	}
}

func TestStopShowsAtOnce(t *testing.T) {
	m := newDash(env.Row{Name: "a", State: "running"})
	m = send(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("s")})
	if m.busy["a"] != "stopping" || !strings.Contains(m.View(), "● stopping…") {
		t.Fatalf("busy = %q:\n%s", m.busy["a"], m.View())
	}
	// It animates with color only: frames differ, the text and where it is don't.
	m.t = ui.Theme{Color: true, TrueColor: true}
	f0 := m.View()
	for i := 0; i < 5; i++ {
		m = send(m, spinMsg{})
	}
	f5 := m.View()
	if f0 == f5 {
		t.Error("no animation")
	}
	if plain(f0) != plain(f5) {
		t.Errorf("the text moved between frames:\n%s\n---\n%s", plain(f0), plain(f5))
	}
	m.t = ui.Stdout
	// Keys that act on it wait.
	m = send(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")})
	if m.mode != modeBrowse || !strings.Contains(m.status, "is stopping") {
		t.Errorf("delete started on a busy environment (mode %d, status %q)", m.mode, m.status)
	}
	// Done: the row says stopped right away, and a list from before can't undo it.
	m = send(m, actionMsg{name: "a", verb: "Stop"})
	if m.busy["a"] != "" || m.rows[0].State != "stopped" || m.status != "Stopped a" {
		t.Errorf("after stop: busy %q, state %s, status %q", m.busy["a"], m.rows[0].State, m.status)
	}
	m = send(m, rowsMsg{rows: []env.Row{{Name: "a", State: "running"}}, gen: m.gen - 1})
	if m.rows[0].State != "stopped" {
		t.Error("stale list applied")
	}
	// The spinner stops once nothing is busy.
	if m = send(m, spinMsg{}); m.spinning {
		t.Error("spinner still ticking")
	}
}

func TestFailedActionSaysWhy(t *testing.T) {
	m := newDash(env.Row{Name: "a", State: "running"})
	m.busy["a"] = "deleting"
	m = send(m, actionMsg{name: "a", verb: "Delete", err: context.Canceled, out: "✓ Stop\n✗ Delete a failed\n  container busy\n"})
	if m.statusOK || m.status != "Delete a failed: container busy" {
		t.Errorf("status = %q", m.status)
	}
	if names(m) != "a" {
		t.Error("a failed delete removed the row")
	}
}

func TestDesktopKeyOnlyForDesktops(t *testing.T) {
	m := newDash(env.Row{Name: "a", State: "running"}, env.Row{Name: "b", State: "running", Desktop: true})
	if strings.Contains(m.View(), "desktop") {
		t.Error("desktop key shown for an environment without one")
	}
	m = send(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("o")})
	if m.statusOK || !strings.Contains(m.status, "has no desktop") {
		t.Errorf("status = %q", m.status)
	}
	m = send(m, tea.KeyMsg{Type: tea.KeyDown})
	if v := m.View(); !strings.Contains(v, "o desktop") || !strings.Contains(v, "Desktop   closed") {
		t.Errorf("desktop key missing:\n%s", v)
	}
	// Open elsewhere (a Rex tab): the next list says so, without the token; closed again: back.
	m = send(m, desktopsMsg{map[string]string{"b": "http://localhost:4100/#token=secret"}})
	if v := m.View(); !strings.Contains(v, "● open  http://localhost:4100/") || strings.Contains(v, "secret") || !strings.Contains(v, "o show desktop") {
		t.Errorf("open desktop not shown (or token shown):\n%s", v)
	}
	m = send(m, desktopsMsg{map[string]string{}})
	if v := m.View(); !strings.Contains(v, "Desktop   closed") {
		t.Errorf("closed desktop still shown open:\n%s", v)
	}
}

func TestDesktopOpensOnce(t *testing.T) {
	m := newDash(env.Row{Name: "b", State: "running", Desktop: true})
	asked := 0
	m.findDesktop = func(context.Context, string) string { asked++; return "" }
	nm, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("o")})
	m = nm.(dashModel)
	if cmd == nil || !m.opening["b"] {
		t.Fatal("o didn't start opening the desktop")
	}
	// A second o while the first is under way opens nothing.
	if _, cmd2 := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("o")}); cmd2 != nil {
		t.Error("a second o started another desktop")
	}
	var got desktopOpenMsg
	for _, c := range cmd().(tea.BatchMsg) {
		if c == nil {
			continue
		}
		if msg, ok := c().(desktopOpenMsg); ok {
			got = msg
		}
	}
	if got.name != "b" || asked != 1 {
		t.Errorf("msg %+v, asked %d", got, asked)
	}
}

func TestDesktopStatusGoesWhenItCloses(t *testing.T) {
	m := newDash(env.Row{Name: "b", State: "running", Desktop: true})
	m.desktopStatus("b", "Opened b's desktop in a Rex tab, open until you close the tab")
	m.opening["b"] = true // just opened in a Rex tab
	m = send(m, desktopsMsg{map[string]string{"b": "http://localhost:4100/"}})
	if m.status == "" {
		t.Fatal("status cleared while the desktop is open")
	}
	m = send(m, desktopsMsg{map[string]string{}})
	if m.status != "" {
		t.Errorf("status still %q after the desktop closed", m.status)
	}
}

func TestEndpoints(t *testing.T) {
	m := newDash(env.Row{Name: "a", State: "running", Tailscale: true, TailnetURL: "https://regent-a.example.ts.net"}, env.Row{Name: "b", State: "running"})
	v := m.View()
	for _, want := range []string{"SSH       ssh://regent-a", "Tailnet   https://regent-a.example.ts.net", "c copy address"} {
		if !strings.Contains(v, want) {
			t.Errorf("missing %q:\n%s", want, v)
		}
	}
	if strings.Contains(v, "Rex.app") {
		t.Error("old Rex.app line still shown")
	}
	if hostAddress(&m.rows[0]) != "https://regent-a.example.ts.net" || hostAddress(&m.rows[1]) != "ssh://regent-b" {
		t.Error("wrong address to copy")
	}
}

func manyRows(n int) []env.Row {
	var rows []env.Row
	for i := 0; i < n; i++ {
		rows = append(rows, env.Row{Name: fmt.Sprintf("env%02d", i), State: "running", Agents: []string{"claude-code", "codex"},
			Tailscale: true, TailnetURL: fmt.Sprintf("https://regent-env%02d.tail1234.ts.net", i), CPUs: 4, Memory: "8G", Desktop: true,
			Image: "regent/linux:cbe2c70bb3a5", Profile: "linux"})
	}
	return rows
}

func TestViewFitsTheTerminal(t *testing.T) {
	for _, size := range [][2]int{{140, 40}, {100, 30}, {80, 24}, {60, 20}, {40, 12}, {30, 8}} {
		m := newDash(manyRows(12)...)
		m.width, m.height = size[0], size[1]
		m.status, m.statusOK = "Copied https://regent-env00.tail1234.ts.net · in Rex.app: Add Remote Host…", true
		for _, cur := range []int{0, 11} {
			m.cursor = cur
			v := m.View()
			lines := strings.Split(v, "\n")
			if len(lines) > size[1] {
				t.Errorf("%dx%d: %d lines", size[0], size[1], len(lines))
			}
			for _, l := range lines {
				if ui.Width(l) > size[0] {
					t.Errorf("%dx%d: line %d wide: %q", size[0], size[1], ui.Width(l), l)
				}
			}
			if want := fmt.Sprintf("env%02d", cur); !strings.Contains(v, "› "+want) {
				t.Errorf("%dx%d: the selected row %s isn't shown:\n%s", size[0], size[1], want, v)
			}
			if !strings.Contains(v, "quit") {
				t.Errorf("%dx%d: keys cut off:\n%s", size[0], size[1], v)
			}
		}
	}
}

func TestColumnsDropAsItNarrows(t *testing.T) {
	m := newDash(manyRows(2)...)
	m.width = 100
	if v := m.View(); !strings.Contains(v, "claude-code codex") || !strings.Contains(v, "MEM") {
		t.Errorf("wide: all columns expected:\n%s", v)
	}
	// Agents give way first (cut with …), so CPU and MEM stay in a small pane.
	m.width = 60
	if v := m.View(); !strings.Contains(v, "claude-c") || !strings.Contains(v, "…") || !strings.Contains(v, "MEM") {
		t.Errorf("60 columns: agents cut, CPU and MEM kept:\n%s", v)
	}
	m.width = 45
	if v := m.View(); strings.Contains(v, "AGENTS") || !strings.Contains(v, "CPU") || !strings.Contains(v, "MEM") {
		t.Errorf("45 columns: agents gone, CPU and MEM kept:\n%s", v)
	}
}

func TestKeysStayOnOneLine(t *testing.T) {
	for _, w := range []int{140, 100, 80, 60, 40} {
		m := newDash(manyRows(3)...)
		m.width, m.height = w, 30
		lines := strings.Split(m.View(), "\n")
		last := lines[len(lines)-1]
		if !strings.HasSuffix(last, "quit") || !strings.Contains(last, "? help") || !strings.Contains(lines[len(lines)-2], "───") {
			t.Errorf("%d: keys not on one line ending in ? help • q quit:\n%s", w, strings.Join(lines[len(lines)-3:], "\n"))
		}
	}
	// s says what it will do.
	m := newDash(env.Row{Name: "a", State: "stopped"})
	if !strings.Contains(m.View(), "s start") {
		t.Error("a stopped environment's key isn't s start")
	}
}

func TestHelpShowsEveryKey(t *testing.T) {
	m := newDash(manyRows(2)...)
	m = send(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("?")})
	v := m.View()
	for _, k := range []string{"Keys", "reset: a fresh system", "copy its address", "close help"} {
		if !strings.Contains(v, k) {
			t.Errorf("help lacks %q:\n%s", k, v)
		}
	}
	nm, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m = nm.(dashModel); m.help || cmd != nil {
		t.Error("esc didn't just close the help")
	}
}

func TestDesktopOpenWhileItsPortListens(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	m := newDash(env.Row{Name: "b", State: "running", Desktop: true, DesktopPort: port})
	m = send(m, m.checkDesktops()())
	if m.desktopURL("b") != fmt.Sprintf("http://localhost:%d/", port) {
		t.Errorf("open desktop not seen: %q", m.desktopURL("b"))
	}
	l.Close()
	m = send(m, m.checkDesktops()())
	if m.desktopURL("b") != "" {
		t.Error("closed desktop still open")
	}
}

func TestColumnsDontMoveWhenBusy(t *testing.T) {
	m := newDash(env.Row{Name: "a", State: "running", Agents: []string{"claude-code"}}, env.Row{Name: "b", State: "stopped", Agents: []string{"codex"}})
	col := func(m dashModel) int {
		for _, l := range strings.Split(m.View(), "\n") {
			if i := strings.Index(l, "AGENTS"); i >= 0 {
				return i
			}
		}
		return -1
	}
	before := col(m)
	m.busy["a"] = "deleting"
	if after := col(m); after != before {
		t.Errorf("AGENTS moved from %d to %d when a row got busy", before, after)
	}
}

var ansiRE = regexp.MustCompile("\x1b\\[[0-9;]*m")

func plain(s string) string { return ansiRE.ReplaceAllString(s, "") }

func TestSavedListShowsAtOnce(t *testing.T) {
	m := newDash(env.Row{Name: "a", Agents: []string{"claude-code"}, CPUs: 4, Memory: "8G"})
	m.loaded = false // only the saved list so far: no states
	v := plain(m.View())
	if strings.Contains(v, "Loading") || !strings.Contains(v, "a ") || !strings.Contains(v, "claude-code") || !strings.Contains(v, "…") {
		t.Errorf("the saved list doesn't show while the states load:\n%s", v)
	}
	if strings.Contains(v, "running") {
		t.Errorf("claims to know what's running before asking:\n%s", v)
	}
	if m2 := send(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("s")}); m2.busy["a"] != "" {
		t.Error("s acted on an environment whose state isn't known yet")
	}
	m = send(m, rowsMsg{rows: []env.Row{{Name: "a", State: "running", Agents: []string{"claude-code"}, CPUs: 4, Memory: "8G"}}})
	if v := plain(m.View()); !strings.Contains(v, "● running") || !strings.Contains(v, "1 running") {
		t.Errorf("the states don't fill in:\n%s", v)
	}
}

func TestProtectedRefusesDeleteAtOnce(t *testing.T) {
	m := newDash(env.Row{Name: "keep", State: "running", Protected: true})
	if !strings.Contains(m.View(), "keep (protected)") {
		t.Errorf("protection not shown:\n%s", m.View())
	}
	m = send(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")})
	if m.mode == modeDelete || m.statusOK || !strings.Contains(m.status, "regent unprotect keep") {
		t.Errorf("mode %v, status %q: want a refusal before asking for the name", m.mode, m.status)
	}
}
