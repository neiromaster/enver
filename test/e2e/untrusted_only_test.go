package e2e

import (
	"strings"
	"testing"
)

// A profile that only an untrusted local file defines is refused with the
// command that lets the file load, as its next step, on a line of its own.
// Nothing else is suggested: a profile that loads may be close to the name,
// but it is not what the reader asked for.
const untrustedOnlyFact = "profile \"mine\" not found"

func untrustedOnlySandbox(t *testing.T) *sandbox {
	t.Helper()
	s := newSandbox(t)
	s.writeGlobal("profiles:\n  miner:\n    env:\n      A: \"1\"\n")
	s.writeLocalUntrusted("profiles:\n  mine:\n    env:\n      B: \"2\"\n")
	return s
}

// untrustedOnlyNotice is what a load says of the file it skipped, printed
// before the refusal: the same two lines for every command, so the refusal is
// what each scene is compared on apart from it.
const untrustedOnlyNotice = "enver: ignoring untrusted ./.enver.yaml (never allowed)\n  hint: enver allow\n"

func TestUntrustedOnlyProfileStatesTheStepOnItsOwnLine(t *testing.T) {
	s := untrustedOnlySandbox(t)

	r := s.run("show", "mine")
	if r.ExitCode != 3 || r.Stdout != "" {
		t.Fatalf("show: exit %d, stdout %q, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
	if want := untrustedOnlyNotice + "enver: " + untrustedOnlyFact + "\n  hint: enver allow\n"; r.Stderr != want {
		t.Fatalf("show: stderr %q, want %q", r.Stderr, want)
	}

	r = s.run("x", "mine", "--", enverBin, "list")
	if r.ExitCode != 3 || r.Stdout != "" {
		t.Fatalf("x: exit %d, stdout %q, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
	if want := untrustedOnlyNotice + "enver x: " + untrustedOnlyFact + "\n  hint: enver allow\n"; r.Stderr != want {
		t.Fatalf("x: stderr %q, want %q", r.Stderr, want)
	}
}

func TestUntrustedOnlyProfileStepRepeatsTheFlagsOfTheSession(t *testing.T) {
	s := untrustedOnlySandbox(t)

	r := s.run("--config", s.configPath(), "show", "mine")
	want := "enver: ignoring untrusted ./.enver.yaml (never allowed)\n  hint: enver allow --config " + s.configPath() + "\n" +
		"enver: " + untrustedOnlyFact + "\n  hint: enver allow --config " + s.configPath() + "\n"
	if r.ExitCode != 3 || r.Stderr != want {
		t.Fatalf("show: exit %d, stderr %q", r.ExitCode, r.Stderr)
	}
}

func TestUntrustedOnlyProfileStepIsFollowedWordForWord(t *testing.T) {
	s := untrustedOnlySandbox(t)

	if r := s.run("allow"); r.ExitCode != 0 {
		t.Fatalf("allow: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	r := s.run("show", "mine")
	if r.ExitCode != 0 || !strings.Contains(r.Stdout, "B=2") || strings.Contains(r.Stderr, "not found") {
		t.Fatalf("after allow the profile must load: exit %d, stdout %q, stderr %q", r.ExitCode, r.Stdout, r.Stderr)
	}
}
