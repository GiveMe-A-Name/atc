package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/qixuan/atc/internal/state"
)

const (
	mapGap             = 2
	cursorW            = 2 // "▸ " or its blank placeholder
	markerGap          = 2
	emptyWorkspaceHint = "empty · press n"
)

type workspaceCell struct {
	lines      []string
	blankLine  string
	cursorLine int
}

func mapColumns(width int) int {
	return max(1, (width+mapGap)/24)
}

func (m Model) renderBoard(width, height int, rule string) string {
	base := lipgloss.NewStyle().Background(colCanvas)
	if len(m.cfg.Sectors) == 0 {
		return base.Foreground(colTitleNorm).Render("No workspaces configured · press N to add one")
	}

	tasks := m.sectorTasks(m.workspaceIdx)
	if height == 1 && len(tasks) > 0 {
		return strings.Join(m.renderCards(tasks, width, height, 4), "\n")
	}
	name := mapText(m.cfg.Sectors[m.workspaceIdx].Name)
	count := countLabel(len(tasks), "agent")
	header := strings.Split(ansi.Hardwrap(name, width, true), "\n")
	for i, line := range header {
		header[i] = base.Foreground(colAskBar).Bold(true).Render(line)
	}
	last := len(header) - 1
	countStyle := base.Foreground(colTitleNorm)
	if lipgloss.Width(header[last])+2+len(count) <= width {
		header[last] += countStyle.Render("  " + count)
	} else if len(count) <= width {
		header = append(header, countStyle.Render(count))
	}
	cardRows, minCardRows := 2, 1 // Keep at least the selected card's title visible.
	if len(tasks) == 0 {
		cardRows = lipgloss.Height(base.Width(width).Render(emptyWorkspaceHint))
		minCardRows = cardRows
	}
	header = header[:min(len(header), max(1, height-minCardRows))]
	var lines []string
	if room := height - len(header) - cardRows - 1; room > 0 {
		lines = append(m.renderMinimap(width, room), rule)
	}
	lines = append(lines, header...)
	return strings.Join(append(lines, m.renderCards(tasks, width, height-len(lines), 4+len(lines))...), "\n")
}

func (m Model) renderMinimap(width, height int) []string {
	cols := mapColumns(width)
	baseWidth := (width - (cols-1)*mapGap) / cols
	markerWidth := baseWidth - baseWidth*3/5
	canvas := lipgloss.NewStyle().Background(colCanvas)
	divider := canvas.Foreground(colDim).Width(mapGap).Align(lipgloss.Right).Render("│")
	var lines []string
	activeLine := 0
	for i := 0; i < len(m.cfg.Sectors); {
		var cells []workspaceCell
		rowHeight := 0
		remaining := width
		for ; i < len(m.cfg.Sectors); i++ {
			name := mapText(m.cfg.Sectors[i].Name)
			markerCol := max(baseWidth-markerWidth, cursorW+lipgloss.Width(name)+markerGap)
			cellWidth := min(width, markerCol+markerWidth)
			if cellWidth > remaining {
				break
			}
			cell := m.renderWorkspace(i, name, cellWidth, markerCol)
			if i == m.workspaceIdx {
				activeLine = len(lines) + cell.cursorLine
			}
			cells = append(cells, cell)
			rowHeight = max(rowHeight, len(cell.lines))
			remaining -= cellWidth + mapGap
		}
		parts := make([]string, len(cells))
		for line := range rowHeight {
			for col, cell := range cells {
				parts[col] = cell.blankLine
				if line < len(cell.lines) {
					parts[col] = cell.lines[line]
				}
			}
			lines = append(lines, strings.Join(parts, divider))
		}
	}
	// If the map exceeds the physical terminal, follow the cursor through its rows.
	start := max(0, activeLine-height+1)
	return lines[start:min(start+height, len(lines))]
}

func (m Model) renderWorkspace(index int, name string, width, markerCol int) workspaceCell {
	bg, fg := colCanvas, colTitleNorm
	selected := index == m.workspaceIdx
	prefix := "  "
	if selected {
		prefix = "▸ "
		bg, fg = lipgloss.Color("#004440"), lipgloss.Color("#D3FFF2")
	}
	base := lipgloss.NewStyle().Background(bg)
	label := ansi.Hardwrap(prefix+name, width, true)
	lines := strings.Split(base.Foreground(fg).Bold(selected).Render(label), "\n")
	tasks := m.sectorTasks(index)
	firstMarkerLine := 0
	if len(tasks) > 0 {
		if markerCol >= width {
			// The name uses the whole row. Start the markers below it.
			markerCol = min(cursorW, width-1)
			firstMarkerLine = len(lines)
			lines = append(lines, base.Render(strings.Repeat(" ", markerCol)))
		} else {
			lines[0] += base.Render(strings.Repeat(" ", markerCol-lipgloss.Width(lines[0])))
		}
	}
	perLine := max(1, (width-markerCol+1)/2)
	for i, task := range tasks {
		if i > 0 && i%perLine == 0 {
			lines = append(lines, base.Render(strings.Repeat(" ", markerCol)))
		}
		line := len(lines) - 1
		if i%perLine > 0 {
			lines[line] += base.Render(" ")
		}
		symbol, style := m.mapMarker(task, base)
		lines[line] += style.Render(symbol)
	}
	cursorLine := 0
	if selected {
		cursorLine = firstMarkerLine + m.agentIdx/perLine
	}
	cellStyle := base.Width(width).MaxWidth(width)
	return workspaceCell{
		lines:      strings.Split(cellStyle.Render(strings.Join(lines, "\n")), "\n"),
		blankLine:  cellStyle.Render(""),
		cursorLine: cursorLine,
	}
}

func (m Model) mapMarker(task state.Session, style lipgloss.Style) (string, lipgloss.Style) {
	switch task.EffectiveState() {
	case state.StateWorking:
		return spinnerFrames[m.spinIdx], style.Foreground(colWorkBar)
	case state.StateReady:
		return "✓", style.Foreground(lipgloss.Color("#A0F5AE")).Background(lipgloss.Color("#20392B")).Bold(true)
	case state.StateAsk:
		return "!", style.Foreground(colAskBar).Bold(true)
	case state.StatePerm:
		return "?", style.Foreground(colPermBar).Bold(true)
	case state.StateErr:
		return "×", style.Foreground(colErrBar).Bold(true)
	default:
		return "–", style.Foreground(colTitleNorm)
	}
}

func (m Model) renderCards(tasks []state.Session, width, height, firstRow int) []string {
	base := lipgloss.NewStyle().Background(colCanvas).Foreground(colTitleNorm)
	if len(tasks) == 0 {
		return []string{base.Render(emptyWorkspaceHint)}
	}

	// A card has two content lines and a gap before the next card.
	start, end := 0, len(tasks)
	if 3*len(tasks)-1 > height {
		page := max(1, height/3) // one indicator at the top or bottom of the list
		switch {
		case m.agentIdx < page:
			end = page
		case m.agentIdx >= len(tasks)-page:
			start = len(tasks) - page
		default:
			count := max(1, (height-1)/3) // two indicators between the first and last pages
			end = m.agentIdx + 1
			start = end - count
		}
	}
	spare := height - (3*(end-start) - 1)
	var lines []string
	if start > 0 && spare > 0 {
		lines = append(lines, base.Render(fmt.Sprintf("↑ +%d", start)))
		spare--
	}
	for i := start; i < end; i++ {
		if i > start {
			lines = append(lines, "")
		}
		title, detail, _ := strings.Cut(m.renderTask(tasks[i], width, i == m.agentIdx, firstRow+len(lines)), "\n")
		lines = append(lines, title, detail)
	}
	if end < len(tasks) && spare > 0 {
		lines = append(lines, base.Render(fmt.Sprintf("↓ +%d", len(tasks)-end)))
	}
	return lines
}
