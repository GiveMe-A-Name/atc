package tui

import (
	"context"
	"errors"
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
	"github.com/qixuan/atc/internal/termkey"
)

const sessionMapWidth = 63 // includes the border

var (
	colMapCanvas = cardColor("#242220", "235", "0")
	colMapFocus  = cardColor("#2F2C29", "236", "0")
	colMapMarker = cardColor("#3E3935", "238", "8")
	colMapDetail = cardColor("#36312C", "237", "0")
	colMapRail   = cardColor("#BB9C76", "180", "11")
)

// sessionMinimap borrows board ordering and marker styles, but owns its cursor.
// Inspecting a marker is a read-only operation.
type sessionMinimap struct {
	board         Model
	current       string
	nextCmd       *exec.Cmd
	attachError   string
	paintErr      error
	lastPanel     string
	out           io.Writer
	width, height int
}

func (e *sessionExec) showMinimap() error {
	m := sessionMinimap{board: e.board, current: e.sessionID, out: e.stdout}
	// Acknowledge only the reply present on entry. Later hooks arrive while
	// the agent's terminal is frozen and must stay unread, even on a switch.
	if visited, err := m.board.store.Load(m.current); err == nil && visited.ID == m.current {
		_ = m.board.acknowledgeCompletion(visited)
	}
	if err := m.board.reloadSessions(); err != nil {
		if !errors.Is(err, state.ErrSnapshotBusy) {
			return err
		}
		// The subscription will retry on the next tick. Start with the
		// durable records if writes kept overtaking its opening snapshot.
		sessions, err := m.board.store.LoadAll()
		if err != nil {
			return err
		}
		m.board.setSessions(sessions)
	}
	m.board.focusByID(m.current)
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
	// A resize dismisses the map so zmx repaints at the new dimensions.
	// Request distinct Ctrl+; events while the map owns keyboard input.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGWINCH)
	defer stop()
	fmt.Fprint(m.out, "\x1b[>1u\x1b[?25l\x1b[0m")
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
		e.sessionID, e.sector, e.shellDir = s.ID, m.board.cfg.Sectors[m.board.workspaceIdx], s.Cwd
		if e.shellDir == "" {
			e.shellDir = e.sector.Path
		}
		e.nextCmd = m.nextCmd
	}
	return m.paintErr
}

func (m *sessionMinimap) Init() tea.Cmd { return tickCmd() }

func (m *sessionMinimap) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.nextCmd != nil {
		return m, nil
	}
	if _, ok := msg.(TickMsg); ok {
		m.board.spinIdx = (m.board.spinIdx + 1) % len(spinnerFrames)
		if m.board.updates.sub == nil {
			_ = m.board.reloadSessions()
		} else {
			// The board event loop is suspended during the attach. Its
			// subscription can keep supplying hook updates to the map.
			m.board.readSessionChanges()
		}
		return m, m.redraw(tickCmd())
	}
	if seq := unknownCSI(msg); seq != nil {
		key, event := termkey.DecodeCtrlCSI(seq)
		if termkey.IsEscapeCSI(seq) || event == termkey.Press && (key == ';' || key == 'c') {
			return m, tea.Quit
		}
		return m, nil
	}
	key, ok := msg.(tea.KeyMsg)
	if !ok {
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
	case "esc", "ctrl+c":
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
	return m, m.redraw(nil)
}

func (m *sessionMinimap) redraw(next tea.Cmd) tea.Cmd {
	if m.paintErr = m.paint(); m.paintErr != nil {
		return tea.Quit
	}
	return next
}

func (m *sessionMinimap) stepSession(step int) {
	if n := len(m.board.sectorTasks(m.board.workspaceIdx)); n > 0 {
		m.board.agentIdx = (m.board.agentIdx + n + step) % n
	}
}

func (m *sessionMinimap) paint() error {
	panel := m.panel()
	if panel == m.lastPanel {
		return nil
	}
	m.lastPanel = panel
	lines := strings.Split(panel, "\n")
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
	base := lipgloss.NewStyle().Background(colMapCanvas).Foreground(colTitleNorm)
	if m.width < 14 || m.height < 7 {
		return base.Render(ansi.Truncate("Ctrl+; map · Esc", m.width, "…"))
	}
	w := min(m.width, sessionMapWidth) - 2
	count := len(m.board.cfg.Sectors)
	// Hold the layout steady as the cursor and preview text change. Reserve
	// a line for each part of the detail card when the terminal has room.
	room := m.height - 4 // header, help and border
	maxDetailRows, workspacePriority := 5, 4
	if w < 40 {
		// A narrow card may need a separate line for its update time.
		maxDetailRows, workspacePriority = 6, 3
	}
	detailRows := min(maxDetailRows, max(2, room-min(count, workspacePriority)))
	showRule := room-detailRows > min(count, 8)
	if showRule {
		room--
	}
	limit := min(8, room-detailRows)
	start := max(0, m.board.workspaceIdx-limit+1)
	lines := []string{""}
	currentVisible := false
	for i := start; i < min(count, start+limit); i++ {
		row, visible := m.workspaceRow(i, w, base)
		lines = append(lines, row)
		currentVisible = currentVisible || visible
	}
	lines[0] = m.mapHeader(w, base, currentVisible)
	lines = append(lines, m.detail(w, detailRows, base)...)
	if showRule {
		lines = append(lines, base.Foreground(colHairActive).Render(strings.Repeat("─", w)))
	}
	hint := "↑↓ workspace  ←→ session  Enter switch  Esc/Ctrl+; close"
	if w < lipgloss.Width(hint) {
		hint = "↑↓ ws ←→ Enter Esc"
	}
	if m.attachError != "" {
		lines = append(lines, base.Foreground(colErrBar).Render(ansi.Truncate(m.attachError, w, "…")))
	} else {
		lines = append(lines, base.Render(ansi.Truncate(hint, w, "…")))
	}
	for i, line := range lines {
		lines[i] = base.Width(w).MaxWidth(w).MaxHeight(1).Render(line)
	}
	return base.Border(lipgloss.RoundedBorder()).BorderForeground(colDim).
		BorderBackground(colMapCanvas).Render(strings.Join(lines, "\n"))
}

func (m *sessionMinimap) mapHeader(w int, base lipgloss.Style, currentVisible bool) string {
	count := 0
	var currentLabel string
	for i := range m.board.cfg.Sectors {
		tasks := m.board.sectorTasks(i)
		count += len(tasks)
		if !currentVisible && currentLabel == "" {
			for j, s := range tasks {
				if s.ID == m.current {
					currentLabel = fmt.Sprintf("[ ] %s #%d", mapText(s.Sector), j+1)
					break
				}
			}
		}
	}
	summary := countLabel(len(m.board.cfg.Sectors), "workspace") + " · " + countLabel(count, "session")
	if currentLabel != "" {
		summary = currentLabel
	}
	title := "ATC"
	if w >= 40 {
		title = "ATC Sessions"
	}
	summary = ansi.Truncate(summary, w-len(title)-2, "…")
	gap := w - len(title) - lipgloss.Width(summary)
	return base.Foreground(colTitleHi).Bold(true).Render(title) + base.Render(strings.Repeat(" ", gap)+summary)
}

func (m *sessionMinimap) workspaceRow(i, w int, base lipgloss.Style) (string, bool) {
	selected := i == m.board.workspaceIdx
	row := base
	prefix := "  "
	if selected {
		row = row.Background(colMapFocus).Foreground(colTitleFocus)
		prefix = "▸ "
	}
	labelW := min(20, w/3)
	name := ansi.Truncate(mapText(m.board.cfg.Sectors[i].Name), labelW-2, "…")
	label := row.Width(labelW).Bold(selected).Render(prefix + name)
	tasks := m.board.sectorTasks(i)
	if len(tasks) == 0 {
		return label + row.Width(w-labelW).Faint(true).Render(" empty"), false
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
		marker := row
		cursor := " "
		if selected && j == m.board.agentIdx {
			marker = row.Background(colMapMarker)
			cursor = "▸"
		}
		symbol, style := m.board.mapMarker(s, marker)
		markers.WriteString(marker.Render(cursor+l) + style.Render(symbol) + marker.Render(r) + row.Render(" "))
	}
	markers.WriteString(row.Render(right + strings.Repeat(" ", w-labelW-2-5*(end-start))))
	return label + markers.String(), currentVisible
}

func (m *sessionMinimap) detail(w, rows int, base lipgloss.Style) []string {
	card := base.Background(colMapDetail).Foreground(colTitleHi)
	rail := card.Foreground(colMapRail).Render("▏ ")
	contentWidth := w - 2
	lines := make([]string, rows)
	content := []string{"No sessions"}
	if s, ok := m.board.focusedSession(); ok {
		content = m.detailContent(s, contentWidth, rows, card)
	}
	for i := range lines {
		var line string
		if i < len(content) {
			line = content[i]
		}
		lines[i] = rail + card.Width(contentWidth).Render(ansi.Truncate(line, contentWidth, "…"))
	}
	return lines
}

func (m *sessionMinimap) detailContent(s state.Session, w, rows int, card lipgloss.Style) []string {
	title := mapText(s.Title)
	if title == "" {
		title = "Untitled"
	}
	muted := card.Foreground(colFocusMeta)
	icon, color := agentIcon(s.Agent)
	meta := card.Foreground(color).Render(icon) + muted.Render(" "+mapText(s.Agent)+" · "+s.EffectiveState())
	updated := mapUpdatedAt(s.UpdatedAt)
	gap := w - lipgloss.Width(meta) - len(updated)
	if updated != "" && gap >= 2 {
		meta += muted.Render(strings.Repeat(" ", gap) + updated)
		updated = ""
	}
	lines := []string{title, meta}
	cwd := s.Cwd
	if cwd == "" {
		cwd = m.board.cfg.Sectors[m.board.workspaceIdx].Path
	}
	cwd = mapText(cwd)
	if overflow := lipgloss.Width(cwd) - w; overflow > 0 {
		cwd = ansi.TruncateLeft(cwd, overflow+1, "…")
	}
	var tail []string
	for _, note := range []string{cwd, updated} {
		if note != "" {
			tail = append(tail, muted.Render(note))
		}
	}

	preview := mapText(s.LastReply)
	if preview == "" {
		preview = mapText(s.Reason)
	}
	if preview != "" && len(lines) < rows {
		room := min(2, max(1, rows-len(lines)-len(tail)))
		wrapped := strings.Split(ansi.Wrap(preview, w, ""), "\n")
		if len(wrapped) > room {
			wrapped = wrapped[:room]
			wrapped[room-1] = ansi.Truncate(wrapped[room-1]+"…", w, "…")
		}
		lines = append(lines, wrapped...)
	}
	return append(lines, tail[:min(len(tail), rows-len(lines))]...)
}

func mapUpdatedAt(at time.Time) string {
	if at.IsZero() {
		return ""
	}
	elapsed := time.Since(at)
	switch {
	case elapsed < time.Minute:
		return "Updated now"
	case elapsed < time.Hour:
		return fmt.Sprintf("Updated %dm ago", elapsed/time.Minute)
	case elapsed < 24*time.Hour:
		return fmt.Sprintf("Updated %dh ago", elapsed/time.Hour)
	default:
		return fmt.Sprintf("Updated %dd ago", elapsed/(24*time.Hour))
	}
}
