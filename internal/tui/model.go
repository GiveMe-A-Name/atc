package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-runewidth"

	"github.com/qixuan/atc/internal/config"
	"github.com/qixuan/atc/internal/state"
	"github.com/qixuan/atc/internal/tmux"
)

// OpenCode Warm Charcoal palette
const (
	colCanvas     = lipgloss.Color("#131111")
	colHairline   = lipgloss.Color("#221E1D")
	colHairActive = lipgloss.Color("#362F2C")
	colTitleHi    = lipgloss.Color("#EDE8E2")
	colTitleFocus = lipgloss.Color("#FFFDFB")
	colTitleNorm  = lipgloss.Color("#9E9690")
	colTitleDone  = lipgloss.Color("#CFC8C0")
	colDim        = lipgloss.Color("#59524E")
	colDimmer     = lipgloss.Color("#48423F")
	colClock      = lipgloss.Color("#6B625E")

	colIdleBar        = lipgloss.Color("#322D2B")
	colWorkBar        = lipgloss.Color("#5C97C9")
	colWorkTitle      = lipgloss.Color("#D6D0CA")
	colWorkMeta       = lipgloss.Color("#6897BF")
	colReadyQuietBar  = lipgloss.Color("#365944")
	colReadyQuietMeta = lipgloss.Color("#4B6B58")
	colReadyBar       = lipgloss.Color("#63C48A")
	colReadyMeta      = lipgloss.Color("#73BD90")
	colReadyBg        = lipgloss.Color("#16251D")
	colAskBar         = lipgloss.Color("#E5A43B")
	colAskMeta        = lipgloss.Color("#C9953E")
	colAskBg          = lipgloss.Color("#1C1610")
	colPermBar        = lipgloss.Color("#B78BFA")
	colPermMet        = lipgloss.Color("#9D7AD6")
	colPermBg         = lipgloss.Color("#1B1622")
	colErrBar         = lipgloss.Color("#E05A5A")
	colErrMeta        = lipgloss.Color("#C46262")
	colErrBg          = lipgloss.Color("#221414")

	colFocusRunBar = lipgloss.Color("#F0E6DC")
	colFocusMeta   = lipgloss.Color("#B5ACA4")

	colIconClaude = lipgloss.Color("#D97757")
	colIconCodex  = lipgloss.Color("#D4CFC9")
	colIconAgy    = lipgloss.Color("#7AA2F7")

	colFocusRunBg   = lipgloss.Color("#332D2A")
	colFocusWorkBg  = lipgloss.Color("#1D2D3B")
	colFocusReadyBg = lipgloss.Color("#22362B")
	colFocusAskBg   = lipgloss.Color("#3D2E1B")
	colFocusPermBg  = lipgloss.Color("#332544")
	colFocusErrBg   = lipgloss.Color("#422121")
)

var spinnerFrames = []string{"⠋", "⠙", "⠸", "⠴", "⠦", "⠇"}

type mode int

const (
	modeNormal mode = iota
	modeSpawn
	modeAddSector
	modeConfirmClose
)

type TickMsg time.Time
type reconcileMsg struct{}
type syncTitlesMsg struct{}
type SessionsChangedMsg struct{}
type AttachDoneMsg struct {
	SessionID string
	Err       error
}

type Model struct {
	cfg     config.Config
	cfgPath string
	store   *state.Store

	width  int
	height int

	sessions []state.Session
	bySector map[string][]state.Session

	// Cursor & viewport state (spatial stability)
	colIdx     int
	rowIdx     int
	colOffset  int
	rowOffsets map[int]int

	// Automatic silent sweep reservoir + subtle working spinner
	sweepInterval time.Duration
	lastSweepAt   time.Time
	nextSweepAt   time.Time
	spinIdx       int

	mode        mode
	sectorInput string
	lastAgent   string
	statusMsg   string

	// Pin the close target so background refreshes cannot change what is confirmed.
	closeTarget  state.Session
	closeConfirm bool

	watchCh <-chan struct{}
	cancel  context.CancelFunc
}

func New(cfg config.Config, cfgPath string, store *state.Store) Model {
	now := time.Now()
	interval := time.Duration(cfg.SweepMinutes) * time.Minute
	if interval <= 0 {
		interval = 20 * time.Minute
	}
	ctx, cancel := context.WithCancel(context.Background())
	watchCh, _ := store.Watch(ctx)

	m := Model{
		cfg:           cfg,
		cfgPath:       cfgPath,
		store:         store,
		bySector:      make(map[string][]state.Session),
		rowOffsets:    make(map[int]int),
		sweepInterval: interval,
		lastSweepAt:   now,
		nextSweepAt:   now.Add(interval),
		lastAgent:     cfg.DefaultAgent,
		watchCh:       watchCh,
		cancel:        cancel,
	}
	m.reloadSessions()
	return m
}

// Close stops background watchers owned by the TUI model.
func (m Model) Close() {
	if m.cancel != nil {
		m.cancel()
	}
}

func (m Model) Init() tea.Cmd {
	return tea.Batch(
		tickCmd(),
		syncTitlesCmd(),
		reconcileCmd(),
		waitWatchCmd(m.watchCh),
	)
}

func syncTitlesCmd() tea.Cmd {
	return func() tea.Msg {
		return syncTitlesMsg{}
	}
}

func tickCmd() tea.Cmd {
	return tea.Tick(500*time.Millisecond, func(t time.Time) tea.Msg {
		return TickMsg(t)
	})
}

func reconcileCmd() tea.Cmd {
	return tea.Tick(3*time.Second, func(time.Time) tea.Msg {
		return reconcileMsg{}
	})
}

func waitWatchCmd(ch <-chan struct{}) tea.Cmd {
	if ch == nil {
		return nil
	}
	return func() tea.Msg {
		_, ok := <-ch
		if !ok {
			return nil
		}
		return SessionsChangedMsg{}
	}
}

func (m *Model) reloadSessions() {
	all, err := m.store.LoadAll()
	if err != nil {
		m.statusMsg = err.Error()
		return
	}
	m.sessions = all
	grouped := make(map[string][]state.Session, len(m.cfg.Sectors))
	for _, s := range all {
		grouped[s.Sector] = append(grouped[s.Sector], s)
	}
	m.bySector = grouped
	m.clampCursor()
}

func (m *Model) clampCursor() {
	if len(m.cfg.Sectors) == 0 {
		m.colIdx = 0
		m.rowIdx = 0
		return
	}
	if m.colIdx < 0 {
		m.colIdx = 0
	}
	if m.colIdx >= len(m.cfg.Sectors) {
		m.colIdx = len(m.cfg.Sectors) - 1
	}
	tasks := m.sectorTasks(m.colIdx)
	if len(tasks) == 0 {
		m.rowIdx = 0
	} else {
		if m.rowIdx < 0 {
			m.rowIdx = 0
		}
		if m.rowIdx >= len(tasks) {
			m.rowIdx = len(tasks) - 1
		}
	}
	m.ensureVisible()
}

func (m Model) sectorTasks(col int) []state.Session {
	if col < 0 || col >= len(m.cfg.Sectors) {
		return nil
	}
	return m.bySector[m.cfg.Sectors[col].Name]
}

func (m Model) focusedSession() (state.Session, bool) {
	tasks := m.sectorTasks(m.colIdx)
	if len(tasks) == 0 || m.rowIdx < 0 || m.rowIdx >= len(tasks) {
		return state.Session{}, false
	}
	return tasks[m.rowIdx], true
}

func (m Model) visibleColCount() int {
	total := len(m.cfg.Sectors)
	if total == 0 {
		return 1
	}
	maxCols := 4
	if m.width > 0 {
		avail := m.width - 6
		byWidth := avail / 26
		if byWidth < 1 {
			byWidth = 1
		}
		if byWidth < maxCols {
			maxCols = byWidth
		}
	}
	if total < maxCols {
		return total
	}
	return maxCols
}

func (m Model) visibleRowsPerCol() int {
	// Top bar (3) + sector header (3) + bottom bar (2) + margins (2) = 10 lines overhead.
	// Each task item takes 3 lines (2 content lines + 1 spacer line).
	if m.height <= 14 {
		return 2
	}
	avail := m.height - 11
	rows := avail / 3
	if rows < 1 {
		rows = 1
	}
	return rows
}

func (m *Model) ensureVisible() {
	visCols := m.visibleColCount()
	if m.colIdx < m.colOffset {
		m.colOffset = m.colIdx
	}
	if m.colIdx >= m.colOffset+visCols {
		m.colOffset = m.colIdx - visCols + 1
	}
	if m.colOffset < 0 {
		m.colOffset = 0
	}

	visRows := m.visibleRowsPerCol()
	off := m.rowOffsets[m.colIdx]
	if m.rowIdx < off {
		off = m.rowIdx
	}
	if m.rowIdx >= off+visRows {
		off = m.rowIdx - visRows + 1
	}
	if off < 0 {
		off = 0
	}
	m.rowOffsets[m.colIdx] = off
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.ensureVisible()
		return m, nil

	case TickMsg:
		now := time.Time(msg)
		m.spinIdx = (m.spinIdx + 1) % len(spinnerFrames)
		if !now.Before(m.nextSweepAt) {
			// Automatic sweep gate opens: reveal all batched `ready` completions and start next silent cycle.
			m.lastSweepAt = now
			m.nextSweepAt = now.Add(m.sweepInterval)
		}
		return m, tickCmd()

	case syncTitlesMsg:
		m.syncAllPaneTitles()
		return m, nil

	case reconcileMsg:
		m.reconcileTmux()
		return m, reconcileCmd()

	case SessionsChangedMsg:
		m.reloadSessions()
		return m, waitWatchCmd(m.watchCh)

	case AttachDoneMsg:
		if msg.Err != nil {
			m.statusMsg = msg.Err.Error()
		}
		// Returning from an agent terminal means the user has seen any finished output:
		// transition unread `ready` -> `idle` deterministically.
		if msg.SessionID != "" {
			if cur, err := m.store.Load(msg.SessionID); err == nil {
				if cur.RawState == state.StateReady || cur.RawState == "ok" {
					_, _ = m.store.Update(msg.SessionID, func(s *state.Session) {
						s.RawState = state.StateIdle
						s.Reason = ""
						s.CompletedAt = nil
						s.SeenAfterComplete = false
					})
				}
			}
			m.syncPaneTitle(msg.SessionID)
		}
		// Keep cursor right where it was (spatial stability) and refresh state.
		m.reloadSessions()
		if msg.SessionID != "" {
			m.focusByID(msg.SessionID)
		}
		return m, nil

	case tea.KeyMsg:
		m.statusMsg = ""
		switch m.mode {
		case modeSpawn:
			return m.handleSpawnKey(msg)
		case modeAddSector:
			return m.handleAddSectorKey(msg)
		case modeConfirmClose:
			return m.handleConfirmCloseKey(msg)
		default:
			return m.handleNormalKey(msg)
		}
	}
	return m, nil
}

func (m *Model) focusByID(id string) {
	for ci, sec := range m.cfg.Sectors {
		for ri, s := range m.bySector[sec.Name] {
			if s.ID == id {
				m.colIdx = ci
				m.rowIdx = ri
				m.ensureVisible()
				return
			}
		}
	}
}

func (m Model) handleNormalKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "q", "ctrl+c":
		if m.cancel != nil {
			m.cancel()
		}
		return m, tea.Quit

	case "h", "left":
		if m.colIdx > 0 {
			m.colIdx--
			m.clampCursor()
		}
	case "l", "right":
		if m.colIdx < len(m.cfg.Sectors)-1 {
			m.colIdx++
			m.clampCursor()
		}
	case "tab":
		if len(m.cfg.Sectors) > 0 {
			m.colIdx = (m.colIdx + 1) % len(m.cfg.Sectors)
			m.clampCursor()
		}
	case "shift+tab":
		if len(m.cfg.Sectors) > 0 {
			m.colIdx = (m.colIdx - 1 + len(m.cfg.Sectors)) % len(m.cfg.Sectors)
			m.clampCursor()
		}
	case "j", "down":
		tasks := m.sectorTasks(m.colIdx)
		if m.rowIdx < len(tasks)-1 {
			m.rowIdx++
			m.ensureVisible()
		}
	case "k", "up":
		if m.rowIdx > 0 {
			m.rowIdx--
			m.ensureVisible()
		}
	case "n":
		if len(m.cfg.Sectors) == 0 {
			m.statusMsg = "no sectors — press N to add one"
			return m, nil
		}
		m.mode = modeSpawn
		return m, nil

	case "N":
		m.mode = modeAddSector
		m.sectorInput = ""
		return m, nil

	case "X":
		if len(m.cfg.Sectors) == 0 {
			return m, nil
		}
		sec := m.cfg.Sectors[m.colIdx]
		if len(m.sectorTasks(m.colIdx)) > 0 {
			m.statusMsg = fmt.Sprintf("close active agents in %s first", sec.Name)
			return m, nil
		}
		if m.cfgPath != "" {
			updated, err := config.RemoveSector(m.cfgPath, sec.Name)
			if err != nil {
				m.statusMsg = err.Error()
				return m, nil
			}
			m.cfg = updated
		} else {
			m.cfg.Sectors = append(m.cfg.Sectors[:m.colIdx], m.cfg.Sectors[m.colIdx+1:]...)
		}
		m.clampCursor()
		return m, nil

	case "x":
		if s, ok := m.focusedSession(); ok {
			m.mode = modeConfirmClose
			m.closeTarget = s
			m.closeConfirm = false
		}
		return m, nil

	case "enter":
		s, ok := m.focusedSession()
		if !ok {
			return m, nil
		}
		return m.attachSession(s)
	}
	return m, nil
}

func (m Model) handleConfirmCloseKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "tab", "shift+tab", "h", "l", "left", "right":
		m.closeConfirm = !m.closeConfirm
		return m, nil
	case "y", "Y":
		m.closeConfirm = true
	case "esc", "n", "N", "q", "ctrl+c":
		m.closeConfirm = false
	case "enter":
		// Enter accepts the selected button; Cancel is selected initially.
	default:
		return m, nil
	}

	s, confirmed := m.closeTarget, m.closeConfirm
	m.mode = modeNormal
	m.closeTarget = state.Session{}
	m.closeConfirm = false
	if !confirmed || s.ID == "" {
		return m, nil
	}

	// A session may have exited while the dialog was open. Never close the
	// next session that moved into its position after a background refresh.
	if _, err := m.store.Load(s.ID); err != nil {
		m.reloadSessions()
		if !os.IsNotExist(err) {
			m.statusMsg = err.Error()
		}
		return m, nil
	}
	if s.TmuxTarget != "" {
		if err := tmux.Kill(s.TmuxTarget); err != nil {
			m.statusMsg = err.Error()
			return m, nil
		}
	}
	if err := m.store.Delete(s.ID); err != nil {
		m.statusMsg = err.Error()
		return m, nil
	}
	m.reloadSessions()
	return m, nil
}

func (m Model) handleAddSectorKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc, tea.KeyCtrlC:
		m.mode = modeNormal
		m.sectorInput = ""
		return m, nil
	case tea.KeyCtrlU:
		m.sectorInput = ""
		return m, nil
	case tea.KeyBackspace:
		r := []rune(m.sectorInput)
		if len(r) > 0 {
			m.sectorInput = string(r[:len(r)-1])
		}
		return m, nil
	case tea.KeyEnter:
		raw := strings.TrimSpace(m.sectorInput)
		m.mode = modeNormal
		m.sectorInput = ""
		if raw == "" {
			return m, nil
		}
		alias, pathArg := "", raw
		if idx := strings.Index(raw, ":"); idx > 0 && !strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "~") {
			alias = strings.TrimSpace(raw[:idx])
			pathArg = strings.TrimSpace(raw[idx+1:])
		}
		cfgPath := m.cfgPath
		if cfgPath == "" {
			cfgPath = config.ConfigPath()
		}
		updated, _, err := config.AddSector(cfgPath, pathArg, alias)
		if err != nil {
			m.statusMsg = err.Error()
			return m, nil
		}
		m.cfg = updated
		m.colIdx = len(m.cfg.Sectors) - 1
		m.rowIdx = 0
		m.ensureVisible()
		return m, nil
	case tea.KeyRunes:
		m.sectorInput += string(msg.Runes)
		return m, nil
	case tea.KeySpace:
		m.sectorInput += " "
		return m, nil
	}
	return m, nil
}

func (m Model) handleSpawnKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	var agent string
	switch msg.String() {
	case "esc", "q", "ctrl+c":
		m.mode = modeNormal
		return m, nil
	case "c":
		agent = "claude"
	case "x":
		agent = "codex"
	case "a":
		agent = "agy"
	case "enter":
		agent = m.lastAgent
		if agent == "" {
			agent = m.cfg.DefaultAgent
		}
	default:
		return m, nil
	}

	m.mode = modeNormal
	m.lastAgent = agent
	sec := m.cfg.Sectors[m.colIdx]
	id := state.NewID()
	agentCmd := m.cfg.AgentCommand(agent)
	setEnv, unsetEnv := m.cfg.ResolveAgentEnv(agent)
	target, err := tmux.Spawn(id, sec.Name, agent, agentCmd, sec.Path, m.cfg.DetachKey, setEnv, unsetEnv)
	if err != nil {
		m.statusMsg = err.Error()
		return m, nil
	}
	now := time.Now()
	sess := state.Session{
		ID:         id,
		Sector:     sec.Name,
		Agent:      agent,
		Title:      "",
		RawState:   state.StateIdle,
		TmuxTarget: target,
		Cwd:        sec.Path,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if err := m.store.Save(sess); err != nil {
		m.statusMsg = err.Error()
		return m, nil
	}
	m.reloadSessions()
	m.focusByID(id)
	return m.attachSession(sess)
}

func (m Model) attachSession(s state.Session) (tea.Model, tea.Cmd) {
	cmd := tmux.AttachCmd(s.TmuxTarget, m.cfg.DetachKey)
	id := s.ID
	return m, tea.ExecProcess(cmd, func(err error) tea.Msg {
		return AttachDoneMsg{SessionID: id, Err: err}
	})
}

func (m *Model) reconcileTmux() {
	panes, err := tmux.ListPanes()
	if err != nil {
		return
	}
	host, _ := os.Hostname()
	changed := false
	for _, s := range m.sessions {
		p, exists := panes[s.TmuxTarget]
		if !exists {
			// Session was cleanly exited and removed outside ATC.
			_ = m.store.Delete(s.ID)
			changed = true
			continue
		}
		if p.Dead {
			if p.DeadStatus != 0 && s.RawState != state.StateErr {
				_, _ = m.store.Update(s.ID, func(cur *state.Session) {
					cur.RawState = state.StateErr
					cur.Reason = fmt.Sprintf("exit %d", p.DeadStatus)
				})
				changed = true
			} else if p.DeadStatus == 0 {
				_ = tmux.Kill(s.TmuxTarget)
				_ = m.store.Delete(s.ID)
				changed = true
			}
			continue
		}
		// Sync agent-generated terminal title (e.g. Codex/Claude session summary) unless manually locked.
		if !s.TitleLocked {
			if paneTitle := extractAgentPaneTitle(p.Title, s.Agent, s.Sector, s.Cwd, host); paneTitle != "" && paneTitle != s.Title {
				_, _ = m.store.Update(s.ID, func(cur *state.Session) {
					if !cur.TitleLocked {
						cur.Title = paneTitle
					}
				})
				changed = true
			}
		}
		// Lightweight tail inspection for live upstream/network errors and agy permission prompts.
		if s.RawState == state.StateWorking || s.RawState == state.StateIdle || s.RawState == "run" {
			if tail, err := tmux.CaptureTail(s.TmuxTarget, 8); err == nil {
				if errReason := detectUpstreamError(tail); errReason != "" {
					_, _ = m.store.Update(s.ID, func(cur *state.Session) {
						cur.RawState = state.StateErr
						cur.Reason = errReason
					})
					changed = true
				} else if s.Agent == "agy" && (s.RawState == state.StateWorking || s.RawState == "run") && looksLikePermissionPrompt(tail) {
					_, _ = m.store.Update(s.ID, func(cur *state.Session) {
						cur.RawState = state.StatePerm
						cur.Reason = "permission"
					})
					changed = true
				}
			}
		}
	}
	if changed {
		m.reloadSessions()
	}
}

func (m *Model) syncAllPaneTitles() {
	panes, err := tmux.ListPanes()
	if err != nil || len(panes) == 0 {
		return
	}
	host, _ := os.Hostname()
	changed := false
	for _, s := range m.sessions {
		if s.TitleLocked || s.TmuxTarget == "" {
			continue
		}
		p, exists := panes[s.TmuxTarget]
		if !exists || p.Dead {
			continue
		}
		if paneTitle := extractAgentPaneTitle(p.Title, s.Agent, s.Sector, s.Cwd, host); paneTitle != "" && paneTitle != s.Title {
			_, _ = m.store.Update(s.ID, func(cur *state.Session) {
				if !cur.TitleLocked {
					cur.Title = paneTitle
				}
			})
			changed = true
		}
	}
	if changed {
		m.reloadSessions()
	}
}

func (m *Model) syncPaneTitle(sessionID string) {
	cur, err := m.store.Load(sessionID)
	if err != nil || cur.TitleLocked || cur.TmuxTarget == "" {
		return
	}
	panes, err := tmux.ListPanes()
	if err != nil {
		return
	}
	p, exists := panes[cur.TmuxTarget]
	if !exists || p.Dead {
		return
	}
	host, _ := os.Hostname()
	if paneTitle := extractAgentPaneTitle(p.Title, cur.Agent, cur.Sector, cur.Cwd, host); paneTitle != "" && paneTitle != cur.Title {
		_, _ = m.store.Update(cur.ID, func(s *state.Session) {
			if !s.TitleLocked {
				s.Title = paneTitle
			}
		})
	}
}

// extractAgentPaneTitle cleans a tmux pane title emitted by agent CLIs (e.g. Codex's
// "Respond to greeting | atc" or Claude Code's "✳ Fix auth bug") and filters out
// meaningless defaults like hostnames, directory/sector names, and bare shell/agent names.
func extractAgentPaneTitle(paneTitle, agent, sector, cwd, hostname string) string {
	t := strings.TrimSpace(paneTitle)
	if t == "" {
		return ""
	}

	// Strip leading spinner/status glyphs emitted by Claude Code or other TUIs.
	t = strings.TrimLeftFunc(t, func(r rune) bool {
		if r >= 0x2800 && r <= 0x28FF { // Braille spinner characters
			return true
		}
		switch r {
		case ' ', '\t', '✳', '✻', '✽', '✦', '◈', '•', '·', '▸', '›', '●', '○':
			return true
		}
		return false
	})
	t = strings.TrimSpace(t)
	if t == "" {
		return ""
	}

	baseDir := ""
	if strings.TrimSpace(cwd) != "" {
		baseDir = filepath.Base(strings.TrimRight(cwd, "/"))
	}

	// Strip trailing " | <sector/dir/agent>" suffix used by Codex CLI.
	if idx := strings.LastIndex(t, " | "); idx > 0 {
		suffix := strings.TrimSpace(t[idx+3:])
		if matchesAnyFold(suffix, sector, baseDir, agent) {
			t = strings.TrimSpace(t[:idx])
		}
	}
	if t == "" {
		return ""
	}

	host := strings.TrimSpace(hostname)
	shortHost := host
	if dot := strings.IndexByte(shortHost, '.'); dot > 0 {
		shortHost = shortHost[:dot]
	}

	if matchesAnyFold(t,
		host,
		shortHost,
		sector,
		baseDir,
		cwd,
		agent,
		"claude", "claude code", "codex", "openai codex", "agy", "antigravity",
		"zsh", "bash", "fish", "sh", "-zsh", "-bash", "tmux",
	) {
		return ""
	}

	if strings.HasPrefix(t, "/") || strings.HasPrefix(t, "~/") {
		return ""
	}
	if shortHost != "" && strings.Contains(strings.ToLower(t), "@"+strings.ToLower(shortHost)) {
		return ""
	}

	return t
}

func matchesAnyFold(val string, candidates ...string) bool {
	for _, c := range candidates {
		c = strings.TrimSpace(c)
		if c != "" && strings.EqualFold(val, c) {
			return true
		}
	}
	return false
}

func detectUpstreamError(tail string) string {
	low := strings.ToLower(tail)
	switch {
	case strings.Contains(low, "location is not supported") || strings.Contains(low, "failed_precondition"):
		return "geo/proxy"
	case strings.Contains(low, "429") || strings.Contains(low, "rate limit exceeded") || strings.Contains(low, "quota exceeded"):
		return "rate limit"
	case strings.Contains(low, "econnreset") || strings.Contains(low, "econnrefused") || strings.Contains(low, "fetch failed") || strings.Contains(low, "network error"):
		return "network"
	case strings.Contains(low, "etimedout") || strings.Contains(low, "request timed out"):
		return "timeout"
	case strings.Contains(low, "502 bad gateway") || strings.Contains(low, "503 service") || strings.Contains(low, "overloaded_error") || strings.Contains(low, "internal server error"):
		return "upstream"
	default:
		return ""
	}
}

func looksLikePermissionPrompt(tail string) bool {
	low := strings.ToLower(tail)
	cues := []string{
		"allow once",
		"always allow",
		"approve command",
		"permission required",
		"do you want to run",
	}
	for _, c := range cues {
		if strings.Contains(low, c) {
			return true
		}
	}
	return false
}

// ---------------- Rendering (V3 OpenCode Warm Borderless) ----------------

func (m Model) View() string {
	w := m.width
	h := m.height
	if w <= 0 {
		w = 120
	}
	if h <= 0 {
		h = 34
	}

	innerW := w - 4
	if innerW < 40 {
		innerW = 40
	}

	topBar := m.renderTopBar(innerW)
	sepLine := lipgloss.NewStyle().Foreground(colHairline).Background(colCanvas).Render(strings.Repeat("─", innerW))
	bodyH := h - 6
	if bodyH < 6 {
		bodyH = 6
	}
	body := m.renderColumns(innerW, bodyH)
	if m.mode == modeConfirmClose {
		body = lipgloss.Place(innerW, bodyH, lipgloss.Center, lipgloss.Center,
			m.renderCloseDialog(innerW), lipgloss.WithWhitespaceBackground(colCanvas))
	}
	bottomBar := m.renderBottomBar(innerW)

	content := lipgloss.JoinVertical(
		lipgloss.Left,
		topBar,
		sepLine,
		"",
		body,
		sepLine,
		bottomBar,
	)

	return lipgloss.Place(
		w, h,
		lipgloss.Center, lipgloss.Top,
		lipgloss.NewStyle().Background(colCanvas).Padding(1, 2).Render(content),
		lipgloss.WithWhitespaceBackground(colCanvas),
	)
}

func (m Model) renderTopBar(innerW int) string {
	left := lipgloss.NewStyle().Foreground(colTitleHi).Bold(true).Background(colCanvas).Render("ATC") +
		lipgloss.NewStyle().Foreground(colDim).Background(colCanvas).Render(
			fmt.Sprintf("  /  %d sectors  ·  %d agents", len(m.cfg.Sectors), len(m.sessions)),
		)

	errCount, permCount, askCount, readyCount := 0, 0, 0, 0
	for _, s := range m.sessions {
		switch s.EffectiveState(m.lastSweepAt) {
		case state.StateErr:
			errCount++
		case state.StatePerm:
			permCount++
		case state.StateAsk:
			askCount++
		case state.StateReady:
			readyCount++
		}
	}

	var rParts []string
	if errCount > 0 {
		rParts = append(rParts,
			lipgloss.NewStyle().Foreground(colErrBar).Background(colCanvas).Render(fmt.Sprintf("● %d err", errCount)),
		)
	}
	if permCount > 0 {
		rParts = append(rParts,
			lipgloss.NewStyle().Foreground(colPermBar).Background(colCanvas).Render(fmt.Sprintf("● %d perm", permCount)),
		)
	}
	if askCount > 0 {
		rParts = append(rParts,
			lipgloss.NewStyle().Foreground(colAskBar).Background(colCanvas).Render(fmt.Sprintf("● %d confirm", askCount)),
		)
	}
	if readyCount > 0 {
		rParts = append(rParts,
			lipgloss.NewStyle().Foreground(colReadyBar).Background(colCanvas).Render(fmt.Sprintf("● %d ready", readyCount)),
		)
	}

	rem := time.Until(m.nextSweepAt)
	if rem < 0 {
		rem = 0
	}
	mins := int(rem.Minutes())
	secs := int(rem.Seconds()) % 60
	rParts = append(rParts,
		lipgloss.NewStyle().Foreground(colClock).Background(colCanvas).Render(fmt.Sprintf("sweep %02d:%02d", mins, secs)),
	)

	right := strings.Join(rParts, lipgloss.NewStyle().Background(colCanvas).Render("   "))
	gap := innerW - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 2 {
		gap = 2
	}
	return left + lipgloss.NewStyle().Background(colCanvas).Render(strings.Repeat(" ", gap)) + right
}

func (m Model) renderColumns(innerW, bodyH int) string {
	if len(m.cfg.Sectors) == 0 {
		return lipgloss.NewStyle().Foreground(colDim).Background(colCanvas).Height(bodyH).
			Render("No sectors configured in ~/.config/atc/config.toml")
	}

	visCols := m.visibleColCount()
	gapW := 4
	if visCols <= 1 {
		gapW = 0
	}
	colW := (innerW - gapW*(visCols-1)) / visCols
	if colW < 20 {
		colW = 20
	}

	visRows := m.visibleRowsPerCol()
	var cols []string

	for i := 0; i < visCols; i++ {
		ci := m.colOffset + i
		if ci >= len(m.cfg.Sectors) {
			break
		}
		sec := m.cfg.Sectors[ci]
		tasks := m.bySector[sec.Name]
		isColFocus := ci == m.colIdx

		// Column header: strong contrast on active sector (warm surface strip + ▸ + bold amber rule)
		hdrBg := colCanvas
		nameColor := lipgloss.Color("#6E6661")
		cntColor := colDimmer
		ruleColor := colHairline
		ruleChar := "─"
		focusPrefix := ""
		if isColFocus {
			hdrBg = lipgloss.Color("#211D1B")
			nameColor = colTitleFocus
			cntColor = colTitleDone
			ruleColor = colAskBar
			ruleChar = "━"
			focusPrefix = "▸ "
		}
		prefix := ""
		if i == 0 && m.colOffset > 0 {
			prefix = "‹ "
		}
		suffix := ""
		if i == visCols-1 && m.colOffset+visCols < len(m.cfg.Sectors) {
			suffix = " ›"
		}
		cntStr := fmt.Sprintf("%d%s", len(tasks), suffix)
		padL := " "
		padR := " "
		if !isColFocus {
			padL = ""
			padR = ""
		}
		maxNameW := colW - lipgloss.Width(padL) - lipgloss.Width(prefix) - lipgloss.Width(focusPrefix) - lipgloss.Width(cntStr) - lipgloss.Width(padR) - 2
		secTitle := truncateWidth(sec.Name, maxNameW)
		hdrLeft := lipgloss.NewStyle().Background(hdrBg).Render(padL) +
			lipgloss.NewStyle().Foreground(colDim).Background(hdrBg).Render(prefix) +
			lipgloss.NewStyle().Foreground(colAskBar).Bold(true).Background(hdrBg).Render(focusPrefix) +
			lipgloss.NewStyle().Foreground(nameColor).Bold(isColFocus).Background(hdrBg).Render(secTitle)
		hdrRight := lipgloss.NewStyle().Foreground(cntColor).Bold(isColFocus).Background(hdrBg).Render(cntStr) +
			lipgloss.NewStyle().Background(hdrBg).Render(padR)
		hdrGap := colW - lipgloss.Width(hdrLeft) - lipgloss.Width(hdrRight)
		if hdrGap < 1 {
			hdrGap = 1
		}
		hdrLine := hdrLeft + lipgloss.NewStyle().Background(hdrBg).Render(strings.Repeat(" ", hdrGap)) + hdrRight
		ruleLine := lipgloss.NewStyle().Foreground(ruleColor).Background(colCanvas).Render(strings.Repeat(ruleChar, colW))

		var lines []string
		lines = append(lines, hdrLine, ruleLine, "")

		if len(tasks) == 0 {
			if isColFocus {
				emptyBg := colFocusRunBg
				bar := lipgloss.NewStyle().Foreground(colAskBar).Background(emptyBg).Render("█")
				cursor := lipgloss.NewStyle().Background(emptyBg).Render(" ") +
					lipgloss.NewStyle().Foreground(colAskBar).Bold(true).Background(emptyBg).Render("▸") +
					lipgloss.NewStyle().Background(emptyBg).Render(" ")
				txt := lipgloss.NewStyle().Foreground(colTitleHi).Background(emptyBg).Render("empty · press n")
				rem := colW - lipgloss.Width(bar) - lipgloss.Width(cursor) - lipgloss.Width(txt)
				if rem < 0 {
					rem = 0
				}
				lines = append(lines, bar+cursor+txt+lipgloss.NewStyle().Background(emptyBg).Render(strings.Repeat(" ", rem)))
			} else {
				lines = append(lines, lipgloss.NewStyle().Foreground(colDimmer).Background(colCanvas).Width(colW).Render("│   · empty"))
			}
		} else {
			off := m.rowOffsets[ci]
			if off > 0 {
				lines = append(lines, lipgloss.NewStyle().Foreground(colDim).Background(colCanvas).Width(colW).
					Render(fmt.Sprintf("  ↑ +%d", off)))
			}
			end := off + visRows
			if end > len(tasks) {
				end = len(tasks)
			}
			for ri := off; ri < end; ri++ {
				focused := isColFocus && ri == m.rowIdx
				lines = append(lines, m.renderTask(tasks[ri], colW, focused))
				if ri < end-1 {
					lines = append(lines, lipgloss.NewStyle().Background(colCanvas).Width(colW).Render(""))
				}
			}
			if rem := len(tasks) - end; rem > 0 {
				lines = append(lines, lipgloss.NewStyle().Foreground(colDim).Background(colCanvas).Width(colW).
					Render(fmt.Sprintf("  ↓ +%d", rem)))
			}
		}

		colBlock := lipgloss.NewStyle().
			Width(colW).
			Height(bodyH).
			Background(colCanvas).
			Render(strings.Join(lines, "\n"))
		cols = append(cols, colBlock)
		if i < visCols-1 {
			cols = append(cols, lipgloss.NewStyle().Width(gapW).Height(bodyH).Background(colCanvas).Render(""))
		}
	}

	return lipgloss.JoinHorizontal(lipgloss.Top, cols...)
}

func (m Model) renderTask(s state.Session, colW int, focused bool) string {
	eff := s.EffectiveState(m.lastSweepAt)

	bg := colCanvas
	barChar := "│"
	barColor := colIdleBar
	titleColor := colTitleNorm
	metaColor := colDim
	cueColor := colFocusRunBar
	subText := s.Agent

	switch eff {
	case state.StateWorking:
		barChar = "▎"
		barColor = colWorkBar
		titleColor = colWorkTitle
		metaColor = colWorkMeta
		cueColor = colWorkBar
		spin := spinnerFrames[m.spinIdx%len(spinnerFrames)]
		subText = fmt.Sprintf("%s %s", spin, s.Agent)
		if focused {
			bg = colFocusWorkBg
			metaColor = colWorkBar
		}
	case state.StateReadyQuiet:
		barChar = "│"
		barColor = colReadyQuietBar
		titleColor = colTitleNorm
		metaColor = colReadyQuietMeta
		cueColor = colReadyBar
		subText = "✓ " + s.Agent
		if focused {
			bg = colFocusReadyBg
			barColor = colReadyBar
			metaColor = colReadyMeta
		}
	case state.StateReady:
		barChar = "▌"
		barColor = colReadyBar
		titleColor = colTitleHi
		metaColor = colReadyMeta
		cueColor = colReadyBar
		bg = colReadyBg
		subText = fmt.Sprintf("✓ %s · ready", s.Agent)
		if focused {
			bg = colFocusReadyBg
			metaColor = colReadyBar
		}
	case state.StateAsk:
		barChar = "▌"
		barColor = colAskBar
		titleColor = colTitleHi
		metaColor = colAskMeta
		cueColor = colAskBar
		bg = colAskBg
		reason := s.Reason
		if reason == "" {
			reason = "confirm"
		}
		subText = fmt.Sprintf("! %s · %s", s.Agent, reason)
		if focused {
			bg = colFocusAskBg
			metaColor = colAskBar
		}
	case state.StatePerm:
		barChar = "▌"
		barColor = colPermBar
		titleColor = colTitleHi
		metaColor = colPermMet
		cueColor = colPermBar
		bg = colPermBg
		reason := s.Reason
		if reason == "" {
			reason = "permission"
		}
		subText = fmt.Sprintf("? %s · %s", s.Agent, reason)
		if focused {
			bg = colFocusPermBg
			metaColor = colPermBar
		}
	case state.StateErr:
		barChar = "▌"
		barColor = colErrBar
		titleColor = colTitleHi
		metaColor = colErrMeta
		cueColor = colErrBar
		bg = colErrBg
		reason := s.Reason
		if reason == "" {
			reason = "error"
		}
		subText = fmt.Sprintf("× %s · %s", s.Agent, reason)
		if focused {
			bg = colFocusErrBg
			metaColor = colErrBar
		}
	default: // idle
		if focused {
			bg = colFocusRunBg
			barColor = colFocusRunBar
			metaColor = colFocusMeta
		}
	}

	if focused {
		barChar = "█"
		titleColor = colTitleFocus
	}

	title := strings.TrimSpace(s.Title)
	if title == "new" {
		title = ""
	}

	cueW := 0
	if focused {
		cueW = 3
	}

	contentW := colW - 4 // 1 bar + 3 left prefix ("   " or " ▸ ")
	if contentW < 8 {
		contentW = 8
	}

	iconGlyph, iconColor := agentIcon(s.Agent)
	iconSeg := lipgloss.NewStyle().Foreground(iconColor).Bold(focused).Background(bg).Render(iconGlyph)
	iconW := lipgloss.Width(iconSeg)

	iconSep := ""
	tRendered := ""
	usedW := iconW
	if title != "" {
		maxTitleW := contentW - iconW - 1 - cueW
		titleStr := truncateWidth(title, maxTitleW)
		if titleStr != "" {
			iconSep = lipgloss.NewStyle().Background(bg).Render(" ")
			tRendered = lipgloss.NewStyle().Foreground(titleColor).Bold(focused).Background(bg).Render(titleStr)
			usedW += 1 + lipgloss.Width(tRendered)
		}
	}
	subStr := truncateWidth(subText, contentW)

	barSeg := lipgloss.NewStyle().Foreground(barColor).Background(bg).Render(barChar)
	pad1Seg := lipgloss.NewStyle().Background(bg).Render("   ")
	if focused {
		pad1Seg = lipgloss.NewStyle().Background(bg).Render(" ") +
			lipgloss.NewStyle().Foreground(cueColor).Bold(true).Background(bg).Render("▸") +
			lipgloss.NewStyle().Background(bg).Render(" ")
	}
	pad2Seg := lipgloss.NewStyle().Background(bg).Render("   ")

	// Line 1: bar + focus cursor/padding + agent icon + optional title + optional right-aligned '>' focus cue
	rightGap := contentW - usedW - cueW
	if rightGap < 0 {
		rightGap = 0
	}
	cueRendered := ""
	if focused {
		cueRendered = lipgloss.NewStyle().Foreground(cueColor).Bold(true).Background(bg).Render(" > ")
	}
	line1 := barSeg + pad1Seg + iconSeg + iconSep + tRendered + lipgloss.NewStyle().Background(bg).Render(strings.Repeat(" ", rightGap)) + cueRendered

	// Line 2: bar + lifted/dim agent/status metadata
	mRendered := lipgloss.NewStyle().Foreground(metaColor).Background(bg).Render(subStr)
	mGap := contentW - lipgloss.Width(mRendered)
	if mGap < 0 {
		mGap = 0
	}
	line2 := barSeg + pad2Seg + mRendered + lipgloss.NewStyle().Background(bg).Render(strings.Repeat(" ", mGap))

	return line1 + "\n" + line2
}

func agentIcon(agent string) (string, lipgloss.Color) {
	switch strings.ToLower(strings.TrimSpace(agent)) {
	case "claude":
		return "✻", colIconClaude
	case "codex":
		return "◈", colIconCodex
	case "agy":
		return "✦", colIconAgy
	default:
		return "•", colDim
	}
}

func (m Model) renderCloseDialog(innerW int) string {
	contentW := innerW - 8 // Border and horizontal padding.
	if contentW > 44 {
		contentW = 44
	}
	base := lipgloss.NewStyle().Foreground(colTitleNorm).Background(colCanvas)
	row := base.Width(contentW).Align(lipgloss.Center)
	heading := row.Foreground(colTitleHi).Bold(true).Render("Close agent?")
	// Use stable identifiers, not task titles or workspace names that may be localized.
	details := row.Foreground(colDim).Render(truncateWidth(
		fmt.Sprintf("%s · %s", m.closeTarget.Agent, m.closeTarget.ID), contentW))
	warning := row.Render("The agent process will stop.\nIts session will be removed.")
	button := func(label string, selected bool, color lipgloss.Color) string {
		style := base.Width(12).Align(lipgloss.Center).Foreground(colDim)
		if selected {
			style = style.Foreground(color).Bold(true)
		}
		return style.Render("[ " + label + " ]")
	}
	buttons := row.Render(button("Cancel", !m.closeConfirm, colTitleHi) + base.Render("    ") +
		button("Close", m.closeConfirm, colErrBar))
	blank := row.Render("")
	content := lipgloss.JoinVertical(lipgloss.Left, heading, details, blank, warning, blank, buttons)
	return base.Width(contentW+6).Padding(1, 3).
		Border(lipgloss.RoundedBorder()).BorderForeground(colHairActive).BorderBackground(colCanvas).
		Render(content)
}

func (m Model) renderBottomBar(innerW int) string {
	if m.mode == modeConfirmClose {
		prompt := "Tab/h/l select · Enter accept · y close · Esc/n cancel"
		return lipgloss.NewStyle().Foreground(colDim).Background(colCanvas).
			Width(innerW).Align(lipgloss.Center).Render(prompt)
	}
	if m.mode == modeSpawn {
		sec := m.cfg.Sectors[m.colIdx].Name
		prompt := lipgloss.NewStyle().Foreground(colTitleHi).Background(colCanvas).Render(fmt.Sprintf("new in %s:  ", sec)) +
			renderHint("c", "claude") +
			renderHint("x", "codex") +
			renderHint("a", "agy") +
			renderHint("enter", m.lastAgent) +
			renderHint("esc", "cancel")
		return lipgloss.NewStyle().Background(colCanvas).Width(innerW).Render(prompt)
	}
	if m.mode == modeAddSector {
		prompt := lipgloss.NewStyle().Foreground(colTitleHi).Background(colCanvas).Render("add sector path (or name:path): ") +
			lipgloss.NewStyle().Foreground(colAskBar).Background(colCanvas).Render(m.sectorInput+"█") +
			lipgloss.NewStyle().Background(colCanvas).Render("   ") +
			renderHint("enter", "save") +
			renderHint("esc", "cancel")
		return lipgloss.NewStyle().Background(colCanvas).Width(innerW).Render(prompt)
	}

	left := renderHint("hjkl", "move") +
		renderHint("tab", "sector") +
		renderHint("enter", "attach") +
		renderHint("n", "new") +
		renderHint("N", "add sector") +
		renderHint("x", "close") +
		renderHint("q", "quit")

	right := ""
	if m.statusMsg != "" {
		right = lipgloss.NewStyle().Foreground(colErrBar).Background(colCanvas).Render(truncateWidth(m.statusMsg, innerW/2))
	}
	gap := innerW - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 1 {
		gap = 1
	}
	return left + lipgloss.NewStyle().Background(colCanvas).Render(strings.Repeat(" ", gap)) + right
}

func renderHint(key, label string) string {
	return lipgloss.NewStyle().Foreground(colTitleNorm).Background(colCanvas).Render(key) +
		lipgloss.NewStyle().Background(colCanvas).Render(" ") +
		lipgloss.NewStyle().Foreground(colDimmer).Background(colCanvas).Render(label) +
		lipgloss.NewStyle().Background(colCanvas).Render("   ")
}

func truncateWidth(s string, maxW int) string {
	if maxW <= 0 {
		return ""
	}
	if runewidth.StringWidth(s) <= maxW {
		return s
	}
	if maxW <= 1 {
		return runewidth.Truncate(s, maxW, "")
	}
	return runewidth.Truncate(s, maxW, "…")
}
