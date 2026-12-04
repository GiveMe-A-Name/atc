package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/qixuan/atc/internal/state"
)

const mapGap = 2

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
		return strings.Join(m.renderCards(tasks, width, height), "\n")
	}
	name := m.cfg.Sectors[m.workspaceIdx].Name
	count := "  " + countLabel(len(tasks), "agent")
	header := base.Foreground(colAskBar).Bold(true).Render(truncateWidth(name, width-len(count))) +
		base.Foreground(colTitleNorm).Render(count)
	if height < 5 {
		return strings.Join(append([]string{header}, m.renderCards(tasks, width, height-1)...), "\n")
	}
	// Give the map as many rows as it needs while keeping room for a full card.
	mapLines := m.renderMinimap(width, height-4)
	cardHeight := height - len(mapLines) - 2
	lines := append(mapLines, rule, header)
	return strings.Join(append(lines, m.renderCards(tasks, width, cardHeight)...), "\n")
}

func (m Model) renderMinimap(width, height int) []string {
	cols := mapColumns(width)
	cellWidth := (width - (cols-1)*mapGap) / cols
	canvas := lipgloss.NewStyle().Background(colCanvas)
	divider := canvas.Foreground(colDim).Width(mapGap).Align(lipgloss.Right).Render("│")
	var lines []string
	activeLine := 0
	for first := 0; first < len(m.cfg.Sectors); first += cols {
		var cells []workspaceCell
		rowHeight := 0
		for i := first; i < min(first+cols, len(m.cfg.Sectors)); i++ {
			cell := m.renderWorkspace(i, cellWidth)
			if i == m.workspaceIdx {
				activeLine = len(lines) + cell.cursorLine
			}
			cells = append(cells, cell)
			rowHeight = max(rowHeight, len(cell.lines))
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

func (m Model) renderWorkspace(index, width int) workspaceCell {
	bg, fg := colCanvas, colTitleNorm
	selected := index == m.workspaceIdx
	prefix := "  "
	if selected {
		prefix = "▸ "
		bg, fg = lipgloss.Color("#221F1C"), colTitleFocus
	}
	if index < 9 {
		prefix += fmt.Sprintf("%d ", index+1)
	}
	base := lipgloss.NewStyle().Background(bg)
	tasks := m.sectorTasks(index)
	labelWidth := width
	if len(tasks) > 0 {
		labelWidth = max(1, width*3/5)
	}
	label := base.Foreground(colAskBar).Render(prefix) +
		base.Foreground(fg).Bold(selected).Render(truncateWidth(m.cfg.Sectors[index].Name, labelWidth-lipgloss.Width(prefix)))
	label = base.Width(labelWidth).Render(label)
	perLine := max(1, (width-labelWidth+1)/2)
	lines := []string{label}
	for i, task := range tasks {
		if i > 0 && i%perLine == 0 {
			lines = append(lines, base.Render(strings.Repeat(" ", labelWidth)))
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
		cursorLine = m.agentIdx / perLine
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

func (m Model) renderCards(tasks []state.Session, width, height int) []string {
	base := lipgloss.NewStyle().Background(colCanvas).Foreground(colTitleNorm)
	if len(tasks) == 0 {
		return []string{base.Render("empty · press n")}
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
		lines = append(lines, m.renderTask(tasks[i], width, i == m.agentIdx))
	}
	if end < len(tasks) && spare > 0 {
		lines = append(lines, base.Render(fmt.Sprintf("↓ +%d", len(tasks)-end)))
	}
	return lines
}
