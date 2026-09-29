package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	tea "github.com/charmbracelet/bubbletea"

	"dotfiles/internal/codesearch/highlight"
	"dotfiles/internal/codesearch/search"
	"dotfiles/internal/codesearch/ui"
)

func main() {
	style := flag.String("style", "monokai", "chroma style for the preview")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: %s [-style name] [dir]\n", filepath.Base(os.Args[0]))
		flag.PrintDefaults()
	}
	flag.Parse()

	dir := "."
	if flag.NArg() > 0 {
		dir = flag.Arg(0)
	}
	root, err := filepath.Abs(dir)
	if err != nil {
		fatal(err)
	}
	if st, err := os.Stat(root); err != nil || !st.IsDir() {
		fatal(fmt.Errorf("%s is not a directory", dir))
	}

	m := ui.New(root, search.NewNative(), highlight.NewLoader(*style))
	finalModel, err := tea.NewProgram(m, tea.WithAltScreen()).Run()
	if err != nil {
		fatal(err)
	}

	if args := finalModel.(*ui.Model).PendingEditor(); args != nil {
		path, err := exec.LookPath(args[0])
		if err != nil {
			fatal(err)
		}
		if err := syscall.Exec(path, args, os.Environ()); err != nil {
			fatal(err)
		}
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "codesearch:", err)
	os.Exit(1)
}
