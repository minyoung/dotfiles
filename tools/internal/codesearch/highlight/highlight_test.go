package highlight

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadGo(t *testing.T) {
	src := "package main\n\n/* multi\nline */\nfunc main() {\n\tprintln(\"hi\")\n}\n"
	p := write(t, "x.go", src)

	f, err := NewLoader("monokai").Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !f.Highlighted {
		t.Error("expected highlighted output")
	}
	if want := strings.Count(src, "\n"); len(f.Lines) != want {
		t.Errorf("got %d lines, want %d", len(f.Lines), want)
	}
	for i, l := range f.Lines {
		if strings.ContainsAny(l, "\n\r\t") {
			t.Errorf("line %d contains control chars: %q", i+1, l)
		}
	}
	if !strings.Contains(f.Lines[0], "\x1b[") {
		t.Errorf("no ANSI in %q", f.Lines[0])
	}
}

func TestLoadPlainAndSanitize(t *testing.T) {
	p := write(t, "notes.unknownext", "a\x1b[31mred\nb\tc\r\n")
	f, err := NewLoader("monokai").Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsRune(strings.Join(f.Lines, ""), 0x1b) && !f.Highlighted {
		t.Errorf("escape leaked into plain output: %q", f.Lines)
	}
	if len(f.Lines) != 2 || !strings.Contains(f.Lines[1], "b    c") {
		t.Errorf("unexpected lines %q", f.Lines)
	}
}

func TestLoadErrors(t *testing.T) {
	l := NewLoader("nonexistent-style")
	if _, err := l.Load(write(t, "b.bin", "ab\x00cd")); !errors.Is(err, ErrBinary) {
		t.Errorf("binary: got %v", err)
	}
	if _, err := l.Load(t.TempDir()); !errors.Is(err, ErrDir) {
		t.Errorf("dir: got %v", err)
	}
	if _, err := l.Load("/no/such/file"); err == nil {
		t.Error("missing file: expected error")
	}
}

func TestCache(t *testing.T) {
	l := NewLoader("monokai")
	p := write(t, "c.go", "package c\n")
	a, _ := l.Load(p)
	b, _ := l.Load(p)
	if a != b {
		t.Error("expected cached *File")
	}
}
