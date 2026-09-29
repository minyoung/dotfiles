package search

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	ignore "github.com/sabhiram/go-gitignore"
)

const (
	defaultMaxFileSize = 5 << 20
	maxLineLen         = 1 << 20
	maxMatchTextLen    = 512
)

// Native is a pure-Go Searcher that walks the tree and scans files with a
// bounded worker pool. The root .gitignore is honoured.
type Native struct {
	Workers     int
	MaxFileSize int64
}

func NewNative() *Native {
	return &Native{Workers: runtime.NumCPU(), MaxFileSize: defaultMaxFileSize}
}

type job struct {
	path, rel string
	res       chan []Match
}

func (n *Native) Search(ctx context.Context, q Query) (<-chan Match, error) {
	var re *regexp.Regexp
	if q.Text != "" {
		expr := q.Text
		if !q.Regex {
			expr = regexp.QuoteMeta(expr)
		}
		if !q.CaseSensitive {
			expr = "(?i)" + expr
		}
		var err error
		if re, err = regexp.Compile(expr); err != nil {
			return nil, fmt.Errorf("invalid pattern: %w", err)
		}
	}
	files, err := newFileFilter(q.FilePattern)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(q.Root); err != nil {
		return nil, err
	}

	out := make(chan Match, 256)
	go func() {
		defer close(out)
		n.run(ctx, q, re, files, out)
	}()
	return out, nil
}

func (n *Native) run(ctx context.Context, q Query, re *regexp.Regexp, files *fileFilter, out chan<- Match) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	workers := max(n.Workers, 1)
	jobs := make(chan job, workers*2)
	order := make(chan chan []Match, workers*4)

	for range workers {
		go func() {
			for j := range jobs {
				if ctx.Err() != nil {
					j.res <- nil
					continue
				}
				j.res <- n.scan(j.path, j.rel, re)
			}
		}()
	}

	// The walker enqueues each file's result slot in walk order before
	// dispatching the job, so the collector below emits deterministically.
	go func() {
		defer close(order)
		defer close(jobs)
		n.walk(ctx, q, files, func(p, rel string) bool {
			j := job{path: p, rel: rel, res: make(chan []Match, 1)}
			select {
			case order <- j.res:
			case <-ctx.Done():
				return false
			}
			select {
			case jobs <- j:
				return true
			case <-ctx.Done():
				return false
			}
		})
	}()

	sent := 0
	for res := range order {
		var ms []Match
		select {
		case ms = <-res:
		case <-ctx.Done():
			return
		}
		for _, m := range ms {
			select {
			case out <- m:
			case <-ctx.Done():
				return
			}
			sent++
			if q.Limit > 0 && sent >= q.Limit {
				return
			}
		}
	}
}

func (n *Native) walk(ctx context.Context, q Query, files *fileFilter, visit func(path, rel string) bool) {
	var gi *ignore.GitIgnore
	if g, err := ignore.CompileIgnoreFile(filepath.Join(q.Root, ".gitignore")); err == nil {
		gi = g
	}

	_ = filepath.WalkDir(q.Root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rel, err := filepath.Rel(q.Root, p)
		if err != nil || rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		name := d.Name()

		if d.IsDir() {
			if name == ".git" || (!q.Hidden && strings.HasPrefix(name, ".")) {
				return fs.SkipDir
			}
			if gi != nil && gi.MatchesPath(rel+"/") {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || (!q.Hidden && strings.HasPrefix(name, ".")) {
			return nil
		}
		if gi != nil && gi.MatchesPath(rel) {
			return nil
		}
		if !files.match(rel) {
			return nil
		}
		if !visit(p, rel) {
			return fs.SkipAll
		}
		return nil
	})
}

// scan returns the matches in one file. A nil regexp means filename-only.
func (n *Native) scan(p, rel string, re *regexp.Regexp) []Match {
	if re == nil {
		return []Match{{Path: rel}}
	}
	f, err := os.Open(p)
	if err != nil {
		return nil
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || st.Size() > n.MaxFileSize {
		return nil
	}

	r := bufio.NewReaderSize(f, 64<<10)
	if head, _ := r.Peek(512); bytes.IndexByte(head, 0) >= 0 {
		return nil
	}

	var out []Match
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), maxLineLen)
	for line := 1; sc.Scan(); line++ {
		b := sc.Bytes()
		if !re.Match(b) {
			continue
		}
		if len(b) > maxMatchTextLen {
			b = b[:maxMatchTextLen]
		}
		out = append(out, Match{Path: rel, Line: line, Text: string(b)})
	}
	_ = sc.Err() // e.g. over-long line: keep matches found so far
	return out
}

// fileFilter matches relative paths using fzf-style extended-search syntax:
// whitespace-separated terms are AND'd together, and a bare "|" token joins
// the terms on either side of it into an OR clause nested inside that AND
// (e.g. "internal/ *.go | *.md" means "under internal/ AND (*.go OR *.md)").
//
// A leading "!" negates a term (e.g. "!_test.go" excludes test files).
// Otherwise each term is one of:
//   - No glob chars → case-insensitive substring of the full relative path.
//   - Glob with ** → matched against the full path with ** meaning zero-or-more
//     path segments (e.g. common-go/**/*.proto).
//   - Glob with / but no ** → path.Match against the full relative path
//     (e.g. cmd/*.go, exact single-level).
//   - Glob with no / → path.Match against the base filename only
//     (e.g. *.go, *_test*).
type fileFilter struct{ clauses [][]filePattern }

type filePattern struct {
	s          string
	glob       bool
	doubleStar bool
	negate     bool
}

func newFilePattern(s string) (filePattern, error) {
	negate := len(s) > 1 && s[0] == '!'
	if negate {
		s = s[1:]
	}
	fp := filePattern{
		s:          s,
		negate:     negate,
		glob:       strings.ContainsAny(s, "*?["),
		doubleStar: strings.Contains(s, "**"),
	}
	if fp.glob {
		if fp.doubleStar {
			for seg := range strings.SplitSeq(s, "/") {
				if seg == "**" {
					continue
				}
				if _, err := path.Match(seg, ""); err != nil {
					return filePattern{}, fmt.Errorf("invalid file pattern %q: %w", s, err)
				}
			}
		} else if _, err := path.Match(s, ""); err != nil {
			return filePattern{}, fmt.Errorf("invalid file pattern %q: %w", s, err)
		}
	} else {
		fp.s = strings.ToLower(s)
	}
	return fp, nil
}

// newFileFilter parses spec into AND'd clauses, merging a term into the
// previous clause instead of starting a new one whenever it follows a bare
// "|" token.
func newFileFilter(spec string) (*fileFilter, error) {
	ff := &fileFilter{}
	var clause []filePattern
	or := false
	for term := range strings.FieldsSeq(spec) {
		if term == "|" {
			or = true
			continue
		}
		fp, err := newFilePattern(term)
		if err != nil {
			return nil, err
		}
		if or && len(clause) > 0 {
			clause = append(clause, fp)
		} else {
			if len(clause) > 0 {
				ff.clauses = append(ff.clauses, clause)
			}
			clause = []filePattern{fp}
		}
		or = false
	}
	if len(clause) > 0 {
		ff.clauses = append(ff.clauses, clause)
	}
	return ff, nil
}

func (fp filePattern) match(rel, lower string) bool {
	return fp.matchPositive(rel, lower) != fp.negate
}

func (fp filePattern) matchPositive(rel, lower string) bool {
	switch {
	case !fp.glob:
		return strings.Contains(lower, fp.s)
	case fp.doubleStar:
		return matchDoubleGlob(fp.s, rel)
	case strings.Contains(fp.s, "/"):
		ok, _ := path.Match(fp.s, rel)
		return ok
	default:
		ok, _ := path.Match(fp.s, path.Base(rel))
		return ok
	}
}

func (ff *fileFilter) match(rel string) bool {
	if len(ff.clauses) == 0 {
		return true
	}
	lower := strings.ToLower(rel)
	for _, clause := range ff.clauses {
		matched := false
		for _, fp := range clause {
			if fp.match(rel, lower) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

// matchDoubleGlob matches a glob pattern containing ** against a slash-
// separated path. ** matches zero or more complete path segments.
func matchDoubleGlob(pattern, name string) bool {
	ok, _ := matchSegs(strings.Split(pattern, "/"), strings.Split(name, "/"))
	return ok
}

func matchSegs(pat, name []string) (bool, error) {
	for len(pat) > 0 && len(name) > 0 {
		if pat[0] == "**" {
			// try consuming zero segments
			if ok, err := matchSegs(pat[1:], name); ok || err != nil {
				return ok, err
			}
			// try consuming one segment and repeat
			return matchSegs(pat, name[1:])
		}
		ok, err := path.Match(pat[0], name[0])
		if err != nil || !ok {
			return false, err
		}
		pat, name = pat[1:], name[1:]
	}
	// consume any trailing ** segments
	for len(pat) > 0 && pat[0] == "**" {
		pat = pat[1:]
	}
	return len(pat) == 0 && len(name) == 0, nil
}
