// Package tui is regent's full-screen dashboard (regent with no arguments).
package tui

import (
	"bufio"
	"context"
	"fmt"
	"math"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/frkcn/regent/internal/env"
	"github.com/frkcn/regent/internal/store"
	"github.com/frkcn/regent/internal/ui"
)

// Run opens the dashboard. list returns the environments to show; it is called again
// every few seconds and after each action. openDesktop returns the address of an
// environment's desktop if one is already open (anywhere), or "".
// saved is the list as regent saved it (no states yet), shown until list returns.
func Run(ctx context.Context, saved []env.Row, list func(context.Context) ([]env.Row, error), openDesktop func(context.Context, string) string) error {
	m := dashModel{ctx: ctx, t: ui.Stdout, rows: saved, list: list, findDesktop: openDesktop, busy: map[string]string{}, settled: map[string]bool{}, desktops: map[string]*desktop{}, opening: map[string]bool{}}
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
	help     bool // the key list is shown instead of the details
	frame    int  // the spinner's frame
	spinning bool // the spinner's tick is running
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

type spinMsg struct{}

func spinTick() tea.Cmd {
	return tea.Tick(80*time.Millisecond, func(time.Time) tea.Msg { return spinMsg{} })
}

// spin starts the spinner's tick if something is busy and it isn't running yet.
func (m *dashModel) spin() tea.Cmd {
	if m.spinning || (len(m.busy) == 0 && len(m.opening) == 0) {
		return nil
	}
	m.spinning = true
	return spinTick()
}

// busyText draws a busy state ("stopping", "deleting", "opening") in color r without moving
// a thing: the dot is ● (as running) and breathes, fading between bright and dim, and a
// soft highlight sweeps across the word. Only colors change from frame to frame.
func (m dashModel) busyText(r ui.Role, what string) string {
	t := m.t
	label := what + "…"
	if !t.TrueColor {
		return t.Paint(r, "● "+label)
	}
	// The dot: a breath every 1.6 s (20 frames), from full color to well dimmed.
	breath := (1 - math.Cos(2*math.Pi*float64(m.frame%20)/20)) / 2 // 0 → 1 → 0
	dot := t.Tint(r, -0.65*breath, "●")
	// The word: a highlight about two letters wide moves left to right, then rests.
	runes := []rune(label)
	cycle := len(runes) + 8
	pos := float64(m.frame%cycle) - 2
	var b strings.Builder
	for i, ch := range runes {
		d := float64(i) - pos
		b.WriteString(t.Tint(r, 0.55*math.Exp(-d*d/2.5), string(ch)))
	}
	return dot + " " + b.String()
}

// busyColor: deleting is red, starting and stopping yellow.
func busyColor(what string) ui.Role {
	if what == "deleting" {
		return ui.Error
	}
	return ui.Warning
}

// desktopTick checks the desktops often: it only looks at ports on this Mac.
func desktopTick() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return desktopTickMsg{} })
}

type desktopTickMsg struct{}

// checkDesktops says which desktops are open: regent desktop forwards each to its own
// local port, so one is open while something listens there. Nothing goes to the
// environment, so it's instant and wakes nothing.
func (m dashModel) checkDesktops() tea.Cmd {
	rows := m.rows
	return func() tea.Msg {
		open := map[string]string{}
		for _, r := range rows {
			if r.Desktop && r.DesktopPort != 0 && listening(r.DesktopPort) {
				open[r.Name] = fmt.Sprintf("http://localhost:%d/", r.DesktopPort)
			}
		}
		return desktopsMsg{open}
	}
}

// listening reports whether something listens on 127.0.0.1:port (it can't be bound).
func listening(port int) bool {
	l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return true
	}
	l.Close()
	return false
}

func tick() tea.Cmd {
	return tea.Tick(3*time.Second, func(time.Time) tea.Msg { return tickMsg{} })
}

func (m dashModel) Init() tea.Cmd { return tea.Batch(m.load(), tick(), desktopTick()) }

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
		}
	case spinMsg:
		m.frame++
		if len(m.busy) == 0 && len(m.opening) == 0 {
			m.spinning = false
			return m, nil
		}
		return m, spinTick()
	case desktopTickMsg:
		if m.checking {
			return m, desktopTick()
		}
		m.checking = true
		return m, tea.Batch(m.checkDesktops(), desktopTick())
	case desktopsMsg:
		for name := range msg.open {
			delete(m.opening, name) // it's up: from now on, closing it shows at once
		}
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
			if s := map[string]string{"Stop": "stopped", "Start": "running"}[msg.verb]; s != "" {
				// It worked: show the new state now; the next list fills in the rest (the IP).
				for i := range m.rows {
					if m.rows[i].Name == msg.name {
						m.rows[i].State = s
					}
				}
				delete(m.busy, msg.name)
				delete(m.settled, msg.name)
			}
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
		case "?":
			m.help = !m.help
			return m, nil
		case "esc":
			if m.help {
				m.help = false
				return m, nil
			}
			return m, tea.Quit
		case "q", "ctrl+c":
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
			if r := m.selected(); r != nil && r.Protected {
				m.status, m.statusOK = r.Name+" is protected: regent unprotect "+r.Name+" in a terminal first", false
			} else if r != nil {
				m.mode, m.input, m.status = modeDelete, "", ""
			}
		case "r":
			if r := m.selected(); r != nil {
				return m, runSelf("Reset "+r.Name, "reset", r.Name)
			}
		case "s":
			if r := m.selected(); r != nil {
				if r.State == "" {
					return m, nil // not known yet: stop or start?
				}
				if r.State == "running" {
					m.busy[r.Name], m.status = "stopping", ""
					return m, tea.Batch(runQuiet(r.Name, "Stop", "stop", r.Name), m.spin())
				}
				m.busy[r.Name], m.status = "starting", ""
				return m, tea.Batch(runQuiet(r.Name, "Start", "start", r.Name), m.spin())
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
	if r.State == "" {
		return m, nil // not known yet
	}
	if r.State == "" {
		return m, nil // not known yet
	}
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
	spin := m.spin()
	if m.findDesktop == nil {
		nm, cmd := m.launchDesktop(r.Name)
		return nm, tea.Batch(cmd, spin)
	}
	ctx, name, find := m.ctx, r.Name, m.findDesktop
	return m, tea.Batch(func() tea.Msg { return desktopOpenMsg{name, find(ctx, name)} }, spin)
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
	return m, tea.Batch(runQuiet(name, "Delete", "rm", name, "--yes", imageFlag), m.spin())
}

// fit shortens plain text to n columns, ending in … when it cuts.
func fit(s string, n int) string {
	if n <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if n == 1 {
		return "…"
	}
	return string(r[:n-1]) + "…"
}

// wrapItems lays items out in lines no wider than w, sep between items on a line.
func wrapItems(items []string, sep string, w int) []string {
	var lines []string
	cur := ""
	for _, it := range items {
		switch {
		case cur == "":
			cur = it
		case ui.Width(cur)+ui.Width(sep)+ui.Width(it) <= w:
			cur += sep + it
		default:
			lines = append(lines, cur)
			cur = it
		}
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	return lines
}

// View draws the dashboard to fit the terminal: columns drop as it narrows (CPU and
// memory first, then agents, then the tailnet), long values are cut with …, the keys
// wrap, the details give way when it's short, and the list scrolls with the cursor.
func (m dashModel) View() string {
	t := m.t
	w, h := m.width, m.height
	if w <= 0 {
		w = 100
	}
	if h <= 0 {
		h = 30
	}
	rule := t.Dim(strings.Repeat(t.G(ui.GBarEmpty), w))

	// The footer first: its height decides how much room the rest has.
	var foot []string
	if m.status != "" {
		col, g := ui.Error, t.G(ui.GFailed)
		if m.statusOK {
			col, g = ui.Success, t.G(ui.GDone)
		}
		foot = append(foot, t.Paint(col, g)+" "+fit(m.status, w-2))
	}
	foot = append(foot, rule)
	key := func(k, label string) string { return t.Paint(ui.Accent, k) + " " + t.Dim(label) }
	switch m.mode {
	case modeNew:
		foot = append(foot, "New environment name: "+t.Paint(ui.Accent, m.input+"█"), t.Dim("enter create · esc cancel"))
	case modeDelete:
		foot = append(foot, t.Paint(ui.Warning, t.Bold(t.G(ui.GWarning)))+" Type "+t.Bold(m.selected().Name)+" to delete it: "+t.Paint(ui.Accent, m.input+"█"), t.Dim("esc cancel"))
	case modeDeleteImage:
		img := ""
		if r := m.selected(); r != nil {
			img = r.Image
		}
		foot = append(foot, "Also delete its image "+t.Bold(fit(img, w-30))+"?",
			t.Dim(fit("Nothing else uses it; keeping it makes the next create with the same setup faster.", w)))
		foot = append(foot, wrapItems([]string{key("y", "delete"), key("n", "keep"), key("esc", "cancel")}, "   ", w)...)
	default:
		foot = append(foot, m.keyLine(w))
	}

	running := 0
	for _, r := range m.rows {
		if r.State == "running" {
			running++
		}
	}
	head := []string{
		t.Paint(ui.Accent, t.Bold(t.G(ui.GBrand)+" regent")) + "   " + t.Dim(fit(m.count(running), w-11)),
		rule,
	}
	var body []string
	switch {
	case !m.loaded && len(m.rows) == 0:
		body = append(body, "  "+t.Dim("Loading…"))
	case len(m.rows) == 0:
		body = append(body, "", "  No environments yet. Press "+t.Paint(ui.Accent, "n")+" to create one.")
	default:
		table := m.table(w)
		details := m.details(w)
		if m.help {
			details = m.helpLines(w)
		}
		room := h - len(head) - len(foot)
		if room < 2 { // a tiny terminal: the title goes, then key lines (the last one, with quit, stays)
			room += len(head)
			head = nil
		}
		if room < 2 && len(foot) > 2 {
			cut := len(foot) - 2
			if cut > 2-room {
				cut = 2 - room
			}
			foot = append(foot[:len(foot)-cut-1], foot[len(foot)-1])
			room += cut
		}
		// The details need the table's header, a row and the rule above them too.
		if 3+len(details) > room {
			details = nil // too short for them: the list only
		}
		rowsRoom := room - 1 // the table's header
		if details != nil {
			rowsRoom -= 1 + len(details)
		}
		body = append(body, table[0])
		rows := table[1:]
		if rowsRoom < 1 {
			rowsRoom = 1
		}
		if len(rows) > rowsRoom {
			// Scroll: keep the cursor in view.
			start := m.cursor - rowsRoom + 1
			if start < 0 {
				start = 0
			}
			rows = rows[start : start+rowsRoom]
		}
		body = append(body, rows...)
		if details != nil {
			body = append(body, rule)
			body = append(body, details...)
		}
	}

	lines := append(head, body...)
	for len(lines)+len(foot) < h {
		lines = append(lines, "")
	}
	return strings.Join(append(lines, foot...), "\n")
}

// keyLine is the one line of keys at the bottom: the ones that matter most for the
// selected environment, as many as fit, then ? help and q quit (all keys are in the help).
func (m dashModel) keyLine(w int) string {
	t := m.t
	key := func(k, label string) string { return t.Paint(ui.Accent, k) + " " + t.Dim(label) }
	sep := t.Dim(" • ")
	if m.help {
		return key("?", "close help") + sep + key("q", "quit")
	}
	var keys []string
	if r := m.selected(); r != nil {
		keys = append(keys, key("enter", "shell"))
		if r.State == "running" {
			keys = append(keys, key("s", "stop"))
		} else if r.State != "" {
			keys = append(keys, key("s", "start"))
		}
		if r.Desktop {
			label := "desktop"
			if m.desktopURL(r.Name) != "" {
				label = "show desktop"
			}
			keys = append(keys, key("o", label))
		}
		keys = append(keys, key("c", "copy address"), key("d", "delete"), key("r", "reset"))
	}
	keys = append(keys, key("n", "new"))
	tail := key("?", "help") + sep + key("q", "quit")
	line := ""
	for _, k := range keys {
		next := k
		if line != "" {
			next = line + sep + k
		}
		if ui.Width(next)+ui.Width(sep)+ui.Width(tail) > w {
			break
		}
		line = next
	}
	if line == "" {
		return tail
	}
	return line + sep + tail
}

// helpLines is the full list of keys, shown with ? in place of the details.
func (m dashModel) helpLines(w int) []string {
	t := m.t
	rows := [][2]string{
		{"↑ ↓", "choose an environment (also k and j)"},
		{"enter", "open a shell in it (a new tab in Rex)"},
		{"s", "start or stop it"},
		{"o", "open its desktop, or show it again if it's open"},
		{"c", "copy its address, for Add Remote Host… in Rex.app"},
		{"r", "reset: a fresh system from the image; the home stays"},
		{"n", "create a new environment"},
		{"d", "delete it (asks you to type its name)"},
		{"?", "show or hide this help"},
		{"q", "quit (esc too)"},
	}
	out := []string{"  " + t.Bold("Keys")}
	for _, r := range rows {
		out = append(out, "  "+t.Paint(ui.Accent, ui.Pad(r[0], 7))+t.Dim(fit(r[1], w-9)))
	}
	return out
}

// table returns the list's header and one line per environment, fitted to w. AGENTS
// takes the room that's left and is cut first; then, if it still doesn't fit, AGENTS,
// then CPU and MEM, then TAILNET go.
func (m dashModel) table(w int) []string {
	t := m.t
	type col struct {
		name  string
		cells []string // plain text
		flex  bool     // takes what's left, cut with …
	}
	n := len(m.rows)
	names, states, agents, tailnets, cpus, mems := make([]string, n), make([]string, n), make([]string, n), make([]string, n), make([]string, n), make([]string, n)
	for i, r := range m.rows {
		names[i] = r.Name
		if r.Protected {
			names[i] += " (protected)"
		}
		switch {
		case m.busy[r.Name] != "":
			states[i] = "● " + m.busy[r.Name] + "…"
		case r.State == "": // not asked yet
			states[i] = "…"
		case r.State == "running":
			states[i] = "● running"
		case r.State == "missing":
			states[i] = t.G(ui.GFailed) + " missing"
		default:
			states[i] = "○ " + r.State
		}
		agents[i] = strings.Join(r.Agents, " ")
		if agents[i] == "" {
			agents[i] = "–"
		}
		switch {
		case !r.Tailscale:
			tailnets[i] = "off"
		case r.TailnetURL == "":
			tailnets[i] = "joining"
		default:
			tailnets[i] = "on"
		}
		cpus[i], mems[i] = fmt.Sprint(r.CPUs), r.Memory
	}
	paint := func(name string, i int, s string) string {
		if name != "STATE" {
			return s
		}
		r := m.rows[i]
		switch {
		case m.busy[r.Name] != "":
			return m.busyText(busyColor(m.busy[r.Name]), m.busy[r.Name])
		case r.State == "running":
			return t.Paint(ui.Success, s)
		case r.State == "missing":
			return t.Paint(ui.Error, s)
		}
		return t.Dim(s)
	}
	nameC, stateC, agentsC := col{"NAME", names, false}, col{"STATE", states, false}, col{"AGENTS", agents, true}
	tailC, cpuC, memC := col{"TAILNET", tailnets, false}, col{"CPU", cpus, false}, col{"MEM", mems, false}
	widthOf := func(c col) int {
		x := ui.Width(c.name)
		if c.name == "STATE" {
			x = stateWidth // room for a busy state, so the columns after it never move
		}
		for _, s := range c.cells {
			if ui.Width(s) > x {
				x = ui.Width(s)
			}
		}
		return x
	}
	const gap, minFlex = 3, 8
	layouts := [][]col{
		{nameC, stateC, agentsC, tailC, cpuC, memC},
		{nameC, stateC, tailC, cpuC, memC},
		{nameC, stateC, tailC},
		{nameC, stateC},
	}
	var cols []col
	var widths []int
	for _, cs := range layouts {
		cols = cs
		widths = make([]int, len(cs))
		fixed, flex := 2+gap*(len(cs)-1), -1 // 2: the cursor column
		for i, c := range cs {
			widths[i] = widthOf(c)
			if c.flex {
				flex = i
			} else {
				fixed += widths[i]
			}
		}
		if flex < 0 {
			if fixed <= w {
				break
			}
			continue
		}
		if room := w - fixed; room >= minFlex || room >= widths[flex] {
			if room < widths[flex] {
				widths[flex] = room
			}
			break
		}
	}
	line := func(cells []string) string {
		var s strings.Builder
		for i, c := range cells {
			if i < len(cells)-1 {
				s.WriteString(ui.Pad(c, widths[i]+gap))
			} else {
				s.WriteString(c)
			}
		}
		return s.String()
	}
	var hdr []string
	for i, c := range cols {
		hdr = append(hdr, fit(c.name, widths[i]))
	}
	out := []string{"  " + t.Dim(line(hdr))}
	for i := range m.rows {
		cells := make([]string, len(cols))
		for j, c := range cols {
			cells[j] = paint(c.name, i, fit(c.cells[i], widths[j]))
		}
		if i == m.cursor {
			cells[0] = t.Paint(ui.Accent, t.Bold(cells[0]))
			out = append(out, t.Paint(ui.Accent, t.G(ui.GFocus))+" "+line(cells))
		} else {
			cells[0] = t.Bold(cells[0])
			out = append(out, "  "+line(cells))
		}
	}
	// Still too wide (a very narrow terminal): cut each line.
	for i, l := range out {
		if ui.Width(l) > w {
			out[i] = cutANSI(l, w)
		}
	}
	return out
}

// stateWidth fits every state, busy ones included ("◴ stopping…").
const stateWidth = 11

// count is the head's summary; until the first list it doesn't know what runs.
func (m dashModel) count(running int) string {
	if !m.loaded {
		return fmt.Sprintf("%d environments", len(m.rows))
	}
	return fmt.Sprintf("%d environments · %d running", len(m.rows), running)
}

// cutANSI cuts a line with colors to w columns.
func cutANSI(s string, w int) string {
	var b strings.Builder
	n := 0
	for i := 0; i < len(s); {
		if s[i] == 0x1b { // copy an escape sequence whole
			j := i + 1
			for j < len(s) && !(s[j] >= 0x40 && s[j] <= 0x7e && j > i+1) {
				j++
			}
			b.WriteString(s[i : j+1])
			i = j + 1
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if n == w {
			break
		}
		b.WriteRune(r)
		n++
		i += size
	}
	return b.String() + "\x1b[0m"
}

// details describes the selected environment, each line cut to w.
func (m dashModel) details(w int) []string {
	t := m.t
	r := m.selected()
	if r == nil {
		return nil
	}
	var out []string
	vw := w - 12 // "  " + the 10-column label
	kv := func(k, v, note string) {
		v = fit(v, vw)
		if note != "" && ui.Width(v)+2+ui.Width(note) <= vw {
			v += "  " + t.Dim(note)
		}
		out = append(out, "  "+t.Dim(ui.Pad(k, 10))+v)
	}
	kvDim := func(k, v string) { out = append(out, "  "+t.Dim(ui.Pad(k, 10)+fit(v, vw))) }
	out = append(out, "  "+t.Bold(fit(r.Name, w-4))+"  "+t.Dim(fit(r.Profile+" · created "+r.Created.Local().Format("2 Jan 15:04"), w-6-ui.Width(r.Name))))
	kv("Image", r.Image, "")
	kv("SSH", "ssh://"+store.ContainerName(r.Name), "this Mac only")
	switch {
	case r.TailnetURL != "":
		kv("Tailnet", r.TailnetURL, "")
	case r.Tailscale:
		kvDim("Tailnet", "joining…")
	default:
		kvDim("Tailnet", "off")
	}
	if r.IP != "" {
		kv("IP", r.IP, "")
	}
	if len(r.Mounts) > 0 {
		kv("Mounts", strings.Join(r.Mounts, ", "), "")
	} else {
		kvDim("Mounts", "none")
	}
	if r.Desktop {
		switch u := m.desktopURL(r.Name); {
		case u != "":
			out = append(out, "  "+t.Dim(ui.Pad("Desktop", 10))+t.Paint(ui.Success, "● open")+"  "+t.Dim(fit(u, vw-8)))
		case m.opening[r.Name]:
			out = append(out, "  "+t.Dim(ui.Pad("Desktop", 10))+m.busyText(ui.Warning, "opening"))
		default:
			kvDim("Desktop", "closed")
		}
	}
	return out
}
