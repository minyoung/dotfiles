package ui

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/charmbracelet/bubbles/viewport"
	"github.com/charmbracelet/x/ansi"

	"dotfiles/internal/codesearch/highlight"
)

const (
	hScrollStep = 4

	ansiReset    = "\x1b[0m"
	ansiGutter   = "\x1b[38;5;240m"
	ansiMatch    = "\x1b[1;38;5;214m"
	ansiMatchBg  = "\x1b[48;5;236m" // background for every matching line
	ansiSelectBg = "\x1b[48;5;24m"  // stronger background for the selected line
)

// preview shows a highlighted file with a line-number gutter, marking and
// centring the matched line.
type preview struct {
	vp         viewport.Model
	file       *highlight.File
	numbered   []string // gutter + highlighted line, for every line of file
	gutterW    int
	msg        string       // shown instead of the file when non-empty
	matchLines map[int]bool // 1-based lines with a search match in file
}

func newPreview() preview {
	return preview{vp: viewport.New(0, 0)}
}

func (p *preview) resize(w, h int) {
	p.vp.Width, p.vp.Height = w, h
}

// setFile installs f and precomputes the gutter for each line.
func (p *preview) setFile(f *highlight.File) {
	p.file, p.msg = f, ""
	p.gutterW = len(strconv.Itoa(len(f.Lines)))
	p.numbered = make([]string, len(f.Lines))
	for i, l := range f.Lines {
		p.numbered[i] = fmt.Sprintf("%s%*d │%s %s", ansiGutter, p.gutterW, i+1, ansiReset, l)
	}
}

// invalidate forces the next selection to reload the file.
func (p *preview) invalidate() { p.file = nil }

// clear drops the file and shows msg.
func (p *preview) clear(msg string) {
	p.file, p.numbered, p.matchLines, p.msg = nil, nil, nil, msg
	p.vp.SetContent(msg)
	p.vp.GotoTop()
	p.vp.SetXOffset(0)
}

// setMatchLines records the 1-based lines with a search match in the current
// file, so show highlights every match, not just the selected one.
func (p *preview) setMatchLines(lines map[int]bool) {
	p.matchLines = lines
}

// show marks line (1-based; 0 for none) and scrolls it to the middle. Every
// line in matchLines gets a background highlight; line additionally gets the
// gutter arrow and a stronger background to mark the current selection.
func (p *preview) show(line int) {
	if p.file == nil {
		return
	}
	idx := line - 1
	var sb strings.Builder
	for i, base := range p.numbered {
		if i > 0 {
			sb.WriteByte('\n')
		}
		switch {
		case i == idx:
			sel := fmt.Sprintf("%s%*d ▶%s %s", ansiMatch, p.gutterW, line, ansiReset, p.file.Lines[i])
			sb.WriteString(withBg(sel, ansiSelectBg, p.vp.Width))
		case p.matchLines[i+1]:
			sb.WriteString(withBg(base, ansiMatchBg, p.vp.Width))
		default:
			sb.WriteString(base)
		}
	}
	p.vp.SetContent(sb.String())
	p.vp.SetXOffset(0)
	p.vp.SetYOffset(max(idx-p.vp.Height/2, 0))
}

// withBg wraps a rendered line with an ANSI background colour, re-applying it
// after every reset inside s (the syntax highlighter resets style after each
// token) and padding to width so the highlight fills the row.
func withBg(s, bg string, width int) string {
	pad := max(width-ansi.StringWidth(s), 0)
	return bg + strings.ReplaceAll(s, ansiReset, ansiReset+bg) + strings.Repeat(" ", pad) + ansiReset
}

func (p *preview) apply(n nav) {
	switch n {
	case navUp:
		p.vp.SetYOffset(p.vp.YOffset - 1)
	case navDown:
		p.vp.SetYOffset(p.vp.YOffset + 1)
	case navPageUp:
		p.vp.SetYOffset(p.vp.YOffset - p.vp.Height)
	case navPageDown:
		p.vp.SetYOffset(p.vp.YOffset + p.vp.Height)
	case navHalfUp:
		p.vp.SetYOffset(p.vp.YOffset - max(p.vp.Height/2, 1))
	case navHalfDown:
		p.vp.SetYOffset(p.vp.YOffset + max(p.vp.Height/2, 1))
	case navTop:
		p.vp.GotoTop()
	case navBottom:
		p.vp.GotoBottom()
	case navLeft:
		p.vp.ScrollLeft(hScrollStep)
	case navRight:
		p.vp.ScrollRight(hScrollStep)
	}
}

func (p *preview) view() string { return p.vp.View() }
