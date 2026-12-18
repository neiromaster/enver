// Package render is the one place text reaches the user: errors, warnings
// and the command lines a hint suggests. Everything printed here has its
// control and format characters escaped, so a name read from a file cannot
// drive the terminal it is shown on.
package render

import (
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
// step on its own line when the error carries one, whether the step was
// attached here or stated by the layer that raised the refusal. Nothing else
// of the error is printed; the cause stays out of it.
func Error(w io.Writer, err error, prefix string, session ...Session) {
	s := firstSession(session)
	if hint, ok := apperr.HintOf(err); ok {
		Fprintln(w, prefix+": "+err.Error())
		Fprintln(w, "  hint: "+Step(hint, s))
		return
	}
	Fprintln(w, prefix+": "+err.Error())
}

// Note prints a note that is not a failure: the text on one line under
// prefix, then the next step on its own line when there is one — the same two
// lines a refusal and a warning get, under the word the caller gives.
func Note(w io.Writer, prefix, text string, session Session, hint *apperr.Hint) {
	Fprintln(w, prefix+" "+text)
	if hint != nil && !hint.IsZero() {
		Fprintln(w, "  hint: "+Step(*hint, session))
	}
}

// Warning prints an advisory under the word warning: the text on one line,
// then the next step on its own line when there is one.
func Warning(w io.Writer, text string, session Session, hint *apperr.Hint) {
	Note(w, "warning:", text, session, hint)
}

// Command is the line a hint suggests, ready to be copied into a shell. A
// command of enver carries the flags of the session right after the verb,
// then the arguments; the arguments are a sample, a placeholder or a plain
// name, and are spelled as written. A command that names a file of its own
// states it in place of the session's file, so the line leads to the file the
// step is about. A command of another program is its name and its arguments,
// each spelled by Word: such a command carries what it acts on, a path most
// often, and gets none of the flags of the session, which are enver's.
func Command(cmd *apperr.Command, session Session) string {
	if cmd.Program != "" {
		words := []string{cmd.Program}
		for _, arg := range cmd.Args {
			words = append(words, Word(arg))
		}
		return strings.Join(words, " ")
	}
	if cmd.File != "" {
		session.File = cmd.File
	}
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

// Step is the text of the second line of a hint, for output that prints the
// line itself under a label of its own, as a report does: the command with
// the flags of the session, a choice of two commands behind run, or the
// sentence as written. Error, Note and Warning print the same text.
func Step(h apperr.Hint, session Session) string {
	switch {
	case h.Run != nil && h.Or != nil:
		return "run " + Command(h.Run, session) + ", or " + Command(h.Or, session)
	case h.Run != nil:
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
			parts = append(parts, f.name+" "+quote(f.value))
		}
	}
	return parts
}

// plainWordRune says whether a shell reads r as itself inside a bare word:
// a letter (ASCII or not), a digit, or one of the characters a path is built
// from. Everything else, whitespace and quotes included, ends the word or is
// read as something else, so a word that holds it is quoted.
func plainWordRune(r rune) bool {
	switch r {
	case '.', '-', '_', '/':
		return true
	case '\\', ':', '~':
		// Under Windows these are part of a path and are read as themselves:
		// the backslash is its separator, a colon follows the drive letter,
		// and a tilde is inside a short name. Elsewhere only a letter, a
		// digit and the four characters above go bare: a shell takes a
		// backslash as an escape and drops it, and a tilde at the start of
		// a word as the name of a home directory.
		return runtime.GOOS == "windows"
	}
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

// Word spells one argument of a suggested command for the shell that reads
// it: bare when every character of it is read as itself, quoted otherwise. A
// command the line spells without Command, such as chmod, gets its arguments
// from here, so they are quoted by the rule the flags follow.
func Word(value string) string {
	if value == "" {
		// An empty word would vanish on the way through a shell: the
		// argument has to reach the command.
		return `""`
	}
	return quote(value)
}

// quote spells the value of a flag inside a suggested command: bare when
// every character of it is read as itself, quoted otherwise, so the line
// copied into a shell passes the value that was typed. strconv.Quote is the
// form for POSIX shells.
func quote(value string) string {
	if strings.IndexFunc(value, func(r rune) bool { return !plainWordRune(r) }) < 0 {
		return value
	}
	if runtime.GOOS == "windows" {
		return quoteWindows(value)
	}
	return strconv.Quote(value)
}

// quoteWindows is the quoted form under the Windows argv rules: the word in
// double quotes, every double quote of it escaped with a backslash, and a run
// of backslashes before a quote, or at the end of the word, doubled, because
// there a backslash is what escapes the next character. Anywhere else a
// backslash is a literal, so the separators of a path stay single.
func quoteWindows(value string) string {
	var b strings.Builder
	b.WriteString(`"`)
	slashes := 0
	for _, r := range value {
		switch r {
		case '\\':
			slashes++
		case '"':
			b.WriteString(strings.Repeat(`\`, slashes))
			slashes = 0
			b.WriteString(`\"`)
			continue
		default:
			slashes = 0
		}
		b.WriteRune(r)
	}
	b.WriteString(strings.Repeat(`\`, slashes))
	b.WriteString(`"`)
	return b.String()
}
