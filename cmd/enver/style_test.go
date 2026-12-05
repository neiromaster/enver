package main

import (
	"io"
	"testing"
)

// TestColorEnabled pins the color gate: styling is emitted only onto a
// terminal, and never under NO_COLOR (https://no-color.org, empty string
// counts as absent) or TERM=dumb.
func TestColorEnabled(t *testing.T) {
	en := newCLI()
	orig := en.writerIsTTY
	t.Cleanup(func() { en.writerIsTTY = orig })

	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	en.writerIsTTY = func(io.Writer) bool { return true }
	if !en.colorEnabled(io.Discard) {
		t.Error("empty NO_COLOR on a terminal must keep color enabled")
	}

	t.Setenv("NO_COLOR", "1")
	if en.colorEnabled(io.Discard) {
		t.Error("NO_COLOR set but colorEnabled() = true")
	}

	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "dumb")
	if en.colorEnabled(io.Discard) {
		t.Error("TERM=dumb but colorEnabled() = true")
	}

	t.Setenv("TERM", "xterm-256color")
	en.writerIsTTY = func(io.Writer) bool { return false }
	if en.colorEnabled(io.Discard) {
		t.Error("destination is not a terminal but colorEnabled() = true")
	}
}
