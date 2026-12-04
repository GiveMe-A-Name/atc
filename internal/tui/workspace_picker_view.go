package tui

import (
	"slices"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/junegunn/fzf/src/algo"
	"github.com/junegunn/fzf/src/util"
)

func (p *workspacePicker) overlay(board string, w, h int) string {
	panel := p.panel(w, h)
	rows := strings.Split(panel, "\n")
	width := lipgloss.Width(panel)
	left := max(0, (w-width)/2)
	top := min(h/5, max(0, h-len(rows)))
	lines := strings.Split(board, "\n")
	dim := lipgloss.NewStyle().Foreground(colDim).Background(colCanvas)
	for i, line := range lines {
		plain := ansi.Strip(line)
		n := i - top
		if n < 0 || n >= len(rows) {
			lines[i] = dim.Render(plain)
			continue
		}
		prefix := ansi.Cut(plain, 0, left)
		suffix := ansi.Cut(plain, left+width, w)
		lines[i] = dim.Width(left).Render(prefix) + rows[n] + dim.Render(suffix)
	}
	return strings.Join(lines, "\n")
}

func (p *workspacePicker) panel(w, h int) string {
	width := min(64, w)
	base := lipgloss.NewStyle().Background(lipgloss.Color("#1B1817")).Foreground(colTitleNorm)
	frame := base
	if width >= 20 && h >= 7 {
		frame = frame.Border(lipgloss.RoundedBorder()).BorderForeground(colDim).BorderBackground(colCanvas).Padding(0, 2)
	}
	contentW := max(1, width-frame.GetHorizontalFrameSize())
	room := max(1, h-frame.GetVerticalFrameSize())
	spacious := room >= 11
	fg := base.Foreground(colTitleHi)
	row := func(s string) string { return base.Width(contentW).MaxWidth(contentW).MaxHeight(1).Render(s) }
	_, _, direct := p.directPath()
	var rows []string
	if room >= 4 {
		title := "Add workspace"
		mode := "Search in ~/"
		if direct {
			mode = "Direct path"
		}
		header := fg.Bold(true).Render(title)
		if gap := contentW - len(title) - len(mode); gap >= 2 {
			header += base.Render(strings.Repeat(" ", gap) + mode)
		}
		rows = append(rows, row(header))
		if spacious {
			rows = append(rows, row(""))
		}
	}
	query := mapText(p.query)
	input := fg.Background(lipgloss.Color("#282421"))
	if query == "" && contentW >= 36 {
		query = input.Foreground(colAskBar).Render("▏") + input.Foreground(colTitleNorm).Render("Search folders or paste a path")
	} else {
		query = input.Render(fitPath(query, max(1, contentW-3))) + input.Foreground(colAskBar).Render("▏")
	}
	rows = append(rows, input.Width(contentW).MaxWidth(contentW).MaxHeight(1).Render("› "+query))
	if spacious {
		rows = append(rows, row(""))
	}
	help := "↑↓ select   Enter add   Esc cancel"
	if direct {
		help = "Enter add   Esc cancel"
	}
	if len(help) > contentW {
		help = "↑↓  Enter  Esc"
	}
	reserve := 1
	if spacious {
		reserve++
	}
	capacity := max(1, min(5, room-len(rows)-reserve))
	switch {
	case p.notice != "":
		rows = append(rows, row(base.Foreground(colAskBar).Render(mapText(p.notice))))
	case direct:
		status := "Checking folder…"
		if p.pathValid {
			status = "✓ Folder exists"
		}
		rows = append(rows, row(status))
	case len(p.matches) == 0:
		status := "No matching folders"
		if p.scanning {
			status = "Searching…"
		}
		rows = append(rows, row(status))
	default:
		first := max(0, p.cursor-capacity+1)
		for i := first; i < min(len(p.matches), first+capacity); i++ {
			rows = append(rows, p.matchRow(p.matches[i], i == p.cursor, base, contentW))
		}
	}
	if spacious {
		rows = append(rows, row(""))
	}
	if len(rows) < room {
		rows = append(rows, row(help))
	}
	return frame.MaxWidth(width).MaxHeight(h).Render(strings.Join(rows, "\n"))
}

func fitPath(path string, width int) string {
	if n := ansi.StringWidth(path); n > width {
		return "…" + ansi.Cut(path, n-width+1, n)
	}
	return path
}

func (p *workspacePicker) matchRow(m folderMatch, selected bool, base lipgloss.Style, w int) string {
	prefix := "  "
	if selected {
		base = base.Background(colFocusIdleBg).Foreground(colTitleFocus)
		prefix = "▸ "
	}
	label := ""
	if m.registered {
		label = "  Already added"
	}
	if len(label)+6 > w && label != "" {
		label = "  ✓"
	}
	path := base.Render("~/") + p.highlight(m.path, base)
	path = fitPath(path, max(1, w-2-len([]rune(label))))
	left := base.Foreground(colAskBar).Render(prefix) + path
	gap := max(0, w-lipgloss.Width(left)-len([]rune(label)))
	return base.Width(w).MaxWidth(w).MaxHeight(1).Render(left + base.Render(strings.Repeat(" ", gap)+label))
}

func (p *workspacePicker) highlight(path string, base lipgloss.Style) string {
	display := mapText(path)
	if p.query == "" {
		return base.Render(display)
	}
	chars := util.ToChars([]byte(path))
	_, positions := algo.FuzzyMatchV2(false, false, true, &chars, []rune(strings.ToLower(p.query)), true, p.slab)
	if positions == nil {
		return base.Render(display)
	}
	slices.Sort(*positions)
	runes := []rune(display)
	hi := base.Foreground(colAskBar).Bold(true)
	var b strings.Builder
	last := 0
	for _, i := range *positions {
		b.WriteString(base.Render(string(runes[last:i])))
		b.WriteString(hi.Render(string(runes[i])))
		last = i + 1
	}
	b.WriteString(base.Render(string(runes[last:])))
	return b.String()
}
