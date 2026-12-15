package e2e

import (
	"path/filepath"
	"strings"
	"testing"
)

// A write to a local file the user has not allowed is refused with the fact
// on one line and what to do about it on the next: a sentence, since it is
// review first and then a command. A sentence repeats no global flags.
func untrustedWriteSandbox(t *testing.T) *sandbox {
	t.Helper()
	s := newSandbox(t)
	s.writeGlobal(trustGlobal)
	s.writeLocalUntrusted(trustLocal)
	s.writeFile(filepath.Join(s.project, "in.env"), "B=2\n")
	return s
}

// untrustedWriteNotice is what a load says of the file it skipped, printed
// before the refusal.
const untrustedWriteNotice = "enver: ignoring untrusted ./.enver.yaml (never allowed)\n  hint: enver allow\n"

// untrustedWriteRefusal is the refusal itself.
const untrustedWriteRefusal = "enver: ./.enver.yaml is not trusted, so enver will not write to it\n  hint: review it, then run enver allow\n"

func TestUntrustedWriteStatesTheStepOnItsOwnLine(t *testing.T) {
	s := untrustedWriteSandbox(t)

	r := s.run("import", "--local", "in.env", "mine")
	if r.ExitCode != 3 || r.Stdout != "" {
		t.Fatalf("import --local: exit %d, stdout %q, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
	if want := untrustedWriteNotice + untrustedWriteRefusal; r.Stderr != want {
		t.Fatalf("import --local: stderr %q, want %q", r.Stderr, want)
	}
	if got := s.readLocal(); got != trustLocal {
		t.Fatalf("the refused write changed the file:\n%s", got)
	}
}

func TestUntrustedWriteStepRepeatsNoFlagsOfTheSession(t *testing.T) {
	s := untrustedWriteSandbox(t)

	r := s.run("--config", s.configPath(), "import", "--local", "in.env", "mine")
	notice := "enver: ignoring untrusted ./.enver.yaml (never allowed)\n  hint: enver allow --config " + s.configPath() + "\n"
	if r.ExitCode != 3 || r.Stderr != notice+untrustedWriteRefusal {
		t.Fatalf("import --local: exit %d, stderr %q, want the notice with the flag, then %q", r.ExitCode, r.Stderr, untrustedWriteRefusal)
	}
}

func TestUntrustedWriteStepIsFollowedWordForWord(t *testing.T) {
	s := untrustedWriteSandbox(t)

	r := s.run("import", "--local", "in.env", "mine")
	if r.ExitCode != 3 || !strings.Contains(r.Stderr, "review it, then run enver allow") {
		t.Fatalf("import --local: exit %d, stderr %q", r.ExitCode, r.Stderr)
	}
	if r := s.run("allow"); r.ExitCode != 0 {
		t.Fatalf("allow: exit %d, stderr %s", r.ExitCode, r.Stderr)
	}
	if r := s.run("import", "--local", "in.env", "mine"); r.ExitCode != 0 {
		t.Fatalf("import --local after allow: exit %d, stderr %s", r.ExitCode, r.Stderr)
	}
	if got := s.readLocal(); !strings.Contains(got, "B: \"2\"") {
		t.Fatalf("the write after allow did not land:\n%s", got)
	}
}
