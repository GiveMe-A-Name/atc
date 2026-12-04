package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/qixuan/atc/internal/state"
)

const mapGap = 2

func mapColumns(width int) int {
	return max(1, (width+mapGap)/24)
}

func (m Model) renderBoard(width, height int, rule string) string {
	base := lipgloss.NewStyle().Background(colCanvas)
	if len(m.cfg.Sectors) == 0 {
		return base.Foreground(colTitleNorm).Render("No workspaces configured · press N to add one")
	}

	// Give the map as many rows as it needs while keeping room for a full card.
	tasks := m.sectorTasks(m.workspaceIdx)
	if height < 5 {
		if m.cardsFocused {
			return strings.Join(m.renderCards(tasks, width, height), "\n")
		}
		return strings.Join(m.renderMinimap(width, height), "\n")
	}
	mapLines := m.renderMinimap(width, height-4)
	name := m.cfg.Sectors[m.workspaceIdx].Name
	count := "  " + countLabel(len(tasks), "agent")
	header := base.Foreground(colAskBar).Bold(true).Render(truncateWidth(name, width-len(count))) +
		base.Foreground(colTitleNorm).Render(count)
	cardHeight := height - len(mapLines) - 2
	lines := append(mapLines, rule, header)
	return strings.Join(append(lines, m.renderCards(tasks, width, cardHeight)...), "\n")
}

func (m Model) renderMinimap(width, height int) []string {
	cols := mapColumns(width)
	cellWidth := (width - (cols-1)*mapGap) / cols
	divider := lipgloss.NewStyle().Foreground(colTitleNorm).Background(colCanvas).
		Width(mapGap).Align(lipgloss.Right).Render("│")
	var lines []string
	activeLine := 0
	for first := 0; first < len(m.cfg.Sectors); first += cols {
		var cells []string
		for i := first; i < min(first+cols, len(m.cfg.Sectors)); i++ {
			if i > first {
				cells = append(cells, divider)
			}
			cell, cursorLine := m.renderWorkspace(i, cellWidth)
			if i == m.workspaceIdx {
				activeLine = len(lines) + cursorLine
			}
			cells = append(cells, cell)
		}
		lines = append(lines, strings.Split(lipgloss.JoinHorizontal(lipgloss.Top, cells...), "\n")...)
	}
	// If the map exceeds the physical terminal, follow the cursor through its rows.
	start := max(0, activeLine-height+1)
	return lines[start:min(start+height, len(lines))]
}

func (m Model) renderWorkspace(index, width int) (string, int) {
	bg, fg := colCanvas, colTitleNorm
	selected := index == m.workspaceIdx
	prefix := "  "
	if selected {
		bg, fg = lipgloss.Color("#221F1C"), colTitleFocus
		if !m.cardsFocused {
			prefix, bg = "▸ ", colFocusAskBg
		}
	}
	base := lipgloss.NewStyle().Background(bg)
	tasks := m.sectorTasks(index)
	labelWidth := width
	if len(tasks) > 0 {
		labelWidth = max(1, width*3/5)
	}
	name := truncateWidth(m.cfg.Sectors[index].Name, labelWidth-2)
	perLine := max(1, (width-labelWidth+1)/2)
	var lines []string
	for first := 0; first < max(1, len(tasks)); first += perLine {
		end := min(first+perLine, len(tasks))
		// Include the padding in the underline without spending another terminal row.
		row := base.Foreground(fg).Underline(selected && end == len(tasks))
		line := ""
		if first == 0 {
			// Underline the name as a whole: styling individual runes can split an emoji.
			if row.GetUnderline() {
				name = lipgloss.ColorProfile().String(name).Underline().String()
			}
			line = row.Foreground(colAskBar).Render(prefix) + base.Foreground(fg).Bold(selected).Render(name)
		}
		line += row.Render(strings.Repeat(" ", max(0, labelWidth-lipgloss.Width(line))))
		for i, task := range tasks[first:end] {
			if i > 0 {
				line += row.Render(" ")
			}
			symbol, style := m.mapMarker(task, row)
			line += style.Render(symbol)
		}
		line += row.Render(strings.Repeat(" ", max(0, width-lipgloss.Width(line))))
		lines = append(lines, line)
	}
	cursorLine := 0
	if selected && m.cardsFocused {
		cursorLine = m.agentIdx / perLine
	}
	return base.Width(width).MaxWidth(width).Render(strings.Join(lines, "\n")), cursorLine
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
		lines = append(lines, m.renderTask(tasks[i], width, m.cardsFocused && i == m.agentIdx))
	}
	if end < len(tasks) && spare > 0 {
		lines = append(lines, base.Render(fmt.Sprintf("↓ +%d", len(tasks)-end)))
	}
	return lines
}
