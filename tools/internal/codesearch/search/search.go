// Package search defines the search abstraction used by the UI and a native
// Go implementation of it.
package search

import "context"

// Query describes a search. If Text is empty, only file names are matched.
type Query struct {
	Root          string // directory to search
	Text          string // content to look for; empty means filename-only search
	FilePattern   string // comma-separated globs or substrings; empty matches all files
	Regex         bool   // treat Text as a regular expression
	CaseSensitive bool
	Hidden        bool // include dotfiles and dot-directories
	Limit         int  // stop after this many matches; <= 0 means unlimited
}

// Empty reports whether the query would match everything.
func (q Query) Empty() bool { return q.Text == "" && q.FilePattern == "" }

// Match is a single matching line (or a matching file when Line is 0).
type Match struct {
	Path string // relative to Query.Root
	Line int    // 1-based; 0 for filename-only matches
	Text string // the matching line, possibly truncated
}

// Searcher runs queries. Implementations must stream matches in a stable
// order (by path, then line), close the channel when finished or when ctx is
// cancelled, and return an error synchronously for invalid queries.
type Searcher interface {
	Search(ctx context.Context, q Query) (<-chan Match, error)
}
