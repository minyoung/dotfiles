package ui

import (
	"fmt"
	"path"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"dotfiles/internal/codesearch/search"
)

const (
	lineColWidth = 5
	minFileWidth = 6
	minPathWidth = 10
)

// resultList is a scrollable list of matches shown as Path | File | Line.
type resultList struct {
	matches []search.Match
	cursor  int
	offset  int
	width   int
	height  int // including the header row
	fileW   int // widest file basename seen so far, so File can show in full
}

func (r *resultList) rows() int { return max(r.height-1, 1) }

func (r *resultList) resize(w, h int) {
	r.width, r.height = w, h
	r.clampOffset()
}

// set replaces the matches and resets the selection.
func (r *resultList) set(ms []search.Match) {
	r.matches = ms
	r.cursor, r.offset = 0, 0
	r.fileW = 0
	for _, m := range ms {
		r.growFileW(m)
	}
}

func (r *resultList) add(ms []search.Match) {
	r.matches = append(r.matches, ms...)
	for _, m := range ms {
		r.growFileW(m)
	}
}

func (r *resultList) growFileW(m search.Match) {
	if w := ansi.StringWidth(path.Base(m.Path)); w > r.fileW {
		r.fileW = w
	}
}

// linesForPath returns the 1-based lines among matches that belong to path.
func (r *resultList) linesForPath(path string) map[int]bool {
	lines := map[int]bool{}
	for _, m := range r.matches {
		if m.Path == path {
			lines[m.Line] = true
		}
	}
	return lines
}

func (r *resultList) selected() (search.Match, bool) {
	if r.cursor < 0 || r.cursor >= len(r.matches) {
		return search.Match{}, false
	}
	return r.matches[r.cursor], true
}

func (r *resultList) move(delta int) {
	if len(r.matches) == 0 {
		return
	}
	r.cursor = min(max(r.cursor+delta, 0), len(r.matches)-1)
	r.clampOffset()
}

func (r *resultList) clampOffset() {
	rows := r.rows()
	if r.cursor < r.offset {
		r.offset = r.cursor
	}
	if r.cursor >= r.offset+rows {
		r.offset = r.cursor - rows + 1
	}
	r.offset = max(min(r.offset, len(r.matches)-rows), 0)
}

func (r *resultList) apply(n nav) {
	switch n {
	case navUp:
		r.move(-1)
	case navDown:
		r.move(1)
	case navPageUp:
		r.move(-r.rows())
	case navPageDown:
		r.move(r.rows())
	case navHalfUp:
		r.move(-max(r.rows()/2, 1))
	case navHalfDown:
		r.move(max(r.rows()/2, 1))
	case navTop:
		r.move(-len(r.matches))
	case navBottom:
		r.move(len(r.matches))
	case navPrevFile:
		r.movePrevFile()
	case navNextFile:
		r.moveNextFile()
	}
}

// moveNextFile jumps to the first match of the next file. Matches are
// assumed to be grouped by path (the Searcher contract guarantees this).
func (r *resultList) moveNextFile() {
	if len(r.matches) == 0 {
		return
	}
	cur := r.matches[r.cursor].Path
	i := r.cursor
	for i < len(r.matches) && r.matches[i].Path == cur {
		i++
	}
	if i >= len(r.matches) {
		i = len(r.matches) - 1
	}
	r.cursor = i
	r.clampOffset()
}

// movePrevFile jumps to the first match of the previous file.
func (r *resultList) movePrevFile() {
	if len(r.matches) == 0 {
		return
	}
	cur := r.matches[r.cursor].Path
	i := r.cursor
	for i > 0 && r.matches[i-1].Path == cur {
		i--
	}
	if i > 0 {
		prev := r.matches[i-1].Path
		i--
		for i > 0 && r.matches[i-1].Path == prev {
			i--
		}
	}
	r.cursor = i
	r.clampOffset()
}

func (r *resultList) view(focused bool) string {
	avail := max(r.width-8, 0)
	fileW := max(r.fileW, minFileWidth)
	if maxFileW := max(avail-minPathWidth, minFileWidth); fileW > maxFileW {
		fileW = maxFileW
	}
	pathW := max(avail-fileW, 1)

	var sb strings.Builder
	sb.WriteString(styleHeader.Render(" " + fit("Path", pathW) + " " + fit("File", fileW) + " " + fmt.Sprintf("%*s", lineColWidth, "Line")))

	end := min(r.offset+r.rows(), len(r.matches))
	for i := r.offset; i < end; i++ {
		m := r.matches[i]
		dir, file := path.Dir(m.Path), path.Base(m.Path)
		line := "-"
		if m.Line > 0 {
			line = fmt.Sprint(m.Line)
		}
		pathCol, fileCol := fitMiddle(dir, pathW), fit(file, fileW)
		lineCol := fmt.Sprintf("%*s", lineColWidth, line)

		sb.WriteByte('\n')
		if i == r.cursor {
			sel := styleSelected
			if !focused {
				sel = styleSelectedDim
			}
			sb.WriteString(sel.Width(r.width).Render(" " + pathCol + " " + fileCol + " " + lineCol))
			continue
		}
		sb.WriteString(" " + styleDim.Render(pathCol) + " " + styleFile.Render(fileCol) + " " + styleLineNo.Render(lineCol))
	}
	return sb.String()
}

// fit truncates s to w cells and right-pads it with spaces.
func fit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	s = ansi.Truncate(s, w, "…")
	return s + strings.Repeat(" ", max(w-lipgloss.Width(s), 0))
}

// fitMiddle is like fit but elides a run in the middle of s, keeping both
// the head and tail (useful for paths, where either end may matter).
func fitMiddle(s string, w int) string {
	if w <= 0 {
		return ""
	}
	sw := ansi.StringWidth(s)
	if sw <= w {
		return fit(s, w)
	}
	keep := w - 1 // reserve one cell for the ellipsis
	left := keep / 2
	right := keep - left
	return fit(ansi.Cut(s, 0, left)+"…"+ansi.Cut(s, sw-right, sw), w)
}
