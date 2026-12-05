package main

import (
	"io"
	"regexp"
	"strings"

	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/workspace"
)

// hintRe finds the start of a suggested command in a message: hints are
// always backquoted, `enver <verb> …`, and carry no flags of their own.
var hintRe = regexp.MustCompile("`enver ([a-z][a-z-]*)([ `])")

// withHintFlags inserts flags right after the verb of every hint in s, so a
// suggestion reproduces the view the invocation was in. A hint that already
// carries them is left alone.
func withHintFlags(s, flags string) string {
	if flags == "" || !strings.Contains(s, "`enver ") {
		return s
	}
	var b strings.Builder
	last := 0
	for _, loc := range hintRe.FindAllStringSubmatchIndex(s, -1) {
		verbEnd := loc[3]
		b.WriteString(s[last:verbEnd])
		if !strings.HasPrefix(s[verbEnd:], " "+flags) {
			b.WriteString(" " + flags)
		}
		last = verbEnd
	}
	b.WriteString(s[last:])
	return b.String()
}

// hint renders a command-line suggestion with the session's flags.
func hint(ws *workspace.Workspace, verb string, args ...string) string {
	return strings.Trim(withHintFlags("`"+config.HintCommand(verb, args...)+"`", hintFlagsFor(ws)), "`")
}

// hintWriter applies withHintFlags to everything a command prints. Commands
// print whole lines, so a hint never straddles two writes.
type hintWriter struct {
	w     io.Writer
	flags string
}

func (h hintWriter) Write(p []byte) (int, error) {
	if _, err := io.WriteString(h.w, withHintFlags(string(p), h.flags)); err != nil {
		return 0, err
	}
	return len(p), nil
}
