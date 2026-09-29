// Package highlight loads files and syntax-highlights them with chroma into
// one ANSI string per source line.
package highlight

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/formatters"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"
)

const (
	maxReadSize      = 2 << 20   // larger files are truncated
	maxHighlightSize = 512 << 10 // larger files are shown without colour
	cacheSize        = 32
	tabWidth         = 4
)

var (
	ErrBinary = errors.New("binary file")
	ErrDir    = errors.New("is a directory")
)

// File is a loaded file. Lines contain ANSI escapes if Highlighted is set;
// control characters are always stripped and tabs expanded.
type File struct {
	Path        string
	Lines       []string
	Highlighted bool
	Truncated   bool
}

type cacheKey struct {
	path string
	mod  time.Time
	size int64
}

// Loader loads and highlights files, caching recent results. It is safe for
// concurrent use.
type Loader struct {
	style     *chroma.Style
	formatter chroma.Formatter

	mu    sync.Mutex
	cache map[cacheKey]*File
	order []cacheKey
}

// NewLoader returns a Loader using the named chroma style (falling back to
// the default style if unknown). Truecolor output is used when COLORTERM
// advertises it, otherwise 256 colours.
func NewLoader(styleName string) *Loader {
	style := styles.Get(styleName)
	if style == nil {
		style = styles.Fallback
	}
	format := "terminal256"
	if ct := os.Getenv("COLORTERM"); ct == "truecolor" || ct == "24bit" {
		format = "terminal16m"
	}
	return &Loader{
		style:     style,
		formatter: formatters.Get(format),
		cache:     map[cacheKey]*File{},
	}
}

// Load reads path and returns it highlighted. Results are cached by path,
// modification time and size.
func (l *Loader) Load(path string) (*File, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if st.IsDir() {
		return nil, ErrDir
	}
	key := cacheKey{path, st.ModTime(), st.Size()}

	l.mu.Lock()
	f, ok := l.cache[key]
	l.mu.Unlock()
	if ok {
		return f, nil
	}

	f, err = l.load(path, st.Size())
	if err != nil {
		return nil, err
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.cache[key]; !ok {
		if len(l.order) >= cacheSize {
			delete(l.cache, l.order[0])
			l.order = l.order[1:]
		}
		l.cache[key] = f
		l.order = append(l.order, key)
	}
	return f, nil
}

func (l *Loader) load(path string, size int64) (*File, error) {
	fh, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer fh.Close()

	buf := make([]byte, min(size, maxReadSize))
	n, err := fh.Read(buf)
	if err != nil && n == 0 && size > 0 {
		return nil, err
	}
	buf = buf[:n]
	if bytes.IndexByte(buf[:min(len(buf), 512)], 0) >= 0 {
		return nil, ErrBinary
	}

	src := sanitize(string(buf))
	f := &File{Path: path, Truncated: size > maxReadSize}
	if len(src) <= maxHighlightSize {
		if lines, ok := l.highlight(path, src); ok {
			f.Lines, f.Highlighted = lines, true
			return f, nil
		}
	}
	f.Lines = strings.Split(strings.TrimSuffix(src, "\n"), "\n")
	return f, nil
}

func (l *Loader) highlight(path, src string) ([]string, bool) {
	lexer := lexers.Match(path)
	if lexer == nil {
		lexer = lexers.Analyse(src)
	}
	if lexer == nil {
		return nil, false
	}
	it, err := chroma.Coalesce(lexer).Tokenise(nil, src)
	if err != nil {
		return nil, false
	}

	// Format line by line so escape state never leaks across lines.
	var out []string
	var sb strings.Builder
	for _, line := range chroma.SplitTokensIntoLines(it.Tokens()) {
		sb.Reset()
		if err := l.formatter.Format(&sb, l.style, chroma.Literator(line...)); err != nil {
			return nil, false
		}
		out = append(out, strings.NewReplacer("\n", "", "\r", "").Replace(sb.String()))
	}
	return out, true
}

// sanitize expands tabs and drops control characters (which could otherwise
// corrupt the terminal), keeping newlines.
func sanitize(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\t", strings.Repeat(" ", tabWidth))
	return strings.Map(func(r rune) rune {
		if r == '\n' || r >= 0x20 && r != 0x7f && (r < 0x80 || r > 0x9f) {
			return r
		}
		return -1
	}, s)
}
