package e2e

import "testing"

// olderV2 is a value in a format of a release older than the retired one.
// Nothing reads it now, and no release that reads it writes enc:v4.
const olderV2 = "enc:v2:AAAAAAAAAAAAAAAAAAAAAA=="

const (
	olderFact = `unsupported encrypted value "enc:v2:"` + "\n"
	olderStep = "  hint: run enver decrypt with a release that reads that format, then enver encrypt with this build\n"
)

// TestOlderValueStatesTheStepOnItsOwnLine pins the refusal of a value in an
// older format across the commands that resolve a profile: the fact on one
// line, then the two steps that work on a line of their own.
func TestOlderValueStatesTheStepOnItsOwnLine(t *testing.T) {
	for _, c := range []struct {
		what   string
		args   []string
		prefix string
	}{
		{"show", []string{"show", "work"}, "enver: "},
		{"export", []string{"export", "work"}, "enver: "},
		{"dotenv", []string{"dotenv", "work"}, "enver: "},
		{"encrypt", []string{"encrypt"}, "enver: "},
		{"decrypt", []string{"decrypt"}, "enver: "},
		{"x", []string{"x", "work", "--", enverBin, "list"}, "enver x: "},
	} {
		s := newSandbox(t)
		s.writeGlobal("profiles:\n  work:\n    env:\n      TOKEN: \"" + olderV2 + "\"\n")
		r := s.run(c.args...)
		if r.ExitCode != 3 {
			t.Errorf("%s: exit %d, want 3; stderr: %s", c.what, r.ExitCode, r.Stderr)
		}
		if got, want := r.Stderr, c.prefix+olderFact+olderStep; got != want {
			t.Errorf("%s: stderr = %q, want %q", c.what, got, want)
		}
		if r.Stdout != "" {
			t.Errorf("%s: stdout must stay empty on a refusal: %q", c.what, r.Stdout)
		}
	}
}

// TestValidateKeepsTheStepOfAnOlderValueOnItsReportLine pins the report of
// the merged config: the next step is a sentence of two steps, so it follows
// the fact on that same line. Only a step that is one command gets a line of
// its own.
func TestValidateKeepsTheStepOfAnOlderValueOnItsReportLine(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal("profiles:\n  work:\n    env:\n      TOKEN: \"" + olderV2 + "\"\n")
	r := s.run("validate")
	if r.ExitCode != 3 {
		t.Fatalf("validate: exit %d, want 3; stderr: %s", r.ExitCode, r.Stderr)
	}
	if got, want := r.Stdout, `global: error: work: "TOKEN": unsupported encrypted value "enc:v2:"; run enver decrypt with a release that reads that format, then enver encrypt with this build`+"\n"; got != want {
		t.Errorf("validate: stdout = %q, want %q", got, want)
	}
	if got, want := r.Stderr, "enver: config has errors\n"; got != want {
		t.Errorf("validate: stderr = %q, want %q", got, want)
	}
}
