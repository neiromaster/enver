package e2e

import (
	"strings"
	"testing"
)

// TestNoArgsOutsideATerminalPrintsHelp pins that a bare enver whose output is
// not a terminal stays what it was: the root help, exit 0, nothing read.
func TestNoArgsOutsideATerminalPrintsHelp(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal("profiles:\n  work:\n    env:\n      A: \"1\"\n")
	r := s.run()
	if r.ExitCode != 0 {
		t.Fatalf("enver with no args: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	for _, want := range []string{"Usage:\n  enver [flags]\n  enver [command]", "Run:\n  current", "Other:\n  completion"} {
		if !strings.Contains(r.Stdout, want) {
			t.Fatalf("bare enver outside a terminal must print the help, missing %q:\n%s", want, r.Stdout)
		}
	}
	if strings.Contains(r.Stdout, "enver --help for every command") {
		t.Fatalf("bare enver outside a terminal printed the status instead of the help:\n%s", r.Stdout)
	}
	if r.Stderr != "" {
		t.Fatalf("bare enver outside a terminal: stderr = %q", r.Stderr)
	}
}
