package e2e

import (
	"path/filepath"
	"testing"
)

// TestNoDefaultStatesTheStepOnItsOwnLine pins the refusal of the commands
// that fall back to the default profile when none is set: the fact on one
// line, then the command that sets the default on its own. The step is one
// command, so it repeats the flags of the session after its verb: pasted
// back into the shell the run was typed in, it edits the same config.
func TestNoDefaultStatesTheStepOnItsOwnLine(t *testing.T) {
	const step = "  hint: enver default <profile>\n"
	for _, c := range []struct {
		what string
		args []string
		fact string
	}{
		{"default", []string{"default"}, "enver: no default profile set\n"},
		{"show", []string{"show"}, "enver: no profile specified and no default set in config\n"},
		{"export", []string{"export"}, "enver: no profile specified and no default set in config\n"},
		{"dotenv", []string{"dotenv"}, "enver: no profile specified and no default set in config\n"},
		// A refusal raised before the child starts is printed under the name of
		// the command that runs a child. A command has to follow the dash, or
		// the run line is refused as usage before any profile is chosen; the
		// child never runs, and a child that did would print its listing on
		// stdout.
		{"x", []string{"x", "--", enverBin, "list"}, "enver x: no profile specified and no default set in config\n"},
	} {
		s := newSandbox(t)
		s.writeGlobal("profiles:\n  p:\n    env:\n      A: \"1\"\n")
		r := s.run(c.args...)
		if r.ExitCode != 3 {
			t.Errorf("%s: exit %d, want 3; stderr: %s", c.what, r.ExitCode, r.Stderr)
		}
		if got, want := r.Stderr, c.fact+step; got != want {
			t.Errorf("%s: stderr = %q, want %q", c.what, got, want)
		}
		if r.Stdout != "" {
			t.Errorf("%s: stdout must stay empty on a refusal: %q", c.what, r.Stdout)
		}
	}
}

// TestNoDefaultStepRepeatsTheFlagsOfTheSession pins the step under the flags
// that move the config: each one appears right after the verb, so following
// the step stays on the config the run read. Under --file the commands state
// their own facts, so show and default are both run there.
func TestNoDefaultStepRepeatsTheFlagsOfTheSession(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal("profiles:\n  p:\n    env:\n      A: \"1\"\n")
	for _, c := range []struct {
		what string
		args []string
		want string
	}{
		{"--config", []string{"--config", s.configPath(), "show"},
			"enver: no profile specified and no default set in config\n  hint: enver default --config " + s.configPath() + " <profile>\n"},
		{"--chdir", []string{"--chdir", s.project, "show"},
			"enver: no profile specified and no default set in config\n  hint: enver default --chdir " + s.project + " <profile>\n"},
	} {
		r := s.run(c.args...)
		if r.ExitCode != 3 {
			t.Errorf("%s: exit %d, want 3; stderr: %s", c.what, r.ExitCode, r.Stderr)
		}
		if got := r.Stderr; got != c.want {
			t.Errorf("%s: stderr = %q, want %q", c.what, got, c.want)
		}
	}

	// --chdir before the relative --file is the order a replay from the
	// original directory needs: the file is read under the directory again.
	s2 := newSandbox(t)
	team := filepath.Join(s2.project, "sub", "team.yaml")
	s2.writeFile(team, "profiles:\n  dev:\n    env:\n      K: v\n")
	for _, c := range []struct {
		what string
		args []string
		want string
	}{
		{"--chdir and --file, show", []string{"--chdir", "sub", "--file", "team.yaml", "show"},
			"enver: no profile specified and no default set in config\n  hint: enver default --chdir sub --file team.yaml <profile>\n"},
		{"--chdir and --file, default", []string{"--chdir", "sub", "--file", "team.yaml", "default"},
			"enver: no default profile set\n  hint: enver default --chdir sub --file team.yaml <profile>\n"},
	} {
		r := s2.run(c.args...)
		if r.ExitCode != 3 {
			t.Errorf("%s: exit %d, want 3; stderr: %s", c.what, r.ExitCode, r.Stderr)
		}
		if got := r.Stderr; got != c.want {
			t.Errorf("%s: stderr = %q, want %q", c.what, got, c.want)
		}
	}
}
