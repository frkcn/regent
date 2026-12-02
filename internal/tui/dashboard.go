// Package tui is regent's full-screen dashboard (regent with no arguments).
package tui

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/frkcn/regent/internal/env"
	"github.com/frkcn/regent/internal/store"
	"github.com/frkcn/regent/internal/ui"
)

// Run opens the dashboard. list returns the environments to show; it is called again
// every few seconds and after each action. openDesktop returns the address of an
// environment's desktop if one is already open (anywhere), or "".
func Run(ctx context.Context, list func(context.Context) ([]env.Row, error), openDesktop func(context.Context, string) string) error {
	m := dashModel{ctx: ctx, t: ui.Stdout, list: list, findDesktop: openDesktop, busy: map[string]string{}, settled: map[string]bool{}, desktops: map[string]*desktop{}, opening: map[string]bool{}}
	final, err := tea.NewProgram(m, tea.WithAltScreen(), tea.WithContext(ctx)).Run()
	if fm, ok := final.(dashModel); ok {
		fm.closeDesktops()
	} else {
		m.closeDesktops()
	}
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
	modeDeleteImage // the name matched: ask about the image nothing else uses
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

	// busy is what an action running in the background is doing to an environment
	// ("deleting", "stopping", "starting"); its row shows that instead of the state.
	busy map[string]string
	// settled holds environments whose action has finished: their busy state stays
	// until a list made after that replaces it, so the row never shows the old state.
	settled map[string]bool
	// gen counts finished actions. A list started before the latest one is stale (it
	// may still show a deleted environment) and is dropped.
	gen int
	// desktops are the desktop forwards the dashboard opened (outside Rex), by name.
	desktops map[string]*desktop
	// opening holds desktops being opened, so a second o doesn't open another.
	opening map[string]bool
	// open is the desktops open at the last list, by name (their addresses).
	openNow  map[string]string
	checking bool // a desktop check is under way
	// statusDesktop is the desktop the status line is about, while it still says so.
	statusDesktop, statusDesktopText string
	findDesktop                      func(context.Context, string) string
}

// desktop is a running regent desktop: its forward lasts as long as the process.
type desktop struct {
	proc *exec.Cmd
	url  string
}

type rowsMsg struct {
	rows []env.Row
	err  error
	gen  int
}

// desktopsMsg is which desktops are open (name → address), asked after a list.
type desktopsMsg struct{ open map[string]string }

// actionMsg reports a background action (rm, stop, start) that has finished.
type actionMsg struct {
	name, verb string // "Delete", "Stop", "Start"
	err        error
	out        string
}

type desktopMsg struct {
	name string
	d    *desktop
	err  error
}
type desktopExitMsg struct{ name string }

// desktopOpenMsg says whether a desktop was already open: url is its address, or "".
type desktopOpenMsg struct{ name, url string }

// desktopSettledMsg ends the wait after opening a desktop in a Rex tab, by when its
// forward is listed.
type desktopSettledMsg struct{ name string }
type tickMsg struct{}
type execDoneMsg struct {
	what string
	err  error
}

func (m dashModel) load() tea.Cmd {
	gen := m.gen
	return func() tea.Msg {
		rows, err := m.list(m.ctx)
		return rowsMsg{rows, err, gen}
	}
}

// checkDesktops asks which desktops are open, after the list is shown (some environments
// take a moment to answer).
func (m dashModel) checkDesktops() tea.Cmd {
	ctx, rows, find := m.ctx, m.rows, m.findDesktop
	return func() tea.Msg { return desktopsMsg{openDesktops(ctx, rows, find)} }
}

// openDesktops asks, for each running environment with a desktop, whether its desktop is
// open (anywhere), all at once.
func openDesktops(ctx context.Context, rows []env.Row, find func(context.Context, string) string) map[string]string {
	open := map[string]string{}
	if find == nil {
		return open
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, r := range rows {
		if !r.Desktop || r.State != "running" {
			continue // a stopped one has none, and asking would wake it
		}
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			if u := find(ctx, name); u != "" {
				mu.Lock()
				open[name] = u
				mu.Unlock()
			}
		}(r.Name)
	}
	wg.Wait()
	return open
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

// runQuiet runs a regent command in the background, without a terminal (so it asks
// nothing), while the dashboard shows the environment as busy.
func runQuiet(name, verb string, args ...string) tea.Cmd {
	return func() tea.Msg {
		self, err := os.Executable()
		if err != nil {
			return actionMsg{name, verb, err, ""}
		}
		out, err := exec.Command(self, append(args, "--quiet")...).CombinedOutput()
		return actionMsg{name, verb, err, string(out)}
	}
}

// failureLine picks the reason out of a failed command's output: the line after the
// last "✗" heading (the error), or else the last line.
func failureLine(out string) string {
	var lines []string
	for _, l := range strings.Split(out, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.HasPrefix(lines[i], "✗") && i+1 < len(lines) {
			return lines[i+1]
		}
	}
	if len(lines) > 0 {
		return lines[len(lines)-1]
	}
	return ""
}

var urlRE = regexp.MustCompile(`https?://[^\s]+`)

// startDesktop runs regent desktop in the background and waits until its forward
// listens (it prints the address and opens the browser).
func startDesktop(name string) tea.Cmd {
	return func() tea.Msg {
		self, err := os.Executable()
		if err != nil {
			return desktopMsg{name: name, err: err}
		}
		pr, pw, err := os.Pipe()
		if err != nil {
			return desktopMsg{name: name, err: err}
		}
		c := exec.Command(self, "desktop", name)
		c.Stdout, c.Stderr = pw, pw
		if err := c.Start(); err != nil {
			pw.Close()
			pr.Close()
			return desktopMsg{name: name, err: err}
		}
		pw.Close()
		sc := bufio.NewScanner(pr)
		var last string
		for sc.Scan() {
			line := sc.Text()
			if strings.TrimSpace(line) != "" {
				last = line
			}
			if u := urlRE.FindString(line); u != "" {
				go func() { // keep reading so the forward never blocks on a full pipe
					for sc.Scan() {
					}
					pr.Close()
				}()
				return desktopMsg{name: name, d: &desktop{proc: c, url: u}}
			}
		}
		pr.Close()
		_ = c.Wait()
		return desktopMsg{name: name, err: fmt.Errorf("%s", strings.TrimSpace(last))}
	}
}

func waitDesktop(name string, c *exec.Cmd) tea.Cmd {
	return func() tea.Msg {
		_ = c.Wait()
		return desktopExitMsg{name}
	}
}

// closeDesktops stops the desktop forwards the dashboard opened.
func (m dashModel) closeDesktops() {
	for _, d := range m.desktops {
		if d.proc != nil && d.proc.Process != nil {
			_ = d.proc.Process.Signal(os.Interrupt)
		}
	}
}

func (m dashModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case rowsMsg:
		if msg.err == nil && msg.gen == m.gen {
			m.rows, m.loaded = msg.rows, true
			for name := range m.settled {
				delete(m.busy, name)
				delete(m.settled, name)
			}
			m.clampCursor()
			if !m.checking {
				m.checking = true
				return m, m.checkDesktops()
			}
		}
	case desktopsMsg:
		for name := range m.openNow {
			if msg.open[name] == "" && m.desktops[name] == nil && !m.opening[name] {
				m.desktopClosed(name)
			}
		}
		m.openNow, m.checking = msg.open, false
	case actionMsg:
		m.gen++ // lists already under way predate this action
		m.settled[msg.name] = true
		if msg.err != nil {
			m.status, m.statusOK = msg.verb+" "+msg.name+" failed: "+failureLine(msg.out), false
		} else {
			m.status, m.statusOK = map[string]string{"Delete": "Deleted ", "Stop": "Stopped ", "Start": "Started "}[msg.verb]+msg.name, true
			if msg.verb == "Delete" {
				delete(m.busy, msg.name)
				delete(m.settled, msg.name)
				if d := m.desktops[msg.name]; d != nil {
					_ = d.proc.Process.Signal(os.Interrupt)
				}
				rows := m.rows[:0:0]
				for _, r := range m.rows {
					if r.Name != msg.name {
						rows = append(rows, r)
					}
				}
				m.rows = rows
				m.clampCursor()
			}
		}
		return m, m.load()
	case desktopMsg:
		delete(m.opening, msg.name)
		if msg.err != nil {
			m.status, m.statusOK = "Couldn't open "+msg.name+"'s desktop: "+msg.err.Error(), false
			return m, nil
		}
		m.desktops[msg.name] = msg.d
		m.desktopStatus(msg.name, "Opened "+msg.name+"'s desktop in your browser, open while the dashboard is")
		return m, waitDesktop(msg.name, msg.d.proc)
	case desktopExitMsg:
		delete(m.desktops, msg.name)
		if m.openNow[msg.name] == "" {
			m.desktopClosed(msg.name)
		}
		delete(m.opening, msg.name)
	case desktopSettledMsg:
		delete(m.opening, msg.name)
	case desktopOpenMsg:
		if msg.url != "" {
			delete(m.opening, msg.name)
			_ = exec.Command("open", msg.url).Run()
			m.desktopStatus(msg.name, msg.name+"'s desktop is already open; showed it again")
			return m, nil
		}
		return m.launchDesktop(msg.name)
	case tickMsg:
		return m, tea.Batch(m.load(), tick())
	case execDoneMsg:
		if msg.err != nil {
			m.status, m.statusOK = msg.what+" failed", false
		} else {
			m.status, m.statusOK = msg.what+" done", true
		}
		m.gen++
		return m, m.load()
	case tea.KeyMsg:
		if m.mode != modeBrowse {
			return m.updateInput(msg)
		}
		key := msg.String()
		if r := m.selected(); r != nil && m.busy[r.Name] != "" {
			switch key {
			case "enter", "s", "r", "d", "o":
				m.status, m.statusOK = r.Name+" is "+m.busy[r.Name]+"; wait for it to finish", false
				return m, nil
			}
		}
		switch key {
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
					m.busy[r.Name], m.status = "stopping", ""
					return m, runQuiet(r.Name, "Stop", "stop", r.Name)
				}
				m.busy[r.Name], m.status = "starting", ""
				return m, runQuiet(r.Name, "Start", "start", r.Name)
			}
		case "o":
			if r := m.selected(); r != nil {
				return m.openDesktop(r)
			}
		case "c":
			if r := m.selected(); r != nil {
				addr := hostAddress(r)
				c := exec.Command("pbcopy")
				c.Stdin = strings.NewReader(addr)
				if err := c.Run(); err != nil {
					m.status, m.statusOK = "Couldn't copy: "+err.Error(), false
				} else {
					m.status, m.statusOK = "Copied "+addr+" · in Rex.app: Add Remote Host…", true
				}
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

// openDesktop opens the environment's desktop, or shows it again if it is already open:
// one forward per desktop.
func (m dashModel) openDesktop(r *env.Row) (tea.Model, tea.Cmd) {
	if !r.Desktop {
		m.status, m.statusOK = r.Name+" has no desktop; add one with regent reset "+r.Name+" --desktop", false
		return m, nil
	}
	if r.State != "running" {
		m.status, m.statusOK = r.Name+" isn't running; press s to start it", false
		return m, nil
	}
	if m.opening[r.Name] {
		m.status, m.statusOK = "Opening "+r.Name+"'s desktop…", true
		return m, nil
	}
	if d := m.desktops[r.Name]; d != nil {
		_ = exec.Command("open", d.url).Run()
		m.desktopStatus(r.Name, r.Name+"'s desktop is already open; showed it again")
		return m, nil
	}
	m.opening[r.Name] = true
	m.status, m.statusOK = "Opening "+r.Name+"'s desktop…", true
	if m.findDesktop == nil {
		return m.launchDesktop(r.Name)
	}
	ctx, name, find := m.ctx, r.Name, m.findDesktop
	return m, func() tea.Msg { return desktopOpenMsg{name, find(ctx, name)} }
}

// launchDesktop starts a new desktop forward: in a new Rex tab when the dashboard runs in
// Rex (the forward lasts until that tab is closed), otherwise in the background, open
// while the dashboard is.
func (m dashModel) launchDesktop(name string) (tea.Model, tea.Cmd) {
	if os.Getenv("REX_BLOCK") != "" {
		self, err := os.Executable()
		if err == nil {
			err = exec.Command("rex", "window", "new", name+" desktop", "--", self, "desktop", name).Run()
		}
		if err != nil {
			delete(m.opening, name)
			m.status, m.statusOK = "Couldn't open a Rex tab: "+err.Error(), false
			return m, nil
		}
		m.desktopStatus(name, "Opened "+name+"'s desktop in a Rex tab, open until you close the tab")
		// Its forward takes a moment to be listed; until then, o waits instead of opening another.
		return m, tea.Tick(5*time.Second, func(time.Time) tea.Msg { return desktopSettledMsg{name} })
	}
	return m, startDesktop(name)
}

// hostAddress is the address to add the environment by in Rex.app: its tailnet URL, which
// works from anywhere, or else its ssh endpoint, which works on this Mac.
func hostAddress(r *env.Row) string {
	if r.TailnetURL != "" {
		return r.TailnetURL
	}
	return "ssh://" + store.ContainerName(r.Name)
}

// desktopStatus shows a status line about a desktop, which goes away when it closes.
func (m *dashModel) desktopStatus(name, text string) {
	m.status, m.statusOK = text, true
	m.statusDesktop, m.statusDesktopText = name, text
}

// desktopClosed drops the status line about a desktop that has closed.
func (m *dashModel) desktopClosed(name string) {
	if m.statusDesktop == name && m.status == m.statusDesktopText {
		m.status = ""
	}
}

// desktopURL is the address of the environment's open desktop, without the macOS token,
// or "" when it's closed.
func (m dashModel) desktopURL(name string) string {
	u := m.openNow[name]
	if d := m.desktops[name]; d != nil {
		u = d.url
	}
	u, _, _ = strings.Cut(u, "#")
	return u
}

func (m *dashModel) clampCursor() {
	if m.cursor >= len(m.rows) {
		m.cursor = len(m.rows) - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
}

func (m dashModel) updateInput(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.mode == modeDeleteImage {
		r := m.selected()
		switch msg.String() {
		case "y", "n":
			m.mode = modeBrowse
			if r == nil {
				return m, nil
			}
			flag := "--delete-image"
			if msg.String() == "n" {
				flag = "--keep-image"
			}
			return m.startDelete(r.Name, flag)
		case "esc", "ctrl+c":
			m.mode, m.status, m.statusOK = modeBrowse, "Not deleted", false
		}
		return m, nil
	}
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
			if r.Image != "" && !env.ImageInUse(r.Image, r.Name) {
				m.mode = modeDeleteImage
				return m, nil
			}
			return m.startDelete(r.Name, "--delete-image")
		}
	case tea.KeyRunes, tea.KeySpace:
		m.input += string(msg.Runes)
	}
	return m, nil
}

func (m dashModel) startDelete(name, imageFlag string) (tea.Model, tea.Cmd) {
	m.busy[name], m.status = "deleting", ""
	return m, runQuiet(name, "Delete", "rm", name, "--yes", imageFlag)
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
			state := ui.StateText(t, r.State)
			if b := m.busy[r.Name]; b != "" {
				state = t.Paint(ui.Warning, "◌ "+b+"…")
			}
			cells = append(cells, []string{r.Name, state, ag, ts, fmt.Sprint(r.CPUs), r.Memory})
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
			kv("SSH", "ssh://"+store.ContainerName(r.Name)+t.Dim("  this Mac only"))
			switch {
			case r.TailnetURL != "":
				kv("Tailnet", r.TailnetURL)
			case r.Tailscale:
				kv("Tailnet", t.Dim("joining…"))
			default:
				kv("Tailnet", t.Dim("off"))
			}
			if r.IP != "" {
				kv("IP", r.IP)
			}
			mounts := strings.Join(r.Mounts, ", ")
			if mounts == "" {
				mounts = t.Dim("none")
			}
			kv("Mounts", mounts)
			if r.Desktop {
				if u := m.desktopURL(r.Name); u != "" {
					kv("Desktop", t.Paint(ui.Success, "● open")+"  "+t.Dim(u))
				} else if m.opening[r.Name] {
					kv("Desktop", t.Paint(ui.Warning, "◌ opening…"))
				} else {
					kv("Desktop", t.Dim("closed"))
				}
			}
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
	case modeDeleteImage:
		img := ""
		if r := m.selected(); r != nil {
			img = r.Image
		}
		f.WriteString("Also delete its image " + t.Bold(img) + "? " + t.Dim("Nothing else uses it; keeping it makes the next create with the same setup faster.") + "  " +
			t.Paint(ui.Accent, "y") + " " + t.Dim("delete") + "   " + t.Paint(ui.Accent, "n") + " " + t.Dim("keep") + "   " + t.Paint(ui.Accent, "esc") + " " + t.Dim("cancel"))
	default:
		key := func(k, label string) string { return t.Paint(ui.Accent, k) + " " + t.Dim(label) }
		keys := []string{key("enter", "shell"), key("s", "start/stop")}
		if r := m.selected(); r != nil && r.Desktop {
			label := "desktop"
			if m.desktopURL(r.Name) != "" {
				label = "show desktop"
			}
			keys = append(keys, key("o", label))
		}
		keys = append(keys, key("c", "copy address"), key("r", "reset"), key("n", "new"), key("d", "delete"), key("q", "quit"))
		sep := "   "
		if ui.Width(strings.Join(keys, sep)) > w {
			sep = "  " // a narrow terminal: closer together, so all of them fit
		}
		f.WriteString(strings.Join(keys, sep))
	}
	return body + f.String()
}
