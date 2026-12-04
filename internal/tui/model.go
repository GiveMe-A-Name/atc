package tui

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-runewidth"

	"github.com/qixuan/atc/internal/config"
	"github.com/qixuan/atc/internal/state"
	"github.com/qixuan/atc/internal/zmx"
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

	colIdleBar   = lipgloss.Color("#322D2B")
	colWorkBar   = lipgloss.Color("#5C97C9")
	colReadyBar  = lipgloss.Color("#63C48A")
	colReadyMeta = lipgloss.Color("#73BD90")
	colAskBar    = lipgloss.Color("#E5A43B")
	colPermBar   = lipgloss.Color("#B78BFA")
	colErrBar    = lipgloss.Color("#E05A5A")

	colFocusRunBar = lipgloss.Color("#F0E6DC")
	colFocusMeta   = lipgloss.Color("#B5ACA4")

	colIconClaude = lipgloss.Color("#D97757")
	colIconCodex  = lipgloss.Color("#D4CFC9")
	colIconAgy    = lipgloss.Color("#7AA2F7")

	colFocusIdleBg  = lipgloss.Color("#332D2A")
	colFocusWorkBg  = lipgloss.Color("#1D2D3B")
	colFocusReadyBg = lipgloss.Color("#22362B")
	colFocusAskBg   = lipgloss.Color("#3D2E1B")
	colFocusPermBg  = lipgloss.Color("#332544")
	colFocusErrBg   = lipgloss.Color("#422121")
)

// Dark RGB tints collapse to the same gray when quantized automatically. Pick
// distinct xterm-256 shades; on 16-color terminals keep the status rail and cursor
// readable on black rather than putting colored text on its own background hue.
func cardColor(rgb lipgloss.Color, ansi256, ansi string) lipgloss.CompleteColor {
	return lipgloss.CompleteColor{TrueColor: string(rgb), ANSI256: ansi256, ANSI: ansi}
}

type cardTints struct{ normal, focused lipgloss.CompleteColor }

func tintPair(normal, focused lipgloss.Color, normal256, focused256 string) cardTints {
	return cardTints{cardColor(normal, normal256, "0"), cardColor(focused, focused256, "0")}
}

var (
	idleTints  = tintPair("#1C1A19", colFocusIdleBg, "234", "241")
	workTints  = tintPair("#17232D", colFocusWorkBg, "17", "60")
	readyTints = tintPair("#16251D", colFocusReadyBg, "22", "65")
	askTints   = tintPair("#2B2219", colFocusAskBg, "58", "94")
	permTints  = tintPair("#251D30", colFocusPermBg, "53", "96")
	errTints   = tintPair("#2D1D1D", colFocusErrBg, "52", "95")
)

var spinnerFrames = []string{"⠋", "⠙", "⠸", "⠴", "⠦", "⠇"}
var spawnAgents = []string{"claude", "codex", "agy"}

type mode int

const (
	modeNormal mode = iota
	modeSpawn
	modeAddSector
	modeConfirmDelete
)

type TickMsg struct{}
type reconcileMsg struct{}

// An empty SessionsChangedMsg asks the board to refresh from the durable store.
type SessionsChangedMsg struct {
	sub  *state.Subscription
	open bool
}
type AttachDoneMsg struct {
	SessionID string
	Err       error
}
type ShellDoneMsg struct {
	Err error
}

type deleteDialog struct {
	heading, name, detail string
	message, action       string
	confirmSelected       bool
	onConfirm             func(*Model)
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
	workspaceIdx int
	agentIdx     int
	cardsFocused bool

	spinIdx int

	mode        mode
	sectorInput string
	lastAgent   string
	statusMsg   string

	pendingDelete deleteDialog

	// Pin the spawn target and selected option while the New agent dialog is open.
	spawnTarget config.Sector
	spawnIdx    int

	updates *sessionUpdates
}

// Bubble Tea copies Model on update. All copies share ownership of the
// current subscription, including one opened after a transient failure.
type sessionUpdates struct {
	sub *state.Subscription
	err error
}

func New(cfg config.Config, cfgPath string, store *state.Store) Model {
	m := Model{
		cfg:       cfg,
		cfgPath:   cfgPath,
		store:     store,
		bySector:  make(map[string][]state.Session),
		lastAgent: cfg.DefaultAgent,
		updates:   &sessionUpdates{},
	}
	m.subscribe()
	return m
}

func (m *Model) subscribe() {
	m.updates.sub, m.updates.err = m.store.Subscribe()
	m.reloadSessions()
}

// Close releases the board's session subscription.
func (m Model) Close() {
	if m.updates != nil && m.updates.sub != nil {
		m.updates.sub.Close()
		m.updates.sub = nil
	}
}

func (m Model) Init() tea.Cmd {
	return tea.Batch(
		tickCmd(),
		func() tea.Msg { return reconcileMsg{} },
		m.waitForSessions(),
	)
}

func tickCmd() tea.Cmd {
	return tea.Tick(500*time.Millisecond, func(time.Time) tea.Msg {
		return TickMsg{}
	})
}

func reconcileCmd() tea.Cmd {
	return tea.Tick(3*time.Second, func(time.Time) tea.Msg {
		return reconcileMsg{}
	})
}

func (m Model) waitForSessions() tea.Cmd {
	sub := m.updates.sub
	if sub == nil {
		return nil
	}
	wake := sub.Wake()
	return func() tea.Msg {
		_, open := <-wake
		return SessionsChangedMsg{sub, open}
	}
}

func (m *Model) readSessionChanges() {
	if m.updates.sub == nil {
		return
	}
	sessions, changed, err := m.updates.sub.Changes()
	if err != nil {
		m.updates.err = err
		if !errors.Is(err, state.ErrSnapshotBusy) {
			m.Close()
		}
	} else if changed {
		m.updates.err = nil
		m.setSessions(sessions)
	}
}

func (m *Model) reloadSessions() error {
	if sub := m.updates.sub; sub != nil {
		sessions, err := sub.Snapshot()
		if err == nil {
			m.updates.err = nil
			m.setSessions(sessions)
			return nil
		}
		m.updates.err = err
		if errors.Is(err, state.ErrSnapshotBusy) {
			return err
		}
		m.Close()
	}
	all, err := m.store.LoadAll()
	if err != nil {
		m.updates.err = err
		return err
	}
	m.setSessions(all)
	return nil
}

func (m *Model) setSessions(all []state.Session) {
	selected, hadSelection := m.focusedSession()
	m.sessions = all
	grouped := make(map[string][]state.Session, len(m.cfg.Sectors))
	for _, s := range all {
		grouped[s.Sector] = append(grouped[s.Sector], s)
	}
	m.bySector = grouped
	if hadSelection {
		for i, session := range m.sectorTasks(m.workspaceIdx) {
			if session.ID == selected.ID {
				m.agentIdx = i
				break
			}
		}
	}
	m.clampCursor()
}

func (m *Model) clampCursor() {
	m.workspaceIdx = max(0, min(m.workspaceIdx, len(m.cfg.Sectors)-1))
	count := len(m.sectorTasks(m.workspaceIdx))
	m.agentIdx = max(0, min(m.agentIdx, count-1))
	if count == 0 {
		m.cardsFocused = false
	}
}

func (m Model) sectorTasks(index int) []state.Session {
	if index < 0 || index >= len(m.cfg.Sectors) {
		return nil
	}
	return m.bySector[m.cfg.Sectors[index].Name]
}

func (m Model) focusedSession() (state.Session, bool) {
	tasks := m.sectorTasks(m.workspaceIdx)
	if len(tasks) == 0 || m.agentIdx < 0 || m.agentIdx >= len(tasks) {
		return state.Session{}, false
	}
	return tasks[m.agentIdx], true
}

func (m *Model) focusFirstCard() {
	m.agentIdx = 0
	m.cardsFocused = len(m.sectorTasks(m.workspaceIdx)) > 0
}

func (m *Model) cycleSelection(step int) {
	if m.cardsFocused {
		count := len(m.sectorTasks(m.workspaceIdx))
		m.agentIdx = (m.agentIdx + step + count) % count
	} else if count := len(m.cfg.Sectors); count > 0 {
		m.workspaceIdx = (m.workspaceIdx + step + count) % count
		m.agentIdx = 0
	}
}

func (m *Model) moveCursor(dx, dy int) {
	if m.cardsFocused {
		if dx != 0 {
			target := m.workspaceIdx + dx
			if target >= 0 && target < len(m.cfg.Sectors) {
				m.workspaceIdx = target
				m.focusFirstCard()
			}
			return
		}
		if dy < 0 && m.agentIdx == 0 {
			m.cardsFocused = false
			return
		}
		m.agentIdx += dy
		m.clampCursor()
		return
	}

	cols := mapColumns(m.contentWidth())
	col := m.workspaceIdx%cols + dx
	target := m.workspaceIdx + dx + dy*cols
	if dy > 0 && target >= len(m.cfg.Sectors) {
		m.focusFirstCard()
		return
	}
	if col < 0 || col >= cols || target < 0 || target >= len(m.cfg.Sectors) {
		return
	}
	m.workspaceIdx = target
	m.agentIdx = 0
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case TickMsg:
		m.spinIdx = (m.spinIdx + 1) % len(spinnerFrames)
		m.readSessionChanges()
		return m, tickCmd()

	case reconcileMsg:
		var wait tea.Cmd
		if m.updates.sub == nil {
			m.subscribe()
			wait = m.waitForSessions()
		}
		m.reconcileSessions()
		return m, tea.Batch(wait, reconcileCmd())

	case SessionsChangedMsg:
		if msg.sub == nil {
			m.reloadSessions()
			return m, nil
		}
		if msg.sub != m.updates.sub {
			return m, nil
		}
		if !msg.open {
			m.Close()
			m.updates.err = errors.New("session subscription closed")
			return m, nil
		}
		m.readSessionChanges()
		return m, m.waitForSessions()

	case AttachDoneMsg:
		if msg.Err != nil {
			m.statusMsg = msg.Err.Error()
		}
		if msg.Err == nil && msg.SessionID != "" {
			if visited, err := m.store.Load(msg.SessionID); err == nil {
				_ = m.acknowledgeCompletion(visited)
			}
		}
		// Keep cursor right where it was (spatial stability) and refresh state.
		m.reloadSessions()
		if msg.SessionID != "" {
			m.focusByID(msg.SessionID)
		}
		return m, nil

	case ShellDoneMsg:
		if msg.Err != nil {
			var exitErr *exec.ExitError
			if !errors.As(msg.Err, &exitErr) {
				m.statusMsg = msg.Err.Error()
			}
		}
		m.reloadSessions()
		return m, nil

	case tea.KeyMsg:
		m.statusMsg = ""
		switch m.mode {
		case modeSpawn:
			return m.handleSpawnKey(msg)
		case modeAddSector:
			return m.handleAddSectorKey(msg)
		case modeConfirmDelete:
			return m.handleConfirmDeleteKey(msg)
		default:
			return m.handleNormalKey(msg)
		}

	default:
		if m.mode == modeNormal && isCtrlSlashUnknownCSI(msg) {
			m.statusMsg = ""
			return m.openShell()
		}
	}
	return m, nil
}

func (m *Model) focusByID(id string) {
	for ci, sec := range m.cfg.Sectors {
		for ri, s := range m.bySector[sec.Name] {
			if s.ID == id {
				m.workspaceIdx = ci
				m.agentIdx = ri
				m.cardsFocused = true
				return
			}
		}
	}
}

func (m Model) handleNormalKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch key := msg.String(); key {
	case "q", "ctrl+c":
		m.Close()
		return m, tea.Quit

	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		m.workspaceIdx = int(key[0] - '1')
		m.agentIdx = 0
		m.clampCursor()
	case "h", "left":
		m.moveCursor(-1, 0)
	case "l", "right":
		m.moveCursor(1, 0)
	case "j", "down":
		m.moveCursor(0, 1)
	case "k", "up":
		m.moveCursor(0, -1)
	case "tab":
		m.cycleSelection(1)
	case "shift+tab":
		m.cycleSelection(-1)
	case `ctrl+\`:
		m.cardsFocused = false
	case "n":
		if len(m.cfg.Sectors) == 0 {
			m.statusMsg = "no sectors — press N to add one"
			return m, nil
		}
		m.mode = modeSpawn
		m.spawnTarget = m.cfg.Sectors[m.workspaceIdx]
		m.spawnIdx = spawnAgentIndex(m.lastAgent, m.cfg.DefaultAgent)
		return m, nil

	case "ctrl+_", "ctrl+/":
		return m.openShell()

	case "N":
		m.mode = modeAddSector
		m.sectorInput = ""
		return m, nil

	case "D":
		if len(m.cfg.Sectors) == 0 {
			return m, nil
		}
		sec := m.cfg.Sectors[m.workspaceIdx]
		if !m.canRemoveSector(sec) {
			return m, nil
		}
		m.mode = modeConfirmDelete
		m.pendingDelete = deleteDialog{
			heading:   "Remove workspace?",
			name:      sec.Name,
			detail:    sec.Path,
			message:   "This removes the workspace from ATC.",
			action:    "Remove",
			onConfirm: func(m *Model) { m.removeSector(sec) },
		}
		return m, nil

	case " ":
		m.markFocusedSeen()
		return m, nil

	case "d":
		if s, ok := m.focusedSession(); m.cardsFocused && ok && s.ID != "" {
			m.mode = modeConfirmDelete
			m.pendingDelete = deleteDialog{
				heading:   "Close agent?",
				name:      s.Title,
				detail:    fmt.Sprintf("%s · %s", s.Agent, s.ID),
				message:   "The agent process will stop.\nIts session will be removed.",
				action:    "Close",
				onConfirm: func(m *Model) { m.closeSession(s.ID) },
			}
		}
		return m, nil

	case "enter":
		if !m.cardsFocused {
			m.focusFirstCard()
			return m, nil
		}
		s, ok := m.focusedSession()
		if !ok {
			return m, nil
		}
		sec := m.cfg.Sectors[m.workspaceIdx]
		cmd, shellDir, err := m.attachOrResumeCmd(s, sec)
		if err != nil {
			m.statusMsg = err.Error()
			return m, nil
		}
		return m.attach(s.ID, sec.Name, shellDir, cmd)
	}
	return m, nil
}

func (m Model) handleConfirmDeleteKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "tab", "shift+tab", "h", "l", "left", "right":
		m.pendingDelete.confirmSelected = !m.pendingDelete.confirmSelected
		return m, nil
	case "y", "Y":
		m.pendingDelete.confirmSelected = true
	case "esc", "n", "N", "q", "ctrl+c":
		m.pendingDelete.confirmSelected = false
	case "enter":
		// Enter accepts the selected button; Cancel is selected initially.
	default:
		return m, nil
	}

	dialog := m.pendingDelete
	m.mode = modeNormal
	m.pendingDelete = deleteDialog{}
	if dialog.confirmSelected {
		dialog.onConfirm(&m)
	}
	return m, nil
}

func (m *Model) closeSession(id string) {
	// A session may have exited while the dialog was open. Never close the
	// next session that moved into its position after a background refresh.
	if _, err := m.store.Load(id); err != nil {
		m.reloadSessions()
		if !os.IsNotExist(err) {
			m.statusMsg = err.Error()
		}
		return
	}
	if err := zmx.Kill(id); err != nil {
		m.statusMsg = err.Error()
		return
	}
	if err := m.store.Delete(id); err != nil {
		m.statusMsg = err.Error()
		return
	}
	m.reloadSessions()
}

func (m *Model) canRemoveSector(sec config.Sector) bool {
	if len(m.bySector[sec.Name]) > 0 {
		m.statusMsg = fmt.Sprintf("close active agents in %s first", sec.Name)
		return false
	}
	return true
}

func (m *Model) removeSector(sec config.Sector) {
	// Recheck the session store and registration in case another board changed the target.
	if err := m.reloadSessions(); err != nil || !m.canRemoveSector(sec) {
		return
	}
	cfg := m.cfg
	if m.cfgPath != "" {
		var err error
		cfg, err = config.LoadFrom(m.cfgPath)
		if err != nil {
			m.statusMsg = err.Error()
			return
		}
	}
	idx := slices.Index(cfg.Sectors, sec)
	if idx < 0 {
		m.cfg = cfg
		m.clampCursor()
		m.statusMsg = fmt.Sprintf("workspace %q was changed or removed", sec.Name)
		return
	}
	cfg.Sectors = slices.Delete(slices.Clone(cfg.Sectors), idx, idx+1)
	if m.cfgPath != "" {
		if err := config.Save(m.cfgPath, cfg); err != nil {
			m.statusMsg = err.Error()
			return
		}
	}
	m.cfg = cfg
	m.cardsFocused = false
	m.clampCursor()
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
		m.workspaceIdx = len(m.cfg.Sectors) - 1
		m.agentIdx = 0
		m.cardsFocused = false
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

func spawnAgentIndex(lastAgent, defaultAgent string) int {
	for _, candidate := range []string{lastAgent, defaultAgent} {
		norm := strings.ToLower(strings.TrimSpace(candidate))
		if idx := slices.Index(spawnAgents, norm); idx >= 0 {
			return idx
		}
	}
	return 0
}

func (m Model) handleSpawnKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	optionCount := len(spawnAgents) + 1
	var agent string
	switch msg.String() {
	case "tab", "l", "right":
		m.spawnIdx = (m.spawnIdx + 1) % optionCount
		return m, nil
	case "shift+tab", "h", "left":
		m.spawnIdx = (m.spawnIdx - 1 + optionCount) % optionCount
		return m, nil
	case "1":
		agent = spawnAgents[0]
	case "2":
		agent = spawnAgents[1]
	case "3":
		agent = spawnAgents[2]
	case "4", "esc", "q", "ctrl+c":
		m.mode = modeNormal
		m.spawnTarget = config.Sector{}
		return m, nil
	case "enter":
		if m.spawnIdx < 0 || m.spawnIdx >= len(spawnAgents) {
			m.mode = modeNormal
			m.spawnTarget = config.Sector{}
			return m, nil
		}
		agent = spawnAgents[m.spawnIdx]
	default:
		return m, nil
	}

	sec := m.spawnTarget
	m.mode = modeNormal
	m.spawnTarget = config.Sector{}
	if sec.Name == "" {
		return m, nil
	}
	m.lastAgent = agent
	id := state.NewID()
	agentCmd := m.cfg.AgentCommand(agent)
	setEnv, unsetEnv := m.cfg.ResolveAgentEnv(agent)
	cmd, err := zmx.Start(id, sec.Name, agent, agentCmd, sec.Path, setEnv, unsetEnv)
	if err != nil {
		m.statusMsg = err.Error()
		return m, nil
	}
	now := time.Now()
	sess := state.Session{
		ID:        id,
		Sector:    sec.Name,
		Agent:     agent,
		Title:     "",
		RawState:  state.StateIdle,
		Cwd:       sec.Path,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := m.store.Save(sess); err != nil {
		m.statusMsg = err.Error()
		return m, nil
	}
	m.reloadSessions()
	m.focusByID(id)
	return m.attach(id, sec.Name, sec.Path, cmd)
}

// An older view must not acknowledge a completion that arrived after it.
func (m Model) acknowledgeCompletion(viewed state.Session) error {
	if viewed.RawState != state.StateReady || viewed.SeenAfterComplete {
		return nil
	}
	_, err := m.store.Update(viewed.ID, func(s *state.Session) {
		if s.UpdatedAt.Equal(viewed.UpdatedAt) {
			s.MarkSeen()
		}
	})
	return err
}

type sessionExec struct {
	board      Model
	sessionID  string
	sectorName string
	shellDir   string
	nextCmd    *exec.Cmd

	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer
}

func (e *sessionExec) SetStdin(r io.Reader)  { e.stdin = r }
func (e *sessionExec) SetStdout(w io.Writer) { e.stdout = w }
func (e *sessionExec) SetStderr(w io.Writer) { e.stderr = w }

func (e *sessionExec) Run() error {
	for {
		cmd := e.nextCmd
		e.nextCmd = nil
		outcome, err := zmx.RunAttached(cmd, e.stdin, e.stdout, e.showMinimap)
		if err != nil {
			return err
		}
		if outcome == zmx.AttachDetached {
			return nil
		}
		if outcome == zmx.AttachOpenShell {
			shellCmd, err := buildShellCmd(e.sectorName, e.shellDir)
			if err != nil {
				return err
			}
			shellCmd.Stdin = e.stdin
			shellCmd.Stdout = e.stdout
			shellCmd.Stderr = e.stderr
			if err := shellCmd.Run(); err != nil {
				var exitErr *exec.ExitError
				if !errors.As(err, &exitErr) {
					return err
				}
			}
		}
		// A switch from the minimap already prepared the next attach command.
		if e.nextCmd != nil {
			continue
		}
		next, err := zmx.Attach(e.sessionID)
		if err != nil {
			if errors.Is(err, zmx.ErrSessionNotFound) {
				return nil
			}
			return err
		}
		e.nextCmd = next
	}
}

func (m Model) attachOrResumeCmd(s state.Session, sec config.Sector) (*exec.Cmd, string, error) {
	shellDir := s.Cwd
	if shellDir == "" {
		shellDir = sec.Path
	}
	cmd, err := zmx.Attach(s.ID)
	if err == nil {
		return cmd, shellDir, nil
	}
	if !errors.Is(err, zmx.ErrSessionNotFound) {
		return nil, shellDir, err
	}
	resumeCmd, ok := m.cfg.AgentResumeCommand(s.Agent, s.AgentSessionID)
	if !ok {
		return nil, shellDir, err
	}
	if _, statErr := os.Stat(shellDir); statErr != nil {
		return nil, shellDir, fmt.Errorf("workspace directory not found: %s", shellDir)
	}
	if !s.IsCleanIdle() {
		if _, updErr := m.store.Update(s.ID, func(cur *state.Session) {
			cur.SetIdle()
		}); updErr != nil && !os.IsNotExist(updErr) {
			return nil, shellDir, updErr
		}
	}
	setEnv, unsetEnv := m.cfg.ResolveAgentEnv(s.Agent)
	cmd, err = zmx.Start(s.ID, s.Sector, s.Agent, resumeCmd, shellDir, setEnv, unsetEnv)
	if err != nil {
		return nil, shellDir, err
	}
	return cmd, shellDir, nil
}

func (m Model) attach(id, sectorName, shellDir string, cmd *exec.Cmd) (tea.Model, tea.Cmd) {
	session := &sessionExec{
		board:      m,
		sessionID:  id,
		sectorName: sectorName,
		shellDir:   shellDir,
		nextCmd:    cmd,
	}
	return m, tea.Exec(session, func(err error) tea.Msg {
		return AttachDoneMsg{SessionID: session.sessionID, Err: err}
	})
}

func (m *Model) markFocusedSeen() {
	s, ok := m.focusedSession()
	if !m.cardsFocused || !ok {
		return
	}
	if s.RawState != state.StateReady || s.SeenAfterComplete {
		return
	}
	if err := m.acknowledgeCompletion(s); err != nil && !os.IsNotExist(err) {
		m.statusMsg = err.Error()
	}
	m.reloadSessions()
}

func buildShellCmd(sectorName, dir string) (*exec.Cmd, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return nil, fmt.Errorf("workspace not found: %s", dir)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("not a directory: %s", dir)
	}
	shell := strings.TrimSpace(os.Getenv("SHELL"))
	if shell == "" {
		shell = "/bin/sh"
	}
	shellPath, err := exec.LookPath(shell)
	if err != nil {
		return nil, fmt.Errorf("shell not found: %s", shell)
	}
	const wrapper = `printf '\033[2m[atc: %s] exit or Ctrl-D to return\033[0m\n' "$2"
exec "$1"`
	cmd := exec.Command("/bin/sh", "-c", wrapper, "atc", shellPath, sectorName)
	cmd.Dir = dir
	env := slices.DeleteFunc(os.Environ(), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		return key == "ATC_SECTOR" || key == "ATC_SESSION_ID" || key == "ATC_AGENT"
	})
	cmd.Env = append(env, "ATC_SECTOR="+sectorName)
	return cmd, nil
}

func (m Model) openShell() (tea.Model, tea.Cmd) {
	if len(m.cfg.Sectors) == 0 {
		m.statusMsg = "no sectors — press N to add one"
		return m, nil
	}
	sec := m.cfg.Sectors[m.workspaceIdx]
	cmd, err := buildShellCmd(sec.Name, sec.Path)
	if err != nil {
		m.statusMsg = err.Error()
		return m, nil
	}
	return m, tea.ExecProcess(cmd, func(err error) tea.Msg {
		return ShellDoneMsg{Err: err}
	})
}

// isCtrlSlashUnknownCSI matches Bubble Tea's unknownCSISequenceMsg formatted as
// "?CSI[b0 b1 ...]?" when a terminal sends Kitty CSI u or xterm modifyOtherKeys
// sequences for Ctrl+/ on the board.
func isCtrlSlashUnknownCSI(msg tea.Msg) bool {
	s, ok := msg.(fmt.Stringer)
	if !ok {
		return false
	}
	raw := s.String()
	if !strings.HasPrefix(raw, "?CSI[") || !strings.HasSuffix(raw, "]?") {
		return false
	}
	fields := strings.Fields(raw[len("?CSI[") : len(raw)-len("]?")])
	if len(fields) < 2 || len(fields) > 32 {
		return false
	}
	buf := make([]byte, len(fields))
	for i, f := range fields {
		v, err := strconv.Atoi(f)
		if err != nil || v < 0 || v > 255 {
			return false
		}
		buf[i] = byte(v)
	}
	final := buf[len(buf)-1]
	body := string(buf[:len(buf)-1])
	switch final {
	case 'u':
		parts := strings.Split(body, ";")
		if len(parts) < 2 {
			return false
		}
		keyCode, _, _ := strings.Cut(parts[0], ":")
		if keyCode != "47" {
			return false
		}
		modStr, eventStr, _ := strings.Cut(parts[1], ":")
		if eventStr != "" && eventStr != "1" {
			return false
		}
		modNum, err := strconv.Atoi(modStr)
		return err == nil && modNum >= 1 && ((modNum-1)&^(64|128)) == 4
	case '~':
		parts := strings.Split(body, ";")
		if len(parts) != 3 || parts[0] != "27" || parts[2] != "47" {
			return false
		}
		modNum, err := strconv.Atoi(parts[1])
		return err == nil && modNum >= 1 && ((modNum-1)&^(64|128)) == 4
	default:
		return false
	}
}

func (m *Model) reconcileSessions() {
	if len(m.sessions) == 0 {
		return
	}
	sessions, err := zmx.List()
	if err != nil {
		return
	}

	// zmx is authoritative for live PTYs; hooks drive agent state.
	// Resumable sessions whose zmx daemon disappeared (e.g. after reboot)
	// stay on the board degraded to idle and resume lazily on attach.
	changed := false
	for _, s := range m.sessions {
		// Another board can observe the record just before zmx starts.
		if _, exists := sessions[s.ID]; exists || time.Since(s.CreatedAt) <= 5*time.Second {
			continue
		}
		if _, resumable := m.cfg.AgentResumeCommand(s.Agent, s.AgentSessionID); resumable {
			if !s.IsCleanIdle() {
				if _, err := m.store.Update(s.ID, func(cur *state.Session) {
					cur.SetIdle()
				}); err != nil && !os.IsNotExist(err) {
					m.statusMsg = err.Error()
					continue
				}
				changed = true
			}
			continue
		}
		if err := m.store.Delete(s.ID); err != nil {
			m.statusMsg = err.Error()
			continue
		}
		changed = true
	}
	if changed {
		m.reloadSessions()
	}
}

// ---------------- Rendering (V3 OpenCode Warm Borderless) ----------------

func (m Model) contentWidth() int {
	if m.width <= 0 {
		return 116
	}
	if m.width < 8 {
		return m.width
	}
	return m.width - 4
}

func (m Model) View() string {
	w, h := m.contentWidth(), m.height
	if h <= 0 {
		h = 34
	}
	bodyH := max(1, h-6)
	sep := lipgloss.NewStyle().Foreground(colHairActive).Background(colCanvas).Render(strings.Repeat("─", w))
	var body string
	switch m.mode {
	case modeConfirmDelete:
		body = lipgloss.Place(w, bodyH, lipgloss.Center, lipgloss.Center, m.renderDeleteDialog(w),
			lipgloss.WithWhitespaceBackground(colCanvas))
	case modeSpawn:
		body = lipgloss.Place(w, bodyH, lipgloss.Center, lipgloss.Center, m.renderSpawnDialog(w),
			lipgloss.WithWhitespaceBackground(colCanvas))
	default:
		body = m.renderBoard(w, bodyH, sep)
	}

	canvas := lipgloss.NewStyle().Background(colCanvas)
	body = canvas.Width(w).Height(bodyH).MaxWidth(w).MaxHeight(bodyH).Render(body)
	content := strings.Join([]string{m.renderTopBar(w), sep, body, sep, m.renderBottomBar(w)}, "\n")
	pad := 2
	if m.width > 0 && m.width < 8 {
		pad = 0
	}
	return canvas.Padding(1, pad).MaxWidth(w + 2*pad).MaxHeight(h).Render(content)
}

func countLabel(n int, noun string) string {
	if n != 1 {
		noun += "s"
	}
	return fmt.Sprintf("%d %s", n, noun)
}

func (m Model) renderTopBar(w int) string {
	base := lipgloss.NewStyle().Background(colCanvas)
	title := base.Foreground(colTitleHi).Bold(true).Render("ATC")
	counts := base.Foreground(colTitleNorm).Render("  " + countLabel(len(m.cfg.Sectors), "workspace") + " · " + countLabel(len(m.sessions), "agent"))
	if lipgloss.Width(title+counts) <= w {
		title += counts
	}
	return base.Width(w).MaxWidth(w).Render(title)
}

func (m Model) renderTask(s state.Session, width int, focused bool) string {
	status := s.EffectiveState()
	tints := idleTints
	barChar := "│"
	barColor := colIdleBar
	var titleColor lipgloss.TerminalColor = cardColor(colTitleNorm, "252", "7")
	var metaColor lipgloss.TerminalColor = cardColor("#948A83", "251", "7")
	subText := "– " + s.Agent

	switch status {
	case state.StateWorking:
		tints = workTints
		barColor = colWorkBar
		subText = spinnerFrames[m.spinIdx] + " " + s.Agent
	case state.StateReady:
		barChar = "▌"
		barColor = colReadyBar
		titleColor = colTitleHi
		metaColor = cardColor(colReadyMeta, "157", "10")
		tints = readyTints
		subText = fmt.Sprintf("✓ %s · ready", s.Agent)
		if s.LastReply != "" {
			subText += " · " + s.LastReply
		}
	case state.StateAsk:
		barColor = colAskBar
		tints = askTints
		subText = fmt.Sprintf("! %s · ask", s.Agent)
		if s.Reason != "" && s.Reason != "confirm" {
			subText += " · " + s.Reason
		}
	case state.StatePerm:
		barColor = colPermBar
		tints = permTints
		reason := s.Reason
		if reason == "" {
			reason = "permission"
		}
		subText = fmt.Sprintf("? %s · %s", s.Agent, reason)
	case state.StateErr:
		barColor = colErrBar
		tints = errTints
		reason := s.Reason
		if reason == "" {
			reason = "error"
		}
		subText = fmt.Sprintf("× %s · %s", s.Agent, reason)
	default: // idle
		if s.LastReply != "" {
			subText += " · " + s.LastReply
		}
	}

	bg := tints.normal
	var railColor lipgloss.TerminalColor = barColor
	if focused {
		bg = tints.focused
		barChar = "█"
		titleColor = colTitleFocus
		// The brighter 256-color backgrounds need a light cursor as well as light text.
		railColor = cardColor(barColor, "255", "15")
		metaColor = railColor
		if status == state.StateIdle {
			railColor = cardColor(colFocusRunBar, "255", "15")
			metaColor = cardColor(colFocusMeta, "255", "15")
		}
	}

	title := strings.TrimSpace(s.Title)

	cueW := 0
	if focused {
		cueW = 3
	}

	contentW := width - 4 // 1 bar + 3 left prefix ("   " or " ▸ ")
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

	barSeg := lipgloss.NewStyle().Foreground(railColor).Background(bg).Render(barChar)
	pad1Seg := lipgloss.NewStyle().Background(bg).Render("   ")
	if focused {
		pad1Seg = lipgloss.NewStyle().Background(bg).Render(" ") +
			lipgloss.NewStyle().Foreground(railColor).Bold(true).Background(bg).Render("▸") +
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
		cueRendered = lipgloss.NewStyle().Foreground(railColor).Bold(true).Background(bg).Render(" > ")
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

func (m Model) renderDeleteDialog(innerW int) string {
	contentW := max(1, innerW-8) // Border and horizontal padding.
	if contentW > 44 {
		contentW = 44
	}
	base := lipgloss.NewStyle().Foreground(colTitleNorm).Background(colCanvas)
	row := base.Width(contentW).Align(lipgloss.Center)
	dialog := m.pendingDelete
	heading := row.Foreground(colTitleHi).Bold(true).Render(dialog.heading)
	details := truncateWidth(mapText(dialog.detail), contentW)
	if name := strings.TrimSpace(mapText(dialog.name)); name != "" {
		details = truncateWidth(name, contentW) + "\n" + details
	}
	details = row.Foreground(colDim).Render(details)
	warning := row.Render(dialog.message)
	button := func(label string, selected bool, color lipgloss.Color) string {
		style := base.Width(12).Align(lipgloss.Center).Foreground(colDim)
		if selected {
			style = style.Foreground(color).Bold(true)
		}
		return style.Render("[ " + label + " ]")
	}
	buttons := row.Render(button("Cancel", !dialog.confirmSelected, colTitleHi) + base.Render("    ") +
		button(dialog.action, dialog.confirmSelected, colErrBar))
	blank := row.Render("")
	content := lipgloss.JoinVertical(lipgloss.Left, heading, details, blank, warning, blank, buttons)
	return base.Width(contentW+6).Padding(1, 3).
		Border(lipgloss.RoundedBorder()).BorderForeground(colHairActive).BorderBackground(colCanvas).
		Render(content)
}

func (m Model) renderSpawnDialog(innerW int) string {
	contentW := max(1, innerW-8) // Border and horizontal padding.
	if contentW > 58 {
		contentW = 58
	}
	base := lipgloss.NewStyle().Foreground(colTitleNorm).Background(colCanvas)
	row := base.Width(contentW).Align(lipgloss.Center)
	heading := row.Foreground(colTitleHi).Bold(true).Render("New agent")
	details := row.Foreground(colDim).Render(truncateWidth("workspace · "+m.spawnTarget.Name, contentW))

	agentButton := func(num int, agent string, selected bool) string {
		glyph, iconCol := agentIcon(agent)
		if !selected {
			return base.Foreground(colDim).Render(fmt.Sprintf("[ %d %s %s ]", num, glyph, agent))
		}
		hi := base.Foreground(colTitleFocus).Bold(true)
		return hi.Render(fmt.Sprintf("[ %d ", num)) +
			base.Foreground(iconCol).Bold(true).Render(glyph) +
			hi.Render(" "+agent+" ]")
	}
	cancelButton := func(selected bool) string {
		style := base.Foreground(colDim)
		if selected {
			style = style.Foreground(colTitleHi).Bold(true)
		}
		return style.Render("[ 4 Cancel ]")
	}

	b1 := agentButton(1, spawnAgents[0], m.spawnIdx == 0)
	b2 := agentButton(2, spawnAgents[1], m.spawnIdx == 1)
	b3 := agentButton(3, spawnAgents[2], m.spawnIdx == 2)
	b4 := cancelButton(m.spawnIdx == 3)
	gap := base.Render("  ")

	singleRow := b1 + gap + b2 + gap + b3 + gap + b4
	var buttons string
	switch {
	case lipgloss.Width(singleRow) <= contentW:
		buttons = row.Render(singleRow)
	case lipgloss.Width(b1+gap+b2) <= contentW:
		buttons = lipgloss.JoinVertical(lipgloss.Left,
			row.Render(b1+gap+b2),
			row.Render(b3+gap+b4),
		)
	default:
		buttons = lipgloss.JoinVertical(lipgloss.Left,
			row.Render(b1),
			row.Render(b2),
			row.Render(b3),
			row.Render(b4),
		)
	}

	blank := row.Render("")
	content := lipgloss.JoinVertical(lipgloss.Left, heading, details, blank, buttons)
	return base.Width(contentW+6).Padding(1, 3).
		Border(lipgloss.RoundedBorder()).BorderForeground(colHairActive).BorderBackground(colCanvas).
		Render(content)
}

func (m Model) renderBottomBar(innerW int) string {
	if m.mode == modeConfirmDelete {
		prompt := "Tab/h/l select · Enter accept · y confirm · Esc/n cancel"
		return lipgloss.NewStyle().Foreground(colDim).Background(colCanvas).
			Width(innerW).Align(lipgloss.Center).Render(prompt)
	}
	if m.mode == modeSpawn {
		prompt := "Tab/h/l select · Enter accept · 1-4 choose · Esc cancel"
		return lipgloss.NewStyle().Foreground(colDim).Background(colCanvas).
			Width(innerW).Align(lipgloss.Center).Render(truncateWidth(prompt, innerW))
	}
	if m.mode == modeAddSector {
		prompt := lipgloss.NewStyle().Foreground(colTitleHi).Background(colCanvas).Render("add sector path (or name:path): ") +
			lipgloss.NewStyle().Foreground(colAskBar).Background(colCanvas).Render(m.sectorInput+"█") +
			lipgloss.NewStyle().Background(colCanvas).Render("   ") +
			renderHint("enter", "save") +
			renderHint("esc", "cancel")
		return lipgloss.NewStyle().Background(colCanvas).Width(innerW).Render(prompt)
	}

	if m.statusMsg != "" {
		return lipgloss.NewStyle().Foreground(colErrBar).Background(colCanvas).Render(truncateWidth(m.statusMsg, innerW))
	}
	if m.updates.err != nil {
		message := fmt.Sprintf("Session updates interrupted · retrying · %v", m.updates.err)
		return lipgloss.NewStyle().Foreground(colErrBar).Background(colCanvas).Render(truncateWidth(message, innerW))
	}
	hints := renderHint("hjkl", "workspace") + renderHint("Enter", "cards") + renderHint("Tab", "next")
	if m.cardsFocused {
		hints = renderHint("↑↓", "agent") + renderHint("←→", "workspace") + renderHint(`Ctrl+\`, "map") + renderHint("Enter", "attach")
		if s, ok := m.focusedSession(); ok && s.RawState == state.StateReady && !s.SeenAfterComplete {
			hints += renderHint("Space", "seen")
		}
		hints += renderHint("d", "close")
	}
	hints += renderHint("n", "new") + renderHint("Ctrl+/", "shell") + renderHint("N", "add") + renderHint("D", "remove") + renderHint("q", "quit")
	return lipgloss.NewStyle().MaxWidth(innerW).Render(hints)
}

func renderHint(key, label string) string {
	return lipgloss.NewStyle().Foreground(colTitleHi).Background(colCanvas).Render(key) +
		lipgloss.NewStyle().Background(colCanvas).Render(" ") +
		lipgloss.NewStyle().Foreground(colTitleNorm).Background(colCanvas).Render(label) +
		lipgloss.NewStyle().Background(colCanvas).Render("  ")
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
