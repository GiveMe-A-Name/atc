package tui

import (
	"cmp"

	"os"
	"path/filepath"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/junegunn/fzf/src/algo"
	"github.com/junegunn/fzf/src/util"

	"github.com/qixuan/atc/internal/config"
)

type folderMatch struct {
	path       string // relative to the search root
	score      int
	registered bool
}

type workspacePicker struct {
	scan        *directoryScan
	home, query string
	paths       []string
	matches     []folderMatch
	registered  map[string]bool
	cursor      int
	navigated   bool
	scanning    bool
	notice      string
	pathValid   bool
	slab        *util.Slab
}

func init() { algo.Init("path") }

func (m Model) openWorkspacePicker() (tea.Model, tea.Cmd) {
	home, err := os.UserHomeDir()
	p := &workspacePicker{home: home, registered: make(map[string]bool), slab: util.MakeSlab(100*1024, 2048)}
	for _, sec := range m.cfg.Sectors {
		if rel, e := filepath.Rel(home, sec.Path); e == nil {
			p.registered[rel] = true
		}
	}
	m.picker = p
	m.mode = modeAddSector
	if err != nil {
		p.notice = err.Error()
		return m, nil
	}
	scan := &directoryScan{home: home, queue: []scanDirectory{{}}}
	p.scan, p.scanning = scan, true
	return m, func() tea.Msg { return scan.next() }
}

func (m Model) receiveDirectories(batch directoryBatch) (tea.Model, tea.Cmd) {
	p := m.picker
	if p == nil || p.scan != batch.scan {
		return m, nil
	}
	p.paths = append(p.paths, batch.paths...)
	if _, _, direct := p.directPath(); !direct {
		p.addMatches(batch.paths)
	}
	p.scanning = !batch.done
	if batch.err != nil {
		p.notice = batch.err.Error()
	}
	if batch.done {
		return m, nil
	}
	return m, func() tea.Msg { return batch.scan.next() }
}

func (p *workspacePicker) directPath() (alias, path string, direct bool) {
	raw := p.query
	if filepath.IsAbs(raw) || raw == "~" || strings.HasPrefix(raw, "~/") || strings.HasPrefix(raw, "./") || strings.HasPrefix(raw, "../") {
		return "", raw, true
	}
	// Preserve the original TUI's explicit alias:path input.
	if alias, path, ok := strings.Cut(raw, ":"); ok && alias != "" && path != "" {
		return strings.TrimSpace(alias), strings.TrimSpace(path), true
	}
	return "", "", false
}

func compareFolders(a, b folderMatch) int {
	if a.registered != b.registered {
		if a.registered {
			return 1
		}
		return -1
	}
	if n := cmp.Compare(b.score, a.score); n != 0 {
		return n
	}
	if n := cmp.Compare(len(a.path), len(b.path)); n != 0 {
		return n
	}
	return strings.Compare(a.path, b.path)
}

func (p *workspacePicker) addMatches(paths []string) {
	if len(paths) == 0 {
		return
	}
	selected := ""
	if p.navigated && p.cursor < len(p.matches) {
		selected = p.matches[p.cursor].path
	}
	before := len(p.matches)
	pattern := []rune(strings.ToLower(p.query))
	for _, path := range paths {
		score := 0
		if len(pattern) > 0 {
			chars := util.ToChars([]byte(path))
			match, _ := algo.FuzzyMatchV2(false, false, true, &chars, pattern, false, p.slab)
			if match.Start < 0 {
				continue
			}
			score = match.Score
		}
		p.matches = append(p.matches, folderMatch{path: path, score: score, registered: p.registered[path]})
	}
	if before == len(p.matches) {
		return
	}
	slices.SortFunc(p.matches, compareFolders)
	if selected != "" {
		p.cursor = slices.IndexFunc(p.matches, func(m folderMatch) bool { return m.path == selected })
	}
}

type pathChecked struct {
	picker *workspacePicker
	query  string
	err    error
}

func (p *workspacePicker) edit(query string) tea.Cmd {
	p.query, p.notice, p.pathValid = query, "", false
	p.cursor, p.navigated = 0, false
	p.matches = p.matches[:0]
	if _, path, direct := p.directPath(); direct {
		return func() tea.Msg {
			_, err := config.ResolveWorkspaceDir(path)
			return pathChecked{p, query, err}
		}
	}
	p.addMatches(p.paths)
	return nil
}

func (m Model) handleAddSectorKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	p := m.picker
	switch msg.Type {
	case tea.KeyEsc, tea.KeyCtrlC:
		m.picker = nil
		m.mode = modeNormal
	case tea.KeyUp, tea.KeyDown:
		if len(p.matches) > 0 {
			if msg.Type == tea.KeyDown {
				p.cursor = min(p.cursor+1, len(p.matches)-1)
			} else {
				p.cursor = max(0, p.cursor-1)
			}
			p.notice = ""
			p.navigated = true
		}
	case tea.KeyCtrlU:
		return m, p.edit("")
	case tea.KeyBackspace:
		chars := []rune(p.query)
		if len(chars) > 0 {
			return m, p.edit(string(chars[:len(chars)-1]))
		}
	case tea.KeyRunes:
		return m, p.edit(p.query + string(msg.Runes))
	case tea.KeySpace:
		return m, p.edit(p.query + " ")
	case tea.KeyEnter:
		alias, path, direct := p.directPath()
		if !direct {
			if len(p.matches) == 0 {
				return m, nil
			}
			selected := p.matches[p.cursor]
			if selected.registered {
				p.notice = "Already added"
				return m, nil
			}
			path = filepath.Join(p.home, selected.path)
		}
		cfgPath := m.cfgPath
		if cfgPath == "" {
			cfgPath = config.ConfigPath()
		}
		cfg, _, err := config.AddSector(cfgPath, path, alias)
		if err != nil {
			p.notice = err.Error()
			return m, nil
		}
		m.cfg = cfg
		m.picker = nil
		m.mode = modeNormal
		m.selectWorkspace(len(cfg.Sectors) - 1)
	}
	return m, nil
}
