// Package ui implements the codesearch terminal interface.
package ui

import (
	"context"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"dotfiles/internal/codesearch/highlight"
	"dotfiles/internal/codesearch/search"
)

const (
	maxResults   = 10000
	searchDelay  = 150 * time.Millisecond
	previewDelay = 30 * time.Millisecond
	batchWindow  = 25 * time.Millisecond
	maxBatch     = 1000
)

type mode int

const (
	modeInsert mode = iota
	modeNormal
)

type pane int

const (
	paneSearch pane = iota
	paneResults
	panePreview
	numPanes
)

const (
	fieldText = iota
	fieldFile
	numFields
)

type (
	searchTickMsg  struct{ seq int }
	previewTickMsg struct{ seq int }
	batchMsg       struct {
		seq     int
		matches []search.Match
		done    bool
	}
	previewLoadedMsg struct {
		seq  int
		file *highlight.File
		err  error
	}
	editorClosedMsg struct{ err error }
)

// Model is the root bubbletea model.
type Model struct {
	searcher search.Searcher
	loader   *highlight.Loader
	root     string

	width, height int
	mode          mode
	pane          pane
	pendingG      bool

	inputs [numFields]textinput.Model
	field  int
	regex  bool
	caseS  bool
	hidden bool

	results   resultList
	searchSeq int // debounce generation
	streamSeq int // generation of the running search
	cancel    context.CancelFunc
	stream    <-chan search.Match
	searching bool
	fresh     bool // next batch replaces the current results
	limitHit  bool
	err       error

	preview    preview
	previewSeq int
	want       search.Match // selection the preview is showing or loading

	execEditor []string // set by enter in results/preview; main execs into it after Run returns
}

// PendingEditor returns the editor command to exec into after the program
// quits, or nil if the user quit normally.
func (m *Model) PendingEditor() []string { return m.execEditor }

// New returns a Model that searches root using s.
func New(root string, s search.Searcher, l *highlight.Loader) *Model {
	m := &Model{
		searcher: s,
		loader:   l,
		root:     root,
		preview:  newPreview(),
	}
	for i, prompt := range []string{"Text ›  ", "File ›  "} {
		in := textinput.New()
		in.Prompt = prompt
		in.PromptStyle = styleDim
		in.CharLimit = 256
		m.inputs[i] = in
	}
	m.inputs[fieldText].Placeholder = "text to find"
	m.inputs[fieldFile].Placeholder = "file name: internal/ *.go | *.md  (space=AND, |=OR, !=NOT)"
	m.preview.clear("")
	m.focusInput()
	return m
}

func (m *Model) Init() tea.Cmd { return textinput.Blink }

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.layout()
		return m, nil

	case tea.KeyMsg:
		return m, m.handleKey(msg)

	case searchTickMsg:
		if msg.seq != m.searchSeq {
			return m, nil
		}
		return m, m.startSearch()

	case batchMsg:
		return m, m.handleBatch(msg)

	case previewTickMsg:
		if msg.seq != m.previewSeq {
			return m, nil
		}
		return m, m.loadPreview(msg.seq, m.want.Path)

	case previewLoadedMsg:
		if msg.seq != m.previewSeq {
			return m, nil
		}
		if msg.err != nil {
			m.preview.clear("cannot preview: " + msg.err.Error())
			return m, nil
		}
		m.preview.setFile(msg.file)
		m.preview.setMatchLines(m.results.linesForPath(m.want.Path))
		m.preview.show(m.want.Line)
		return m, nil

	case editorClosedMsg:
		m.err = msg.err
		return m, nil
	}

	// Anything else (cursor blink) goes to the inputs.
	var cmds []tea.Cmd
	for i := range m.inputs {
		var c tea.Cmd
		m.inputs[i], c = m.inputs[i].Update(msg)
		cmds = append(cmds, c)
	}
	return m, tea.Batch(cmds...)
}

// --- keys ---

func (m *Model) handleKey(msg tea.KeyMsg) tea.Cmd {
	k := msg.String()
	switch k {
	case "ctrl+c":
		m.stopSearch()
		return tea.Quit
	case "ctrl+r":
		m.regex = !m.regex
		return m.scheduleSearch()
	case "ctrl+t":
		m.caseS = !m.caseS
		return m.scheduleSearch()
	case "ctrl+o":
		m.hidden = !m.hidden
		return m.scheduleSearch()
	}
	if m.mode == modeInsert {
		return m.insertKey(msg)
	}
	return m.normalKey(k)
}

func (m *Model) insertKey(msg tea.KeyMsg) tea.Cmd {
	switch k := msg.String(); k {
	case "esc":
		m.mode = modeNormal
		m.blurInputs()
		return nil
	case "tab", "shift+tab":
		m.field = (m.field + 1) % numFields
		return m.focusInput()
	case "enter":
		m.mode, m.pane = modeNormal, paneResults
		m.blurInputs()
		return nil
	case "up", "ctrl+p":
		return m.moveResults(navUp)
	case "down", "ctrl+n":
		return m.moveResults(navDown)
	case "pgup":
		return m.moveResults(navPageUp)
	case "pgdown":
		return m.moveResults(navPageDown)
	}

	in := &m.inputs[m.field]
	before := in.Value()
	var cmd tea.Cmd
	*in, cmd = in.Update(msg)
	if in.Value() != before {
		cmd = tea.Batch(cmd, m.scheduleSearch())
	}
	return cmd
}

func (m *Model) normalKey(k string) tea.Cmd {
	wasG := m.pendingG
	m.pendingG = false

	switch k {
	case "q":
		m.stopSearch()
		return tea.Quit
	case "tab":
		m.pane = (m.pane + 1) % numPanes
		return nil
	case "shift+tab":
		m.pane = (m.pane + numPanes - 1) % numPanes
		return nil
	case "/":
		return m.enterInsert()
	case "g":
		if !wasG {
			m.pendingG = true
			return nil
		}
		k = "gg"
	}

	switch m.pane {
	case paneSearch:
		switch k {
		case "i", "a", "enter":
			return m.enterInsert()
		}
	case paneResults:
		switch k {
		case "enter":
			return m.execInEditor()
		case " ":
			return m.openInEditor()
		}
		return m.moveResults(parseNav(k))
	case panePreview:
		switch k {
		case "enter":
			return m.execInEditor()
		case " ":
			return m.openInEditor()
		case "{", "}":
			return m.moveResults(parseNav(k))
		}
		m.preview.apply(parseNav(k))
	}
	return nil
}

func (m *Model) moveResults(n nav) tea.Cmd {
	m.results.apply(n)
	return m.syncPreview()
}

func (m *Model) enterInsert() tea.Cmd {
	m.mode, m.pane = modeInsert, paneSearch
	return m.focusInput()
}

func (m *Model) focusInput() tea.Cmd {
	m.blurInputs()
	return m.inputs[m.field].Focus()
}

func (m *Model) blurInputs() {
	for i := range m.inputs {
		m.inputs[i].Blur()
	}
}

// --- search ---

func (m *Model) query() search.Query {
	return search.Query{
		Root:          m.root,
		Text:          m.inputs[fieldText].Value(),
		FilePattern:   m.inputs[fieldFile].Value(),
		Regex:         m.regex,
		CaseSensitive: m.caseS,
		Hidden:        m.hidden,
		Limit:         maxResults,
	}
}

// scheduleSearch debounces: only the latest tick starts a search.
func (m *Model) scheduleSearch() tea.Cmd {
	m.searchSeq++
	seq := m.searchSeq
	return tea.Tick(searchDelay, func(time.Time) tea.Msg { return searchTickMsg{seq} })
}

func (m *Model) stopSearch() {
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	m.searching = false
}

func (m *Model) startSearch() tea.Cmd {
	m.stopSearch()
	m.streamSeq++
	m.err, m.limitHit = nil, false

	q := m.query()
	if q.Empty() {
		m.results.set(nil)
		return m.syncPreview()
	}
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := m.searcher.Search(ctx, q)
	if err != nil {
		cancel()
		m.err = err // keep the previous results; the query is probably mid-edit
		return nil
	}
	m.cancel, m.stream, m.searching, m.fresh = cancel, ch, true, true
	return waitBatch(m.streamSeq, ch)
}

func (m *Model) handleBatch(msg batchMsg) tea.Cmd {
	if msg.seq != m.streamSeq {
		return nil
	}
	var cmds []tea.Cmd
	if len(msg.matches) > 0 {
		if m.fresh {
			m.fresh = false
			m.results.set(nil)
			m.want = search.Match{}
			m.preview.invalidate()
		}
		m.results.add(msg.matches)
		m.results.clampOffset()
		cmds = append(cmds, m.syncPreview())
	}
	if msg.done {
		m.searching = false
		if m.fresh {
			m.fresh = false
			m.results.set(nil)
			cmds = append(cmds, m.syncPreview())
		}
		m.limitHit = len(m.results.matches) >= maxResults
	} else if m.searching {
		cmds = append(cmds, waitBatch(msg.seq, m.stream))
	}
	return tea.Batch(cmds...)
}
