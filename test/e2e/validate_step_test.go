package e2e

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// A finding of the validate report whose next step is a command takes two
// lines, the way a refusal does: the fact on the report line, then the
// command on a line of its own. Spelled inside the report line, a command
// cannot be told from the words around it, and the flags of the session reach
// it only where the shell that knows them puts them.

// unpulledConfig declares a remote and a profile that extends a profile of
// it, so the report names the pull that supplies the missing parent.
const unpulledConfig = "profiles:\n  dev:\n    extends: [team/base]\nremotes:\n  team:\n    url: https://example.invalid/team.git\n"

// readableConfig marks a value and leaves it plaintext: a file others can
// read that holds it is a warning.
const readableConfig = "profiles:\n  dev:\n    env:\n      ~TOKEN: plain\n"

// danglingParent is the report line of a profile whose parent lives in a
// remote whose content was never pulled.
const danglingParent = "global: error: dev: extends \"team/base\" which does not exist (remote \"team\" is declared but its content is not pulled)\n"

// TestValidatePutsThePullOfAMissingParentOnItsOwnLine: the merged report
// states the dangling parent on its line and the pull beneath it.
func TestValidatePutsThePullOfAMissingParentOnItsOwnLine(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal(unpulledConfig)
	r := s.run("validate")
	want := danglingParent + "  hint: enver pull team\n"
	if r.ExitCode != 3 || r.Stdout != want || r.Stderr != "enver: config has errors\n" {
		t.Fatalf("validate: exit %d\nstdout:\n%s\nstderr:\n%s\nwant:\n%s", r.ExitCode, r.Stdout, r.Stderr, want)
	}
}

// TestValidateStepRepeatsTheFlagsOfTheSession: the command on its own line
// is one to copy, so it carries the flags the run was started with.
func TestValidateStepRepeatsTheFlagsOfTheSession(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal(unpulledConfig)
	r := s.run("--config", s.configPath(), "validate")
	if r.ExitCode != 3 {
		t.Fatalf("validate: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if !strings.Contains(r.Stdout, danglingParent) {
		t.Fatalf("the report must state the dangling parent as it is:\nstdout:\n%s", r.Stdout)
	}
	want := "  hint: enver pull --config " + s.configPath() + " team\n"
	if !strings.Contains(r.Stdout, want) {
		t.Fatalf("the step must repeat the flag of the session:\nstdout:\n%s\nwant a line:\n%s", r.Stdout, want)
	}
	if strings.Contains(r.Stdout, "`") {
		t.Fatalf("a command step is spelled ready to copy, not in backquotes:\n%s", r.Stdout)
	}
}

// readableConfigWithSpace writes a config that holds a space in its path and
// leaves it readable by others.
func readableConfigWithSpace(t *testing.T, s *sandbox) string {
	t.Helper()
	path := filepath.Join(s.project, "with space", "config.yaml")
	s.writeFile(path, readableConfig)
	if err := os.Chmod(path, 0o644); err != nil { //nolint:gosec // the case under test is a file others can read
		t.Fatal(err)
	}
	return path
}

// TestValidateQuotesThePathOfBothCommandsOfTheFileModeStep: the file-mode
// warning offers two commands, and a path that holds a space is quoted in
// both. It used to be quoted in the second alone.
func TestValidateQuotesThePathOfBothCommandsOfTheFileModeStep(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("mode bits say nothing about access on Windows, so the file-mode warning is never reported there")
	}
	s := newSandbox(t)
	path := readableConfigWithSpace(t, s)
	r := s.run("--config", path, "validate")
	if r.ExitCode != 0 {
		t.Fatalf("validate: exit %d\nstdout:\n%s\nstderr:\n%s", r.ExitCode, r.Stdout, r.Stderr)
	}
	// The report also warns about the marked value that is still plaintext;
	// this test is about the two lines of the file-mode warning. The encrypt
	// is the one that writes this file: the file is the global one here, so
	// the command carries -g; without it the command would write the local
	// file and leave this one as it is.
	want := "global: warning: " + path + " is readable by other users (mode 0644) and holds plaintext secrets\n" +
		"  hint: run chmod 600 \"" + path + "\", or enver encrypt --config \"" + path + "\" -g\n"
	if !strings.Contains(r.Stdout, want) {
		t.Fatalf("stdout:\n%s\nwant these two lines in it:\n%s", r.Stdout, want)
	}
	if strings.Contains(r.Stdout, "chmod 600 "+path+",") {
		t.Fatalf("the path of the chmod command must be quoted, or the copy addresses other files:\n%s", r.Stdout)
	}
}
