package ui

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"dotfiles/internal/codesearch/search"
)

// waitBatch blocks for the next match, then gathers whatever else arrives
// within batchWindow so the UI isn't updated once per match.
func waitBatch(seq int, ch <-chan search.Match) tea.Cmd {
	return func() tea.Msg {
		first, ok := <-ch
		if !ok {
			return batchMsg{seq: seq, done: true}
		}
		batch := []search.Match{first}
		timer := time.NewTimer(batchWindow)
		defer timer.Stop()
		for len(batch) < maxBatch {
			select {
			case m, ok := <-ch:
				if !ok {
					return batchMsg{seq: seq, matches: batch, done: true}
				}
				batch = append(batch, m)
			case <-timer.C:
				return batchMsg{seq: seq, matches: batch}
			}
		}
		return batchMsg{seq: seq, matches: batch}
	}
}

// syncPreview makes the preview follow the selected result. Moves within the
// loaded file are immediate; a different file is loaded after a short delay so
// holding j/k doesn't read every file passed over.
func (m *Model) syncPreview() tea.Cmd {
	sel, ok := m.results.selected()
	if !ok {
		m.want = search.Match{}
		m.preview.clear("")
		return nil
	}
	if sel.Path == m.want.Path && sel.Line == m.want.Line {
		return nil
	}
	m.want = sel
	m.previewSeq++
	seq := m.previewSeq

	if f := m.preview.file; f != nil && f.Path == filepath.Join(m.root, sel.Path) {
		m.preview.setMatchLines(m.results.linesForPath(sel.Path))
		m.preview.show(sel.Line)
		return nil
	}
	return tea.Tick(previewDelay, func(time.Time) tea.Msg { return previewTickMsg{seq} })
}

func (m *Model) loadPreview(seq int, rel string) tea.Cmd {
	full := filepath.Join(m.root, rel)
	loader := m.loader
	return func() tea.Msg {
		f, err := loader.Load(full)
		return previewLoadedMsg{seq: seq, file: f, err: err}
	}
}

// editorCommand builds the $EDITOR (falling back to vi) invocation for sel,
// passing +<line> so the cursor lands on the match.
func editorCommand(root string, sel search.Match) []string {
	editor := os.Getenv("EDITOR")
	if editor == "" {
		editor = "vi"
	}
	args := []string{editor}
	if sel.Line > 0 {
		args = append(args, fmt.Sprintf("+%d", sel.Line))
	}
	return append(args, filepath.Join(root, sel.Path))
}

// openInEditor suspends the program and opens the selected match in $EDITOR,
// returning to codesearch when the editor exits.
func (m *Model) openInEditor() tea.Cmd {
	sel, ok := m.results.selected()
	if !ok {
		return nil
	}
	args := editorCommand(m.root, sel)
	cmd := exec.Command(args[0], args[1:]...)
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		return editorClosedMsg{err: err}
	})
}

// execInEditor quits codesearch and records the editor command for main to
// exec into, replacing the codesearch process entirely.
func (m *Model) execInEditor() tea.Cmd {
	sel, ok := m.results.selected()
	if !ok {
		return nil
	}
	m.execEditor = editorCommand(m.root, sel)
	m.stopSearch()
	return tea.Quit
}
