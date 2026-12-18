package e2e

import "testing"

// retiredV3 is a value in the format releases before enc:v4 wrote, bound to
// no key name. Nothing reads it now.
const retiredV3 = "enc:v3:argon2id:1:8:1:MDEyMzQ1Njc4OWFiY2RlZgAAAAAAAAAAAAAAAH2P1qzQWBVc8e0kGquSH9SP1VpTdBQ="

// TestRetiredValueStatesTheStepOnItsOwnLine pins the refusal of a value this
// build cannot read across the commands that resolve a profile: the fact on
// one line, then the two steps that work on a line of their own. The steps
// are two and one of them is another release, so the step is a sentence and
// repeats no flag of the session.
func TestRetiredValueStatesTheStepOnItsOwnLine(t *testing.T) {
	const fact = `unsupported encrypted value "enc:v3:"` + "\n"
	const step = "  hint: this enver version no longer reads enc:v3; run enver decrypt with an earlier release, then enver encrypt with this one\n"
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
		// A refusal raised before the child starts is printed under the name
		// of the command that runs a child. The child never runs: the value
		// is refused before the profile resolves.
		{"x", []string{"x", "work", "--", enverBin, "list"}, "enver x: "},
	} {
		s := newSandbox(t)
		s.writeGlobal("profiles:\n  work:\n    env:\n      TOKEN: \"" + retiredV3 + "\"\n")
		r := s.run(c.args...)
		if r.ExitCode != 3 {
			t.Errorf("%s: exit %d, want 3; stderr: %s", c.what, r.ExitCode, r.Stderr)
		}
		if got, want := r.Stderr, c.prefix+fact+step; got != want {
			t.Errorf("%s: stderr = %q, want %q", c.what, got, want)
		}
		if r.Stdout != "" {
			t.Errorf("%s: stdout must stay empty on a refusal: %q", c.what, r.Stdout)
		}
	}
}

// TestValidateKeepsTheStepOfARetiredValueOnItsReportLine pins the report of
// the merged config: the next step the refusal carries apart from its text is
// a sentence of two steps, so it follows the fact on that same line. Only a
// step that is one command gets a line of its own. The step is not lost with
// the two-line form of the refusals, and it names the
// release that reads the value.
func TestValidateKeepsTheStepOfARetiredValueOnItsReportLine(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal("profiles:\n  work:\n    env:\n      TOKEN: \"" + retiredV3 + "\"\n")
	r := s.run("validate")
	if r.ExitCode != 3 {
		t.Fatalf("validate: exit %d, want 3; stderr: %s", r.ExitCode, r.Stderr)
	}
	if got, want := r.Stdout, `global: error: work: "TOKEN": unsupported encrypted value "enc:v3:"; this enver version no longer reads enc:v3; run enver decrypt with an earlier release, then enver encrypt with this one`+"\n"; got != want {
		t.Errorf("validate: stdout = %q, want %q", got, want)
	}
	if got, want := r.Stderr, "enver: config has errors\n"; got != want {
		t.Errorf("validate: stderr = %q, want %q", got, want)
	}
}
