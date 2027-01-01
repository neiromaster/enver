// Package ui provides interactive terminal prompts built on charm.land/bubbletea/v2
// for enver's human-facing commands. All prompts are interactive (TTY) only.
package ui

import "github.com/neiromaster/enver/internal/model"

// EnvEntry is one environment variable as collected or edited interactively.
type EnvEntry struct {
	Restriction model.Restriction
	Key         string
	Value       string
	Comment     string
	// Secret reports that the entry carries the secret mark. Key stays the
	// runtime name: the mark is file syntax, never part of the name.
	Secret bool
	// Encrypted reports that the entry's value is sealed at rest. The editor
	// loads such a value decrypted for the card and seals it again on save; no
	// text field can express the state, so it rides along like Secret.
	Encrypted bool
}

// Option is one selectable item in a Select prompt.
type Option struct {
	Value string
	Label string
	Icon  string
	// Action marks a command row (e.g. Back) rather than a selectable choice. In
	// a multi-select it renders without a checkbox, is never toggled (nor affected
	// by select-all), and pressing Enter on it aborts the session, so a command
	// such as Back can cancel without touching the checked set.
	Action bool
	// Dim renders the whole row faded (faint) while keeping it selectable: the
	// state that dimming stands for must stay visible, just not shout. The
	// cursor row ignores Dim so navigation stays crisp.
	Dim       bool
	Separator bool
	// Hotkeys are keys that pick this row on their own in a single-choice
	// menu, each naming the act it asks for. They act on the cursor row only,
	// never in a multi-select, and are plain filter text while the filter is
	// being typed.
	Hotkeys []Hotkey
	// Hint is shown beside the label while the cursor is on this row, so a row
	// can say what Enter and its hotkeys do there without touching the help
	// line.
	Hint string
}

// Hotkey is one key that acts on a menu row from the prompt itself instead of
// through Enter. Label is the word the row's hint shows beside the key.
type Hotkey struct {
	Key   string
	Label string
}

func Separator() Option { return Option{Separator: true} }
