package search

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func collect(t *testing.T, q Query) []Match {
	t.Helper()
	ch, err := NewNative().Search(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	var out []Match
	for m := range ch {
		out = append(out, m)
	}
	return out
}

func keys(ms []Match) []string {
	var out []string
	for _, m := range ms {
		out = append(out, fmt.Sprintf("%s:%d", m.Path, m.Line))
	}
	return out
}

func TestSearch(t *testing.T) {
	root := writeTree(t, map[string]string{
		"a.go":             "package a\nfunc Foo() {}\nfunc foo() {}\n",
		"sub/b.go":         "// FOO\nvar x = 1\n",
		"sub/c.txt":        "foo bar\n",
		".hidden/d.go":     "foo\n",
		".dotfile":         "foo\n",
		"bin.dat":          "foo\x00bar",
		"build/out.go":     "foo\n",
		"ignored.log":      "foo\n",
		".gitignore":       "build/\n*.log\n",
		"sub/deep/e.go":    "regex123 foo\n",
		".git/config":      "foo\n",
		"node/notes.txt":   "nothing here\n",
		"two_hits_line.go": "foo foo\n",
	})

	tests := []struct {
		name string
		q    Query
		want []string
	}{
		{
			name: "literal case-insensitive",
			q:    Query{Text: "foo"},
			want: []string{"a.go:2", "a.go:3", "sub/b.go:1", "sub/c.txt:1", "sub/deep/e.go:1", "two_hits_line.go:1"},
		},
		{
			name: "case sensitive",
			q:    Query{Text: "foo", CaseSensitive: true},
			want: []string{"a.go:3", "sub/c.txt:1", "sub/deep/e.go:1", "two_hits_line.go:1"},
		},
		{
			name: "regex",
			q:    Query{Text: `regex\d+`, Regex: true},
			want: []string{"sub/deep/e.go:1"},
		},
		{
			name: "literal is not regex",
			q:    Query{Text: `regex\d+`},
			want: nil,
		},
		{
			name: "hidden included, .git and gitignored still skipped",
			q:    Query{Text: "foo", Hidden: true, FilePattern: "*.go"},
			want: []string{".hidden/d.go:1", "a.go:2", "a.go:3", "sub/b.go:1", "sub/deep/e.go:1", "two_hits_line.go:1"},
		},
		{
			name: "glob on base name",
			q:    Query{Text: "foo", FilePattern: "*.txt"},
			want: []string{"sub/c.txt:1"},
		},
		{
			name: "pipe is OR",
			q:    Query{Text: "foo", FilePattern: "*.txt | b.go"},
			want: []string{"sub/b.go:1", "sub/c.txt:1"},
		},
		{
			name: "space is AND, pipe binds tighter as OR",
			q:    Query{Text: "foo", FilePattern: "sub *.go | *.txt"},
			want: []string{"sub/b.go:1", "sub/c.txt:1", "sub/deep/e.go:1"},
		},
		{
			name: "negated glob",
			q:    Query{Text: "foo", FilePattern: "!*.go"},
			want: []string{"sub/c.txt:1"},
		},
		{
			name: "negated substring AND'd",
			q:    Query{Text: "foo", FilePattern: "*.go !deep"},
			want: []string{"a.go:2", "a.go:3", "sub/b.go:1", "two_hits_line.go:1"},
		},
		{
			name: "negated term in OR",
			q:    Query{Text: "foo", FilePattern: "sub !*.go | deep"},
			want: []string{"sub/c.txt:1", "sub/deep/e.go:1"},
		},
		{
			name: "substring on path",
			q:    Query{Text: "foo", FilePattern: "deep"},
			want: []string{"sub/deep/e.go:1"},
		},
		{
			name: "filename only",
			q:    Query{FilePattern: "*.txt"},
			want: []string{"node/notes.txt:0", "sub/c.txt:0"},
		},
		{
			name: "limit",
			q:    Query{Text: "foo", Limit: 2},
			want: []string{"a.go:2", "a.go:3"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.q.Root = root
			got := keys(collect(t, tt.q))
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got  %v\nwant %v", got, tt.want)
			}
		})
	}
}

func TestDoubleStarGlob(t *testing.T) {
	tests := []struct {
		pat  string
		path string
		want bool
	}{
		// prefix/**/*.ext
		{"common-go/**/*.proto", "common-go/api/v1/foo.proto", true},
		{"common-go/**/*.proto", "common-go/foo.proto", true}, // ** matches zero segs
		{"common-go/**/*.proto", "other/api/foo.proto", false},
		{"common-go/**/*.proto", "common-go/api/foo.go", false},

		// **/name — any depth
		{"**/*.proto", "foo.proto", true},
		{"**/*.proto", "a/b/c/foo.proto", true},
		{"**/*.proto", "a/b/c/foo.go", false},

		// single level (no **)
		{"common-go/*.proto", "common-go/foo.proto", true},
		{"common-go/*.proto", "common-go/sub/foo.proto", false}, // single * doesn't cross /

		// ** alone
		{"**", "anything/at/all.txt", true},
		{"**", "top.txt", true},

		// prefix/**/suffix
		{"a/**/z", "a/z", true},
		{"a/**/z", "a/b/z", true},
		{"a/**/z", "a/b/c/z", true},
		{"a/**/z", "b/z", false},
	}
	for _, tt := range tests {
		got := matchDoubleGlob(tt.pat, tt.path)
		if got != tt.want {
			t.Errorf("matchDoubleGlob(%q, %q) = %v, want %v", tt.pat, tt.path, got, tt.want)
		}
	}
}

func TestSearchDoubleStarFilter(t *testing.T) {
	root := writeTree(t, map[string]string{
		"common-go/pkg/foo.proto":       "syntax = \"proto3\";\n",
		"common-go/pkg/sub/bar.proto":   "syntax = \"proto3\";\n",
		"common-go/pkg/baz.go":          "package pkg\n",
		"other-service/pkg/other.proto": "syntax = \"proto3\";\n",
		"common-go/api/v2/types.proto":  "syntax = \"proto3\";\n",
	})
	tests := []struct {
		name    string
		pattern string
		want    []string
	}{
		{
			name:    "common-go/**/*.proto matches all protos under common-go",
			pattern: "common-go/**/*.proto",
			want: []string{
				"common-go/api/v2/types.proto:0",
				"common-go/pkg/foo.proto:0",
				"common-go/pkg/sub/bar.proto:0",
			},
		},
		{
			name:    "common-go/*.proto matches only direct children",
			pattern: "common-go/*.proto",
			want:    nil, // no .proto directly in common-go/
		},
		{
			name:    "**/*.proto matches all proto files",
			pattern: "**/*.proto",
			want: []string{
				"common-go/api/v2/types.proto:0",
				"common-go/pkg/foo.proto:0",
				"common-go/pkg/sub/bar.proto:0",
				"other-service/pkg/other.proto:0",
			},
		},
		{
			name:    "multiple: common-go/**/*.proto | **/*.go",
			pattern: "common-go/**/*.proto | **/*.go",
			want: []string{
				"common-go/api/v2/types.proto:0",
				"common-go/pkg/baz.go:0",
				"common-go/pkg/foo.proto:0",
				"common-go/pkg/sub/bar.proto:0",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := keys(collect(t, Query{Root: root, FilePattern: tt.pattern}))
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got  %v\nwant %v", got, tt.want)
			}
		})
	}
}

func TestSearchInvalid(t *testing.T) {
	root := t.TempDir()
	n := NewNative()
	for name, q := range map[string]Query{
		"regex":   {Root: root, Text: "(", Regex: true},
		"glob":    {Root: root, Text: "x", FilePattern: "[a"},
		"no root": {Root: filepath.Join(root, "nope"), Text: "x"},
	} {
		if _, err := n.Search(context.Background(), q); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestSearchCancel(t *testing.T) {
	files := map[string]string{}
	for i := range 500 {
		files[fmt.Sprintf("d%d/f.txt", i)] = "hello\n"
	}
	root := writeTree(t, files)

	ctx, cancel := context.WithCancel(context.Background())
	ch, err := NewNative().Search(ctx, Query{Root: root, Text: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	<-ch
	cancel()

	done := make(chan struct{})
	go func() {
		for range ch {
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("channel not closed after cancel")
	}
}
