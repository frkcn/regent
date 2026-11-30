// Package tui is regent's full-screen dashboard (regent with no arguments).
package tui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/frkcn/regent/internal/env"
	"github.com/frkcn/regent/internal/store"
	"github.com/frkcn/regent/internal/ui"
)

// Run opens the dashboard. list returns the environments to show; it is called again
// every few seconds and after each action.
func Run(ctx context.Context, list func(context.Context) ([]env.Row, error)) error {
	m := dashModel{ctx: ctx, t: ui.Stdout, list: list}
	_, err := tea.NewProgram(m, tea.WithAltScreen(), tea.WithContext(ctx)).Run()
	if err == tea.ErrProgramKilled {
		return nil
	}
	return err
}

type dashMode int

const (
	modeBrowse dashMode = iota
	modeNew
	modeDelete
)

type dashModel struct {
	ctx      context.Context
	list     func(context.Context) ([]env.Row, error)
	t        ui.Theme
	rows     []env.Row
	loaded   bool
	cursor   int
	width    int
	height   int
	mode     dashMode
	input    string
	status   string
	statusOK bool
}

type rowsMsg struct {
	rows []env.Row
	err  error
}
type tickMsg struct{}
type execDoneMsg struct {
	what string
	err  error
}

func (m dashModel) load() tea.Cmd {
	return func() tea.Msg {
		rows, err := m.list(m.ctx)
		return rowsMsg{rows, err}
	}
}

func tick() tea.Cmd {
	return tea.Tick(3*time.Second, func(time.Time) tea.Msg { return tickMsg{} })
}

func (m dashModel) Init() tea.Cmd { return tea.Batch(m.load(), tick()) }

func (m dashModel) selected() *env.Row {
	if m.cursor >= 0 && m.cursor < len(m.rows) {
		return &m.rows[m.cursor]
	}
	return nil
}

// runSelf suspends the dashboard and runs a regent command in the terminal, so its
// progress shows as usual; it waits for Enter before returning.
func runSelf(what string, args ...string) tea.Cmd {
	self, err := os.Executable()
	if err != nil {
		return func() tea.Msg { return execDoneMsg{what, err} }
	}
	script := `"$0" "$@"; status=$?; printf '
Press Enter to return to the dashboard '; read _; exit $status`
	c := exec.Command("sh", append([]string{"-c", script, self}, args...)...)
	return tea.ExecProcess(c, func(err error) tea.Msg { return execDoneMsg{what, err} })
}

func (m dashModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case rowsMsg:
		if msg.err == nil {
			m.rows, m.loaded = msg.rows, true
			if m.cursor >= len(m.rows) {
				m.cursor = len(m.rows) - 1
			}
			if m.cursor < 0 {
				m.cursor = 0
			}
		}
	case tickMsg:
		return m, tea.Batch(m.load(), tick())
	case execDoneMsg:
		if msg.err != nil {
			m.status, m.statusOK = msg.what+" failed", false
		} else {
			m.status, m.statusOK = msg.what+" done", true
		}
		return m, m.load()
	case tea.KeyMsg:
		if m.mode != modeBrowse {
			return m.updateInput(msg)
		}
		switch msg.String() {
		case "q", "esc", "ctrl+c":
			return m, tea.Quit
		case "up", "k":
			if m.cursor > 0 {
				m.cursor--
			}
		case "down", "j":
			if m.cursor < len(m.rows)-1 {
				m.cursor++
			}
		case "n":
			m.mode, m.input, m.status = modeNew, "", ""
		case "d":
			if m.selected() != nil {
				m.mode, m.input, m.status = modeDelete, "", ""
			}
		case "r":
			if r := m.selected(); r != nil {
				return m, runSelf("Reset "+r.Name, "reset", r.Name)
			}
		case "s":
			if r := m.selected(); r != nil {
				if r.State == "running" {
					return m, runSelf("Stop "+r.Name, "stop", r.Name)
				}
				return m, runSelf("Start "+r.Name, "start", r.Name)
			}
		case "enter":
			if r := m.selected(); r != nil {
				return m.open(r)
			}
		}
	}
	return m, nil
}

// open starts a shell in the environment: in a new Rex tab when the dashboard runs in
// Rex, otherwise in this terminal.
func (m dashModel) open(r *env.Row) (tea.Model, tea.Cmd) {
	if r.State != "running" {
		m.status, m.statusOK = r.Name+" isn't running; press s to start it", false
		return m, nil
	}
	alias := store.ContainerName(r.Name)
	if os.Getenv("REX_BLOCK") != "" {
		err := exec.Command("rex", "window", "new", r.Name, "--", "ssh", "-t", alias).Run()
		if err != nil {
			m.status, m.statusOK = "Couldn't open a Rex tab: "+err.Error(), false
		} else {
			m.status, m.statusOK = "Opened "+r.Name+" in a new Rex tab", true
		}
		return m, nil
	}
	return m, tea.ExecProcess(exec.Command("ssh", "-t", alias), func(err error) tea.Msg { return execDoneMsg{"Shell in " + r.Name, err} })
}

func (m dashModel) updateInput(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc, tea.KeyCtrlC:
		m.mode, m.input = modeBrowse, ""
	case tea.KeyBackspace:
		if len(m.input) > 0 {
			m.input = m.input[:len(m.input)-1]
		}
	case tea.KeyEnter:
		mode, input := m.mode, strings.TrimSpace(m.input)
		m.mode, m.input = modeBrowse, ""
		switch mode {
		case modeNew:
			if err := store.ValidName(input); err != nil {
				m.status, m.statusOK = err.Error(), false
				return m, nil
			}
			return m, runSelf("Create "+input, "create", input)
		case modeDelete:
			r := m.selected()
			if r == nil || input != r.Name {
				m.status, m.statusOK = "Not deleted: the name didn't match", false
				return m, nil
			}
			return m, runSelf("Delete "+r.Name, "rm", r.Name, "--yes")
		}
	case tea.KeyRunes, tea.KeySpace:
		m.input += string(msg.Runes)
	}
	return m, nil
}

func (m dashModel) View() string {
	t := m.t
	w := m.width
	if w <= 0 {
		w = 100
	}
	rule := t.Dim(strings.Repeat(t.G(ui.GBarEmpty), w))
	var b strings.Builder

	running := 0
	for _, r := range m.rows {
		if r.State == "running" {
			running++
		}
	}
	left := t.Paint(ui.Accent, t.Bold(t.G(ui.GBrand)+" regent")) + "   " + t.Dim(fmt.Sprintf("%d environments · %d running", len(m.rows), running))
	b.WriteString(left + "\n" + rule + "\n")

	if !m.loaded {
		b.WriteString("  " + t.Dim("Loading…") + "\n")
	} else if len(m.rows) == 0 {
		b.WriteString("\n  No environments yet. Press " + t.Paint(ui.Accent, "n") + " to create one.\n")
	} else {
		cols := []string{"NAME", "STATE", "AGENTS", "TAILNET", "CPU", "MEM"}
		cells := [][]string{}
		for _, r := range m.rows {
			ag := strings.Join(r.Agents, " ")
			if ag == "" {
				ag = "–"
			}
			ts := strings.TrimPrefix(r.TailnetURL, "https://")
			if !r.Tailscale {
				ts = "off"
			} else if ts == "" {
				ts = "pending"
			}
			cells = append(cells, []string{r.Name, ui.StateText(t, r.State), ag, ts, fmt.Sprint(r.CPUs), r.Memory})
		}
		widths := make([]int, len(cols))
		for i, c := range cols {
			widths[i] = ui.Width(c)
		}
		for _, row := range cells {
			for i, c := range row {
				if ui.Width(c) > widths[i] {
					widths[i] = ui.Width(c)
				}
			}
		}
		line := func(cells []string) string {
			var s strings.Builder
			for i, c := range cells {
				s.WriteString(ui.Pad(c, widths[i]+3))
			}
			return strings.TrimRight(s.String(), " ")
		}
		b.WriteString("  " + t.Dim(line(cols)) + "\n")
		for i, row := range cells {
			if i == m.cursor {
				row[0] = t.Paint(ui.Accent, t.Bold(row[0]))
				b.WriteString(t.Paint(ui.Accent, t.G(ui.GFocus)) + " " + line(row) + "\n")
			} else {
				row[0] = t.Bold(row[0])
				b.WriteString("  " + line(row) + "\n")
			}
		}
		b.WriteString(rule + "\n")
		if r := m.selected(); r != nil {
			kv := func(k, v string) { b.WriteString("  " + t.Dim(ui.Pad(k, 10)) + v + "\n") }
			b.WriteString("  " + t.Bold(r.Name) + "  " + t.Dim(r.Profile+" · created "+r.Created.Local().Format("2 Jan 15:04")) + "\n")
			kv("Image", r.Image)
			ep := "ssh://" + store.ContainerName(r.Name)
			if r.TailnetURL != "" {
				ep = r.TailnetURL + "  " + t.Dim(t.G(ui.GArrow)) + "  " + ep
			}
			kv("Endpoints", ep)
			add := "ssh://" + store.ContainerName(r.Name) + t.Dim("  (this Mac only)")
			if r.TailnetURL != "" {
				add = r.TailnetURL
			}
			kv("Rex.app", "Add Remote Host… "+add)
			if r.IP != "" {
				kv("IP", r.IP)
			}
			mounts := strings.Join(r.Mounts, ", ")
			if mounts == "" {
				mounts = t.Dim("none")
			}
			kv("Mounts", mounts)
		}
	}

	// Push the footer to the bottom of the screen.
	body := b.String()
	lines := strings.Count(body, "\n")
	footerLines := 2
	if m.status != "" {
		footerLines++
	}
	for i := lines; i < m.height-footerLines; i++ {
		body += "\n"
	}
	var f strings.Builder
	if m.status != "" {
		col := ui.Error
		g := t.G(ui.GFailed)
		if m.statusOK {
			col, g = ui.Success, t.G(ui.GDone)
		}
		f.WriteString(t.Paint(col, g) + " " + m.status + "\n")
	}
	f.WriteString(rule + "\n")
	switch m.mode {
	case modeNew:
		f.WriteString("New environment name: " + t.Paint(ui.Accent, m.input+"█") + "  " + t.Dim("enter create · esc cancel"))
	case modeDelete:
		f.WriteString(t.Paint(ui.Warning, t.Bold(t.G(ui.GWarning))) + " Type " + t.Bold(m.selected().Name) + " to delete it: " + t.Paint(ui.Accent, m.input+"█") + "  " + t.Dim("esc cancel"))
	default:
		key := func(k, label string) string { return t.Paint(ui.Accent, k) + " " + t.Dim(label) }
		f.WriteString(strings.Join([]string{key("enter", "shell"), key("s", "start/stop"), key("r", "reset"), key("n", "new"), key("d", "delete"), key("↑↓", "move"), key("q", "quit")}, "   "))
	}
	return body + f.String()
}
