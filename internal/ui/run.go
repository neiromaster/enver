package ui

import (
	"errors"
	"os"

	tea "charm.land/bubbletea/v2"
	"golang.org/x/term"
)

var ErrCanceled = errors.New("canceled")

// Interactive reports whether stdin is a terminal a prompt can read from.
func Interactive() bool {
	return term.IsTerminal(int(os.Stdin.Fd()))
}

func run(m tea.Model) (tea.Model, error) {
	if !Interactive() {
		return m, errors.New("interactive prompt requires a terminal")
	}
	// Prompts render on stderr, matching Password: stdout must stay clean for
	// redirects (`enver rename p > log` captures neither frames nor the raw-
	// mode escape sequences), while the terminal still shows the prompt.
	// Each prompt is its own tea.Program, whose last frame stays on screen
	// after exit. Without a gap, successive prompts (e.g. edit → pick profile
	// → edit variable) merge into one block. Print a blank line first to
	// separate them.
	_, _ = os.Stderr.WriteString("\n")
	out, err := tea.NewProgram(m, tea.WithOutput(os.Stderr)).Run()
	if err != nil {
		return m, err
	}
	if c, ok := out.(interface{ Canceled() bool }); ok && c.Canceled() {
		return out, ErrCanceled
	}
	return out, nil
}
