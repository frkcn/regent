package tui

import (
	"context"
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

func TestBusyStateStaysUntilAFreshList(t *testing.T) {
	m := newDash(env.Row{Name: "a", State: "running"})
	m = send(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("s")})
	if m.busy["a"] != "stopping" {
		t.Fatalf("busy = %q, want stopping", m.busy["a"])
	}
	// Keys that act on it wait.
	m = send(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")})
	if m.mode != modeBrowse || !strings.Contains(m.status, "is stopping") {
		t.Errorf("delete started on a busy environment (mode %d, status %q)", m.mode, m.status)
	}
	m = send(m, actionMsg{name: "a", verb: "Stop"})
	if m.busy["a"] != "stopping" {
		t.Error("busy cleared before a list showed the new state")
	}
	m = send(m, rowsMsg{rows: []env.Row{{Name: "a", State: "running"}}, gen: m.gen - 1})
	if m.busy["a"] == "" || m.rows[0].State != "running" {
		t.Error("stale list applied")
	}
	m = send(m, rowsMsg{rows: []env.Row{{Name: "a", State: "stopped"}}, gen: m.gen})
	if m.busy["a"] != "" || m.rows[0].State != "stopped" {
		t.Errorf("after a fresh list: busy %q, state %s", m.busy["a"], m.rows[0].State)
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
	if msg := cmd(); msg.(desktopOpenMsg).name != "b" || asked != 1 {
		t.Errorf("msg %+v, asked %d", msg, asked)
	}
}

func TestDesktopStatusGoesWhenItCloses(t *testing.T) {
	m := newDash(env.Row{Name: "b", State: "running", Desktop: true})
	m.desktopStatus("b", "Opened b's desktop in a Rex tab, open until you close the tab")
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
