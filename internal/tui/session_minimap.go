package tui

import (
	"context"
	"fmt"
	"io"
	"os/signal"
	"strings"
	"syscall"
	"time"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/term"

	"github.com/qixuan/atc/internal/state"
)

// sessionMinimap borrows board ordering and marker styles, but owns its cursor.
// Nothing in the snapshot is written back when the user inspects a marker.
type sessionMinimap struct {
	board         Model
	current       string
	ordered       []state.Session
	index         int
	currentLabel  string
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
		for j, s := range m.board.sectorTasks(i) {
			if s.ID == m.current {
				m.index = len(m.ordered)
				m.currentLabel = fmt.Sprintf("%s #%d", mapText(s.Sector), j+1)
			}
			m.ordered = append(m.ordered, s)
		}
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
	return m.paintErr
}

func (m *sessionMinimap) Init() tea.Cmd { return nil }
func (m *sessionMinimap) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	key, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	step := 0
	switch key.String() {
	case "esc", "ctrl+t", "ctrl+c":
		return m, tea.Quit
	case "left", "h", "shift+tab":
		step = -1
	case "right", "l", "tab":
		step = 1
	default:
		return m, nil
	}
	if n := len(m.ordered); n > 0 {
		m.index = (m.index + n + step) % n
		if m.paintErr = m.paint(); m.paintErr != nil {
			return m, tea.Quit
		}
	}
	return m, nil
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
	base := lipgloss.NewStyle().Background(colCanvas).Foreground(colTitleNorm)
	if m.width < 14 || m.height < 7 {
		return base.Render(truncateWidth("Ctrl+T map · Esc", m.width))
	}
	// Match the board's workspace columns at this terminal width.
	cols := min(mapColumns(max(1, m.width-4)), max(1, len(m.board.cfg.Sectors)))
	w := min(m.width-2, max(52, cols*15))
	cellW := w / cols
	header := base.Bold(true).Foreground(colTitleHi).Render("ATC") + base.Render("  "+countLabel(len(m.board.cfg.Sectors), "workspace")+" · "+countLabel(len(m.ordered), "agent"))
	var selected state.Session
	if len(m.ordered) > 0 {
		selected = m.ordered[m.index]
	}
	rows, focusRow, currentRow := m.grid(base, cols, cellW, selected.ID)
	hint := "[ ] current   ▸ inspecting   ← → browse   Esc close"
	if w < 51 {
		hint = "[ ] here  ▸ focus  ← →  Esc"
	}
	title, reply := m.detail(selected, base, w)
	limit := min(len(rows), max(1, min(m.height-6, 8)))
	start := max(0, focusRow-limit+1)
	if m.currentLabel != "" && (currentRow < start || currentRow >= start+limit) {
		header = base.Bold(true).Render("ATC") + base.Render("  [ ] "+truncateWidth(m.currentLabel, w-9))
	}
	lines := append([]string{header}, rows[start:start+limit]...)
	lines = append(lines, title, base.Render(truncateWidth(reply, w)), base.Render(truncateWidth(hint, w)))
	for i, line := range lines {
		lines[i] = base.Width(w).MaxWidth(w).MaxHeight(1).Render(line)
	}
	return base.Border(lipgloss.RoundedBorder()).BorderForeground(colHairActive).Render(strings.Join(lines, "\n"))
}

func (m *sessionMinimap) grid(base lipgloss.Style, cols, cellW int, selectedID string) ([]string, int, int) {
	var rows []string
	focusRow, currentRow := 0, -1
	for first := 0; first < len(m.board.cfg.Sectors); first += cols {
		var cells []string
		for i := first; i < min(first+cols, len(m.board.cfg.Sectors)); i++ {
			sec := m.board.cfg.Sectors[i]
			tasks := m.board.sectorTasks(i)
			cell := []string{base.Foreground(colTitleHi).Render(truncateWidth(mapText(sec.Name), cellW-1))}
			perLine := max(1, cellW/5)
			for j, s := range tasks {
				if j%perLine == 0 {
					cell = append(cell, "")
				}
				pos := len(cell) - 1
				cue := " "
				if s.ID == selectedID {
					cue = "▸"
					focusRow = len(rows) + pos
				}
				left, right := " ", " "
				if s.ID == m.current {
					left, right = "[", "]"
					currentRow = len(rows) + pos
				}
				cell[pos] += base.Foreground(colAskBar).Render(cue) + base.Foreground(colTitleHi).Render(left) + m.board.mapMarker(s, base) + base.Foreground(colTitleHi).Render(right+" ")
			}
			cells = append(cells, base.Width(cellW).Render(strings.Join(cell, "\n")))
		}
		rows = append(rows, strings.Split(lipgloss.JoinHorizontal(lipgloss.Top, cells...), "\n")...)
	}
	return rows, focusRow, currentRow
}

func (m *sessionMinimap) detail(selected state.Session, base lipgloss.Style, w int) (string, string) {
	if selected.ID == "" {
		return "No sessions", ""
	}

	icon, color := agentIcon(selected.Agent)
	status := selected.EffectiveState(m.board.lastSweepAt)
	if status == state.StateReadyQuiet {
		status = state.StateReady
	}
	meta := mapText(selected.Agent) + " · " + status
	name := truncateWidth(mapText(selected.Title), max(1, w-lipgloss.Width(meta)-5))
	gap := max(1, w-lipgloss.Width(icon+" "+name+meta))
	title := base.Foreground(color).Render(icon) + base.Foreground(colTitleHi).Render(" "+name) + base.Render(strings.Repeat(" ", gap)+meta)
	reply := mapText(selected.LastReply)
	if reply == "" {
		reply = mapText(selected.Reason)
	}
	return title, reply
}
