package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

const (
	searchPaneHeight = 6 // border + title + two inputs + toggles line
	statusHeight     = 1
	minWidth         = 40
	minHeight        = 12
)

var (
	colAccent = lipgloss.Color("63")
	colBorder = lipgloss.Color("240")

	styleDim         = lipgloss.NewStyle().Foreground(lipgloss.Color("245"))
	styleFile        = lipgloss.NewStyle().Foreground(lipgloss.Color("252"))
	styleLineNo      = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
	styleHeader      = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("245"))
	styleSelected    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("230")).Background(lipgloss.Color("57"))
	styleSelectedDim = lipgloss.NewStyle().Foreground(lipgloss.Color("252")).Background(lipgloss.Color("238"))
	styleTitle       = lipgloss.NewStyle().Bold(true)
	styleErr         = lipgloss.NewStyle().Foreground(lipgloss.Color("203"))
	styleOn          = lipgloss.NewStyle().Foreground(lipgloss.Color("42"))
	styleBadgeInsert = lipgloss.NewStyle().Bold(true).Padding(0, 1).Foreground(lipgloss.Color("16")).Background(lipgloss.Color("42"))
	styleBadgeNormal = lipgloss.NewStyle().Bold(true).Padding(0, 1).Foreground(lipgloss.Color("16")).Background(lipgloss.Color("75"))
)

// layout sizes the sub-components for the current terminal size.
func (m *Model) layout() {
	if m.width < minWidth || m.height < minHeight {
		return
	}
	paneH := m.height - searchPaneHeight - statusHeight
	leftW := m.width * 2 / 5
	rightW := m.width - leftW

	// Each pane: 2 border rows/cols plus a title row.
	m.results.resize(leftW-2, paneH-3)
	m.preview.resize(rightW-2, paneH-3)
	if m.preview.file != nil {
		m.preview.show(m.want.Line)
	}

	for i := range m.inputs {
		m.inputs[i].Width = max(m.width-2-lipgloss.Width(m.inputs[i].Prompt)-1, 1)
	}
}

func (m *Model) View() string {
	if m.width == 0 {
		return ""
	}
	if m.width < minWidth || m.height < minHeight {
		return fmt.Sprintf("terminal too small (%dx%d, need %dx%d)", m.width, m.height, minWidth, minHeight)
	}
	paneH := m.height - searchPaneHeight - statusHeight
	leftW := m.width * 2 / 5
	rightW := m.width - leftW

	resultsTitle := "Results"
	if n := len(m.results.matches); n > 0 || m.searching {
		count := fmt.Sprint(n)
		if m.limitHit {
			count += "+"
		}
		resultsTitle += " (" + count + ")"
	}
	previewTitle := "Preview"
	if m.want.Path != "" {
		previewTitle = m.want.Path
		if m.want.Line > 0 {
			previewTitle += fmt.Sprintf(":%d", m.want.Line)
		}
	}

	body := lipgloss.JoinHorizontal(lipgloss.Top,
		box(resultsTitle, m.results.view(m.pane == paneResults), leftW, paneH, m.pane == paneResults),
		box(previewTitle, m.preview.view(), rightW, paneH, m.pane == panePreview),
	)
	return lipgloss.JoinVertical(lipgloss.Left, m.searchView(), body, m.statusView())
}

func (m *Model) searchView() string {
	toggle := func(on bool, name, key string) string {
		if on {
			return styleOn.Render("[x] "+name) + styleDim.Render(" "+key)
		}
		return styleDim.Render("[ ] " + name + " " + key)
	}
	toggles := " " + toggle(m.regex, "regex", "^R") + "   " + toggle(m.caseS, "case", "^T") + "   " + toggle(m.hidden, "hidden", "^O") +
		styleDim.Render("   in "+m.root)

	content := m.inputs[fieldText].View() + "\n" + m.inputs[fieldFile].View() + "\n" + toggles
	return box("Search", content, m.width, searchPaneHeight, m.pane == paneSearch)
}

func (m *Model) statusView() string {
	badge, hint := styleBadgeNormal.Render("NORMAL"), "tab pane · / search · hjkl move · {}/file · ^d/^u half · ^f/^b page · gg/G ends · enter exec editor · space edit & return · q quit"
	if m.mode == modeInsert {
		badge, hint = styleBadgeInsert.Render("INSERT"), "esc normal · tab field · enter results · ↑/↓ select · ^r regex ^t case ^o hidden"
	}
	left := badge + " " + styleDim.Render(hint)

	var right string
	switch {
	case m.err != nil:
		right = styleErr.Render(m.err.Error())
	case m.searching:
		right = styleDim.Render("searching…")
	case m.limitHit:
		right = styleDim.Render(fmt.Sprintf("%d+ matches (limit reached)", maxResults))
	case !m.query().Empty():
		right = styleDim.Render(fmt.Sprintf("%d matches", len(m.results.matches)))
	}

	gap := max(m.width-lipgloss.Width(left)-lipgloss.Width(right)-1, 1)
	return lipgloss.NewStyle().MaxWidth(m.width).Render(left + strings.Repeat(" ", gap) + right)
}

// box draws a bordered pane of outer size w x h with a title row. body must
// already fit inside.
func box(title, body string, w, h int, focused bool) string {
	col := colBorder
	if focused {
		col = colAccent
	}
	inner := max(w-2, 1)
	head := styleTitle.Foreground(col).Render(truncTail(title, inner))
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(col).
		Width(inner).
		Height(max(h-2, 1)).
		MaxWidth(w).
		MaxHeight(h).
		Render(head + "\n" + body)
}

func truncTail(s string, w int) string {
	if sw := ansi.StringWidth(s); w > 0 && sw > w {
		return ansi.TruncateLeft(s, sw-w+1, "…")
	}
	return s
}
