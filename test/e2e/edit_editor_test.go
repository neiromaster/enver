package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The fixtures edit --editor works on: a profile p in the user config, a
// valid replacement, a replacement with a name the config rule refuses, and a
// valid document where p is gone.
const (
	editBefore  = "profiles:\n  p:\n    env:\n      A: \"1\"\n"
	editAfter   = "profiles:\n  p:\n    env:\n      A: \"2\"\n      B: \"3\"\n"
	editBadName = "profiles:\n  p:\n    env:\n      A B: \"1\"\n"
	editNoP     = "profiles:\n  q:\n    env:\n      A: \"1\"\n"
	editBroken  = "profiles:\n  p:\n    env: [unclosed\n"
)

// testBinary is the running test executable: the --editor tests put it in
// EDITOR, where TestMain hands it to fakeEditor.
func testBinary(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("locate the test binary: %v", err)
	}
	return exe
}

// planEditor sets EDITOR to the test binary running the given steps (see
// fakeEditor) and returns the path of the log that records every run.
func planEditor(t *testing.T, s *sandbox, steps ...string) string {
	t.Helper()
	dir := t.TempDir()
	plan := filepath.Join(dir, "plan")
	if err := os.WriteFile(plan, []byte(strings.Join(steps, fakeEditorSep)), 0o600); err != nil {
		t.Fatal(err)
	}
	logName := filepath.Join(dir, "log")
	s.setEnv("EDITOR", testBinary(t))
	s.setEnv("ENVER_E2E_EDITOR_PLAN", plan)
	s.setEnv("ENVER_E2E_EDITOR_LOG", logName)
	return logName
}

type editorRun struct {
	Args    []string `json:"args"`
	Content string   `json:"content"`
}

func editorRuns(t *testing.T, logName string) []editorRun {
	t.Helper()
	data, err := os.ReadFile(logName)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var runs []editorRun
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var r editorRun
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("editor log line %q: %v", line, err)
		}
		runs = append(runs, r)
	}
	return runs
}

// TestEditEditorSavesAValidEdit: the editor is handed a temporary copy of
// the file holding the profile, the copy starts as the file's bytes, and the
// saved document replaces the file — with the success line naming it.
func TestEditEditorSavesAValidEdit(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal(editBefore)
	tmp := t.TempDir()
	s.setEnv("TMPDIR", tmp)
	s.setEnv("TMP", tmp)
	s.setEnv("TEMP", tmp)
	logName := planEditor(t, s, "write\n"+editAfter)

	r := s.run("edit", "p", "--editor")
	if r.ExitCode != 0 || r.Stdout != "✓ saved ~/.config/enver/config.yaml\n" || r.Stderr != "" {
		t.Fatalf("exit %d, stdout %q, stderr %q", r.ExitCode, r.Stdout, r.Stderr)
	}
	if got := s.readFile(s.configPath()); got != editAfter {
		t.Fatalf("the saved file:\n%s", got)
	}
	runs := editorRuns(t, logName)
	if len(runs) != 1 {
		t.Fatalf("the editor ran %d times, want 1", len(runs))
	}
	copyPath := runs[0].Args[len(runs[0].Args)-1]
	if copyPath == s.configPath() || !strings.HasSuffix(copyPath, ".yaml") {
		t.Fatalf("the editor was handed %q, want a temporary .yaml copy", copyPath)
	}
	if runs[0].Content != editBefore {
		t.Fatalf("the copy held %q, want the file's bytes %q", runs[0].Content, editBefore)
	}
	if left, err := os.ReadDir(tmp); err != nil || len(left) != 0 {
		t.Fatalf("the temporary copy was left behind: %v (%v)", left, err)
	}
}

// TestEditEditorRejectsAnInvalidEdit: a document that fails the load check
// is not written; the reason is named with the file, and without a terminal
// to ask there is nobody to offer a fix to, so the run ends with the file
// unchanged and the class of the problem.
func TestEditEditorRejectsAnInvalidEdit(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal(editBefore)
	logName := planEditor(t, s, "write\n"+editBadName)

	r := s.run("edit", "p", "--editor")
	want := "enver: parse " + s.configPath() + `: profile "p" defines invalid env key name "A B" (want [A-Za-z_][A-Za-z0-9_]*)` + "\n" +
		"enver: ~/.config/enver/config.yaml is unchanged; nothing was saved\n"
	if r.ExitCode != 3 || r.Stdout != "" || r.Stderr != want {
		t.Fatalf("exit %d, stdout %q, stderr %q, want stderr %q", r.ExitCode, r.Stdout, r.Stderr, want)
	}
	if got := s.readFile(s.configPath()); got != editBefore {
		t.Fatalf("a refused edit changed the file:\n%s", got)
	}
	if runs := editorRuns(t, logName); len(runs) != 1 {
		t.Fatalf("the editor ran %d times, want 1", len(runs))
	}
}

// TestEditEditorRejectsBrokenYAML: syntax the YAML parser refuses is reported
// as a parse problem of the file being edited, and the file is left alone.
func TestEditEditorRejectsBrokenYAML(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal(editBefore)
	planEditor(t, s, "write\n"+editBroken)

	r := s.run("edit", "p", "--editor")
	fact := "enver: parse " + s.configPath() + ": "
	if r.ExitCode != 3 || r.Stdout != "" || !strings.HasPrefix(r.Stderr, fact) {
		t.Fatalf("exit %d, stdout %q, stderr %q", r.ExitCode, r.Stdout, r.Stderr)
	}
	if !strings.HasSuffix(r.Stderr, "enver: ~/.config/enver/config.yaml is unchanged; nothing was saved\n") {
		t.Fatalf("stderr does not end with the unchanged line: %q", r.Stderr)
	}
	if got := s.readFile(s.configPath()); got != editBefore {
		t.Fatalf("a refused edit changed the file:\n%s", got)
	}
}

// TestEditEditorRefusesWhenTheNamedProfileIsGone: the edited document is
// valid YAML but no longer defines the profile the command named; that is an
// editing error too, and the next step says what to use instead.
func TestEditEditorRefusesWhenTheNamedProfileIsGone(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal(editBefore)
	planEditor(t, s, "write\n"+editNoP)

	r := s.run("edit", "p", "--editor")
	want := "enver: profile \"p\" is missing from the edited file\n" +
		"  hint: to delete or rename a profile, run enver remove or enver rename\n" +
		"enver: ~/.config/enver/config.yaml is unchanged; nothing was saved\n"
	if r.ExitCode != 3 || r.Stdout != "" || r.Stderr != want {
		t.Fatalf("exit %d, stdout %q, stderr %q, want stderr %q", r.ExitCode, r.Stdout, r.Stderr, want)
	}
	if got := s.readFile(s.configPath()); got != editBefore {
		t.Fatalf("a refused edit changed the file:\n%s", got)
	}
}

// TestEditEditorWithoutProfileEditsTheDefaultConfig: with no profile named
// the file opened is the one new profiles go to — the user config by default,
// --local and --file pinned to theirs — so a broken user config can be fixed
// by hand without naming anything.
func TestEditEditorWithoutProfileEditsTheDefaultConfig(t *testing.T) {
	t.Run("user config", func(t *testing.T) {
		s := newSandbox(t)
		s.writeGlobal(editBroken)
		s.writeLocalUntrusted(editNoP)
		planEditor(t, s, "write\n"+editAfter)

		r := s.run("edit", "--editor")
		if r.ExitCode != 0 || r.Stdout != "✓ saved ~/.config/enver/config.yaml\n" {
			t.Fatalf("exit %d, stdout %q, stderr %q", r.ExitCode, r.Stdout, r.Stderr)
		}
		if got := s.readFile(s.configPath()); got != editAfter {
			t.Fatalf("the user config was not fixed:\n%s", got)
		}
		if got := s.readLocal(); got != editNoP {
			t.Fatalf("the local file was touched:\n%s", got)
		}
	})
	t.Run("local with --local", func(t *testing.T) {
		s := newSandbox(t)
		s.writeGlobal(editBefore)
		s.writeLocal(editNoP)
		planEditor(t, s, "write\n"+editAfter)

		r := s.run("edit", "--local", "--editor")
		if r.ExitCode != 0 || r.Stdout != "✓ saved "+s.localPath()+"\n" {
			t.Fatalf("exit %d, stdout %q, stderr %q", r.ExitCode, r.Stdout, r.Stderr)
		}
		if got := s.readLocal(); got != editAfter {
			t.Fatalf("the local file was not saved:\n%s", got)
		}
		if got := s.readFile(s.configPath()); got != editBefore {
			t.Fatalf("the user config was touched:\n%s", got)
		}
	})
	t.Run("file with --file", func(t *testing.T) {
		s := newSandbox(t)
		team := filepath.Join(s.project, "team.yaml")
		s.writeFile(team, editNoP)
		planEditor(t, s, "write\n"+editAfter)

		r := s.run("--file", team, "edit", "--editor")
		if r.ExitCode != 0 || r.Stdout != "✓ saved "+team+"\n" {
			t.Fatalf("exit %d, stdout %q, stderr %q", r.ExitCode, r.Stdout, r.Stderr)
		}
		if got := s.readFile(team); got != editAfter {
			t.Fatalf("the --file target was not saved:\n%s", got)
		}
	})
}

// TestEditEditorEditsTheLayerHoldingTheProfile: a profile declared only in
// ./.enver.yaml is edited there, and the user config stays as it was.
func TestEditEditorEditsTheLayerHoldingTheProfile(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal(editNoP)
	s.writeLocal(editBefore)
	planEditor(t, s, "write\n"+editAfter)

	r := s.run("edit", "p", "--editor")
	if r.ExitCode != 0 || r.Stdout != "✓ saved "+s.localPath()+"\n" {
		t.Fatalf("exit %d, stdout %q, stderr %q", r.ExitCode, r.Stdout, r.Stderr)
	}
	if got := s.readLocal(); got != editAfter {
		t.Fatalf("the local profile was not saved:\n%s", got)
	}
	if got := s.readFile(s.configPath()); got != editNoP {
		t.Fatalf("the user config was touched:\n%s", got)
	}
}

// TestEditEditorRefusesBothLayers: a profile the two user files both hold
// needs the layer pinned, as every other write of a profile does.
func TestEditEditorRefusesBothLayers(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal(editBefore)
	s.writeLocal(editBefore)
	planEditor(t, s, "write\n"+editAfter)

	r := s.run("edit", "p", "--editor")
	want := "enver: profile \"p\" exists in both ~/.config/enver/config.yaml and " + s.localPath() + "; pass --local or --global\n"
	if r.ExitCode != 2 || r.Stdout != "" || r.Stderr != want {
		t.Fatalf("exit %d, stdout %q, stderr %q, want stderr %q", r.ExitCode, r.Stdout, r.Stderr, want)
	}
}

// TestEditEditorNoChangesLeavesTheFile: an editor session that saves the
// bytes it was given neither rewrites the file nor claims a save, and it is
// not a failure.
func TestEditEditorNoChangesLeavesTheFile(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal(editBefore)
	planEditor(t, s, "noop")
	old := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
	if err := os.Chtimes(s.configPath(), old, old); err != nil {
		t.Fatal(err)
	}

	r := s.run("edit", "p", "--editor")
	if r.ExitCode != 0 || r.Stdout != "no changes were made to ~/.config/enver/config.yaml\n" || r.Stderr != "" {
		t.Fatalf("exit %d, stdout %q, stderr %q", r.ExitCode, r.Stdout, r.Stderr)
	}
	fi, err := os.Stat(s.configPath())
	if err != nil {
		t.Fatal(err)
	}
	if !fi.ModTime().Equal(old) {
		t.Fatalf("the file was rewritten at %s, want it untouched at %s", fi.ModTime(), old)
	}
}

// TestEditEditorFailureLeavesTheFile: an editor that exits non-zero aborts
// the edit; nothing is written and the failure names the editor and its exit.
func TestEditEditorFailureLeavesTheFile(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal(editBefore)
	planEditor(t, s, "fail")

	r := s.run("edit", "p", "--editor")
	want := fmt.Sprintf("enver: editor %q failed (exit status 3); nothing was saved\n", testBinary(t))
	if r.ExitCode != 1 || r.Stdout != "" || r.Stderr != want {
		t.Fatalf("exit %d, stdout %q, stderr %q, want stderr %q", r.ExitCode, r.Stdout, r.Stderr, want)
	}
	if got := s.readFile(s.configPath()); got != editBefore {
		t.Fatalf("a failed editor run changed the file:\n%s", got)
	}
}

// TestEditEditorWithoutEditorIsUsage: no EDITOR is a mistake in the
// invocation, with the next step on its own line.
func TestEditEditorWithoutEditorIsUsage(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal(editBefore)
	s.dropEnv("EDITOR")

	r := s.run("edit", "p", "--editor")
	want := "enver: EDITOR is not set\n  hint: set EDITOR to the editor to open the file with, e.g. export EDITOR=vi\n"
	if r.ExitCode != 2 || r.Stdout != "" || r.Stderr != want {
		t.Fatalf("exit %d, stdout %q, stderr %q, want stderr %q", r.ExitCode, r.Stdout, r.Stderr, want)
	}
	if got := s.readFile(s.configPath()); got != editBefore {
		t.Fatalf("a refused run changed the file:\n%s", got)
	}
}

// TestEditEditorUnstartableEditorIsUsage: a program that cannot be started
// is the same usage mistake, named with what the system said.
func TestEditEditorUnstartableEditorIsUsage(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal(editBefore)
	s.setEnv("EDITOR", "enver-no-such-editor-program")

	r := s.run("edit", "p", "--editor")
	if r.ExitCode != 2 || r.Stdout != "" ||
		!strings.HasPrefix(r.Stderr, "enver: cannot start editor \"enver-no-such-editor-program\": ") ||
		!strings.HasSuffix(r.Stderr, "\n  hint: set EDITOR to the editor to open the file with, e.g. export EDITOR=vi\n") {
		t.Fatalf("exit %d, stdout %q, stderr %q", r.ExitCode, r.Stdout, r.Stderr)
	}
	if got := s.readFile(s.configPath()); got != editBefore {
		t.Fatalf("a refused run changed the file:\n%s", got)
	}
}

// TestEditEditorReadsEDITORWithArguments: EDITOR may name the program with
// its arguments, split on white space with quotes kept as they are.
func TestEditEditorReadsEDITORWithArguments(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal(editBefore)
	logName := planEditor(t, s, "write\n"+editAfter)
	s.setEnv("EDITOR", testBinary(t)+` --flag "two words"`)

	r := s.run("edit", "p", "--editor")
	if r.ExitCode != 0 {
		t.Fatalf("exit %d, stdout %q, stderr %q", r.ExitCode, r.Stdout, r.Stderr)
	}
	runs := editorRuns(t, logName)
	if len(runs) != 1 {
		t.Fatalf("the editor ran %d times, want 1", len(runs))
	}
	args := runs[0].Args
	if len(args) != 3 || args[0] != "--flag" || args[1] != "two words" || !strings.HasSuffix(args[2], ".yaml") {
		t.Fatalf("editor arguments %q, want --flag, two words and the temporary copy", args)
	}
}

// TestEditEditorUntrustedLocalIsRefused: a local file the user has not
// allowed is not written by enver, and the editor is not even started.
func TestEditEditorUntrustedLocalIsRefused(t *testing.T) {
	s := newSandbox(t)
	s.writeLocalUntrusted(editBefore)
	logName := planEditor(t, s, "write\n"+editAfter)

	r := s.run("edit", "p", "--editor")
	want := "enver: ./.enver.yaml is not trusted, so enver will not write to it\n  hint: review it, then run enver allow\n"
	if r.ExitCode != 3 || r.Stdout != "" || r.Stderr != want {
		t.Fatalf("exit %d, stdout %q, stderr %q, want stderr %q", r.ExitCode, r.Stdout, r.Stderr, want)
	}
	if runs := editorRuns(t, logName); len(runs) != 0 {
		t.Fatalf("the editor ran %d times on an untrusted file", len(runs))
	}
	if got := s.readLocal(); got != editBefore {
		t.Fatalf("a refused run changed the file:\n%s", got)
	}
}

// TestEditEditorCreatesAMissingConfig: with no config file yet the editor
// opens an empty copy, and a document defining the named profile becomes the
// user config.
func TestEditEditorCreatesAMissingConfig(t *testing.T) {
	s := newSandbox(t)
	logName := planEditor(t, s, "write\n"+editBefore)

	r := s.run("edit", "p", "--editor")
	if r.ExitCode != 0 || r.Stdout != "✓ saved ~/.config/enver/config.yaml\n" || r.Stderr != "" {
		t.Fatalf("exit %d, stdout %q, stderr %q", r.ExitCode, r.Stdout, r.Stderr)
	}
	if got := s.readFile(s.configPath()); got != editBefore {
		t.Fatalf("the created file:\n%s", got)
	}
	if runs := editorRuns(t, logName); len(runs) != 1 || runs[0].Content != "" {
		t.Fatalf("the editor saw %q, want an empty copy", runs)
	}
}

func TestEditEditorRejectsConcurrentWrite(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal(editBefore)
	path := s.configPath()
	s.setEnv("ENVER_E2E_EDITOR_TARGET", path)
	planEditor(t, s, "concurrent\nprofiles: {p: {env: {A: edited}}}\n")
	r := s.run("--file", path, "edit", "p", "--editor")
	show := s.run("--file", path, "show", "p", "--format", "json")
	if r.ExitCode == 0 || !strings.Contains(r.Stderr, "changed") || s.readFile(path) != editAfter || show.ExitCode != 0 || !strings.Contains(show.Stdout, `"B"`) {
		t.Fatalf("concurrent write not protected (edit %d, show %d)", r.ExitCode, show.ExitCode)
	}
}
