package tui

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"

	"github.com/qixuan/atc/internal/state"
)

// sessionMinimap borrows board ordering and marker styles, but owns its cursor.
// Nothing in the snapshot is written back when the user inspects a marker.
type sessionMinimap struct {
	board         Model
	current       string
	currentLabel  string
	agentCount    int
	nextCmd       *exec.Cmd
	attachError   string
	paintErr      error
	out           io.Writer
	width, height int
}

func (e *sessionExec) showMinimap() error {
	m := sessionMinimap{board: e.board, current: e.sessionID, out: e.stdout}
	if err := m.board.reloadSessions(); err != nil {
		return err
	}
	if elapsed := time.Since(m.board.lastSweepAt); elapsed >= m.board.sweepInterval {
		m.board.lastSweepAt = m.board.lastSweepAt.Add(elapsed.Truncate(m.board.sweepInterval))
	}
	for i := range m.board.cfg.Sectors {
		m.agentCount += len(m.board.sectorTasks(i))
	}
	m.board.focusByID(m.current)
	visited, _ := m.board.focusedSession()
	if visited.ID == m.current {
		m.currentLabel = fmt.Sprintf("%s #%d", mapText(visited.Sector), m.board.agentIdx+1)
	}
	m.width, m.height = m.board.width, m.board.height
	if f, ok := e.stdin.(term.File); ok {
		if w, h, err := term.GetSize(f.Fd()); err == nil {
			m.width, m.height = w, h
		}
	}
	if m.width <= 0 || m.height <= 0 {
		return nil
	}

	// The proxy still owns raw mode. Borrow only key decoding from Bubble Tea;
	// its regular renderer would repaint the agent's frozen background.
	// A resize dismisses the snapshot so zmx repaints at the new dimensions.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGWINCH)
	defer stop()
	fmt.Fprint(m.out, "\x1b[>0u\x1b[?25l\x1b[0m")
	defer fmt.Fprint(m.out, "\x1b[<u\x1b[0m\x1b[?25h\x1b[2J\x1b[H")
	if err := m.paint(); err != nil {
		return err
	}
	_, err := tea.NewProgram(&m, tea.WithInput(e.stdin), tea.WithOutput(m.out), tea.WithContext(ctx), tea.WithoutRenderer()).Run()
	if ctx.Err() != nil {
		return nil
	}
	if err != nil {
		return err
	}
	if m.nextCmd != nil && m.paintErr == nil {
		s, _ := m.board.focusedSession()
		if visited.ID == m.current {
			_ = e.board.acknowledgeCompletion(visited)
		}
		e.sessionID, e.sectorName, e.shellDir = s.ID, s.Sector, s.Cwd
		if e.shellDir == "" {
			e.shellDir = m.board.cfg.Sectors[m.board.workspaceIdx].Path
		}
		e.nextCmd = m.nextCmd
	}
	return m.paintErr
}

func (m *sessionMinimap) Init() tea.Cmd { return nil }
func (m *sessionMinimap) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	key, ok := msg.(tea.KeyMsg)
	if !ok || m.nextCmd != nil {
		return m, nil
	}
	m.attachError = ""
	switch key.String() {
	case "enter":
		s, ok := m.board.focusedSession()
		if !ok {
			return m, nil
		}
		if s.ID == m.current {
			return m, tea.Quit
		}
		cmd, _, err := m.board.attachOrResumeCmd(s, m.board.cfg.Sectors[m.board.workspaceIdx])
		if err == nil {
			m.nextCmd = cmd
			return m, tea.Quit
		}
		m.attachError = "Cannot attach: " + mapText(err.Error())
	case "esc", "ctrl+t", "ctrl+c":
		return m, tea.Quit
	case "up", "k":
		m.board.workspaceIdx--
	case "down", "j":
		m.board.workspaceIdx++
	case "left", "h", "shift+tab":
		m.stepSession(-1)
	case "right", "l", "tab":
		m.stepSession(1)
	default:
		return m, nil
	}
	m.board.clampCursor()
	if m.paintErr = m.paint(); m.paintErr != nil {
		return m, tea.Quit
	}
	return m, nil
}

func (m *sessionMinimap) stepSession(step int) {
	if n := len(m.board.sectorTasks(m.board.workspaceIdx)); n > 0 {
		m.board.agentIdx = (m.board.agentIdx + n + step) % n
	}
}

func (m *sessionMinimap) paint() error {
	lines := strings.Split(m.panel(), "\n")
	col := max(1, m.width-lipgloss.Width(lines[0])+1)
	var frame strings.Builder
	for row, line := range lines {
		fmt.Fprintf(&frame, "\x1b[%d;%dH%s", row+1, col, line)
	}
	_, err := io.WriteString(m.out, frame.String())
	return err
}

// Hook text and user labels occupy one terminal line, including older records.
func mapText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}

// The panel paints at absolute coordinates over the existing session.
func (m *sessionMinimap) View() string { return "" }

func (m *sessionMinimap) panel() string {
	base := lipgloss.NewStyle()
	if m.width < 14 || m.height < 7 {
		return base.Render(ansi.Truncate("Ctrl+T map · Esc", m.width, "…"))
	}
	w := min(m.width-2, 56)
	count := len(m.board.cfg.Sectors)
	// Reserve the header, two detail lines, help and the outer border. In
	// short terminals, omit the separators before hiding workspace rows.
	showLegend := m.height >= 10 && w >= 32
	room := m.height - 6
	if showLegend {
		room--
	}
	separated := room >= 2*min(count, 3)-1
	limit := min(8, room)
	if separated {
		limit = min(8, (room+1)/2)
	}
	start := max(0, m.board.workspaceIdx-limit+1)
	lines := []string{""}
	divider := base.Foreground(lipgloss.Color("8")).Render(strings.Repeat("─", w))
	currentVisible := false
	for i := start; i < min(count, start+limit); i++ {
		if separated && i > start {
			lines = append(lines, divider)
		}
		row, visible := m.workspaceRow(i, w, base)
		lines = append(lines, row)
		currentVisible = currentVisible || visible
	}
	header := countLabel(count, "workspace") + " · " + countLabel(m.agentCount, "agent")
	if !currentVisible && m.currentLabel != "" {
		header = "[ ] " + m.currentLabel
	}
	lines[0] = base.Bold(true).Render("ATC") + base.Render("  "+ansi.Truncate(header, w-5, "…"))
	title, reply := m.detail(w, base)
	hint := "↑↓ workspace   ←→ session   Enter attach   Esc close"
	if w < lipgloss.Width(hint) {
		hint = "↑↓ ws ←→ Enter Esc"
	}
	lines = append(lines, title, reply)
	if showLegend {
		lines = append(lines, base.Faint(true).Render("[ ] current session   ▸ inspecting"))
	}
	if m.attachError != "" {
		lines = append(lines, base.Foreground(colErrBar).Render(ansi.Truncate(m.attachError, w, "…")))
	} else {
		lines = append(lines, base.Faint(true).Render(ansi.Truncate(hint, w, "…")))
	}
	for i, line := range lines {
		lines[i] = base.Width(w).MaxWidth(w).MaxHeight(1).Render(line)
	}
	return base.Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("8")).Render(strings.Join(lines, "\n"))
}

func (m *sessionMinimap) workspaceRow(i, w int, base lipgloss.Style) (string, bool) {
	selected := i == m.board.workspaceIdx
	row := base
	prefix := "  "
	if selected {
		row = row.Background(colFocusAskBg).Foreground(colTitleFocus)
		prefix = "▸ "
	}
	labelW := min(20, w/3)
	name := ansi.Truncate(mapText(m.board.cfg.Sectors[i].Name), labelW-2, "…")
	label := row.Width(labelW).Bold(selected).Render(prefix + name)
	tasks := m.board.sectorTasks(i)
	if len(tasks) == 0 {
		return label + row.Width(w-labelW).Faint(true).Render("empty"), false
	}
	// Keep the inspected (or attached) marker in view for crowded workspaces.
	at := 0
	if selected {
		at = m.board.agentIdx
	} else {
		for j, s := range tasks {
			if s.ID == m.current {
				at = j
				break
			}
		}
	}
	capacity := max(1, (w-labelW-2)/5)
	start := max(0, at-capacity+1)
	end := min(len(tasks), start+capacity)
	left, right := " ", " "
	if start > 0 {
		left = "‹"
	}
	if end < len(tasks) {
		right = "›"
	}
	var markers strings.Builder
	markers.WriteString(row.Render(left))
	currentVisible := false
	for j := start; j < end; j++ {
		s := tasks[j]
		l, r := " ", " "
		if s.ID == m.current {
			l, r = "[", "]"
			currentVisible = true
		}
		symbol, style := m.board.mapMarker(s, row)
		if selected && j == m.board.agentIdx {
			// Inverse video remains visible in monochrome terminals.
			markers.WriteString(ansi.NewStyle(ansi.ReverseAttr).Styled("▸"+l+symbol+r) + row.Render(" "))
		} else {
			markers.WriteString(row.Render(" "+l) + style.Render(symbol) + row.Render(r+" "))
		}
	}
	markers.WriteString(row.Render(right + strings.Repeat(" ", w-labelW-2-5*(end-start))))
	return label + markers.String(), currentVisible
}

func (m *sessionMinimap) detail(w int, base lipgloss.Style) (string, string) {
	s, ok := m.board.focusedSession()
	if !ok {
		return "▏ No sessions", "▏"
	}
	status := s.EffectiveState(m.board.lastSweepAt)
	bg, accent := colFocusRunBg, colFocusMeta
	switch status {
	case state.StateReadyQuiet, state.StateReady:
		bg, accent = colFocusReadyBg, colReadyBar
		status = state.StateReady
	case state.StateWorking:
		bg, accent = colFocusWorkBg, colWorkBar
	case state.StateAsk:
		bg, accent = colFocusAskBg, colAskBar
	case state.StatePerm:
		bg, accent = colFocusPermBg, colPermBar
	case state.StateErr:
		bg, accent = colFocusErrBg, colErrBar
	}
	card := base.Background(bg).Foreground(colTitleHi)
	bar := card.Foreground(accent).Render("▌ ")
	icon, color := agentIcon(s.Agent)
	meta := ansi.Truncate(mapText(s.Agent)+" · "+status, w-4, "…")
	name := ansi.Truncate(mapText(s.Title), max(0, w-5-lipgloss.Width(meta)), "…")
	gap := max(0, w-4-lipgloss.Width(name+meta))
	title := bar + card.Foreground(color).Render(icon) + ansi.NewStyle(ansi.BoldAttr).Styled(card.Render(" "+name)) + card.Foreground(accent).Render(strings.Repeat(" ", gap)+meta)
	reply := mapText(s.LastReply)
	if reply == "" {
		reply = mapText(s.Reason)
	}
	return title, bar + card.Width(w-2).Render(ansi.Truncate(reply, w-2, "…"))
}
