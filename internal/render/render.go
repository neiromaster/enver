// Package render is the one place text reaches the user: errors, warnings
// and the command lines a hint suggests. Everything printed here has its
// control and format characters escaped, so a name read from a file cannot
// drive the terminal it is shown on.
package render

import (
	"errors"
	"fmt"
	"io"
	"runtime"
	"strconv"
	"strings"
	"unicode"

	"github.com/neiromaster/enver/internal/apperr"
)

// Session is the set of global flags a command was started with. A hint that
// suggests a command repeats them, so the suggestion sees the same config as
// the run that failed.
type Session struct {
	Chdir  string
	Config string
	File   string
	Key    string
}

// Error prints a refusal: the fact on one line under prefix, then the next
// step on its own line when the error carries one. Nothing else of the error
// is printed; the cause stays out of it.
func Error(w io.Writer, err error, prefix string, session ...Session) {
	s := firstSession(session)
	var typed *apperr.Error
	if errors.As(err, &typed) && !typed.Hint.IsZero() {
		Fprintln(w, prefix+": "+err.Error())
		Fprintln(w, "  hint: "+nextStep(typed.Hint, s))
		return
	}
	Fprintln(w, prefix+": "+err.Error())
}

// Warning prints an advisory: the same two lines as Error, under the word
// warning.
func Warning(w io.Writer, text string, session Session, hint *apperr.Hint) {
	Fprintln(w, "warning: "+text)
	if hint != nil && !hint.IsZero() {
		Fprintln(w, "  hint: "+nextStep(*hint, session))
	}
}

// Command is the line a hint suggests, ready to be copied into a shell: the
// flags of the session right after the verb, then the arguments.
func Command(cmd *apperr.Command, session Session) string {
	parts := []string{"enver", cmd.Verb}
	parts = append(parts, sessionFlags(session)...)
	parts = append(parts, cmd.Args...)
	return strings.Join(parts, " ")
}

// Fprintln prints one line through the sanitizer: every control and format
// character is shown as its escape, so a line break inside a value cannot
// start a line of its own.
func Fprintln(w io.Writer, text string) {
	_, _ = io.WriteString(w, Text(text)+"\n")
}

// Text escapes every control and format character in s. Newlines are
// escaped too: it is for one line.
func Text(s string) string {
	return escape(s, false)
}

// TextLines is Text for a block of lines: a newline stays a newline, since
// it is structure the caller asked for, and every other control or format
// character is escaped.
func TextLines(s string) string {
	return escape(s, true)
}

func escape(s string, keepLines bool) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n' && keepLines:
			b.WriteRune(r)
		case r == '\t' && keepLines:
			b.WriteRune(r)
		case isControl(r):
			b.WriteString(escapeRune(r))
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func isControl(r rune) bool {
	return unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
}

func escapeRune(r rune) string {
	if r < 0x80 {
		return fmt.Sprintf(`\x%02x`, r)
	}
	return fmt.Sprintf(`\u%04x`, r)
}

func firstSession(list []Session) Session {
	if len(list) > 0 {
		return list[0]
	}
	return Session{}
}

// nextStep is the second line of a hint: the command when it is one, the
// sentence as it is otherwise.
func nextStep(h apperr.Hint, session Session) string {
	if h.Run != nil {
		return Command(h.Run, session)
	}
	return h.Text
}

func sessionFlags(s Session) []string {
	var parts []string
	for _, f := range []struct {
		name  string
		value string
	}{
		{"--chdir", s.Chdir},
		{"--config", s.Config},
		{"--file", s.File},
		{"--key", s.Key},
	} {
		if f.value != "" {
			parts = append(parts, f.name+" "+quotePath(f.value))
		}
	}
	return parts
}

// quotePath spells a path inside a suggested command: quoted only when it
// contains whitespace, so the common case stays bare. Backslash is a literal
// in cmd.exe, PowerShell and Go's own Windows argv parsing, so a Windows
// path goes into the hint verbatim inside plain quotes, except that its
// trailing separator run doubles: one backslash before the closing quote
// escapes that quote under the Windows argv rules and the argument would
// swallow the rest of the line. strconv.Quote stays for POSIX shells.
func quotePath(p string) string {
	if strings.IndexFunc(p, unicode.IsSpace) < 0 {
		return p
	}
	if runtime.GOOS == "windows" {
		trimmed := strings.TrimRight(p, `\`)
		return `"` + p + strings.Repeat(`\`, len(p)-len(trimmed)) + `"`
	}
	return strconv.Quote(p)
}
