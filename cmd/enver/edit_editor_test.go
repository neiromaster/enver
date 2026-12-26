package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/spf13/cobra"
)

const (
	unitEditBefore  = "profiles:\n  p:\n    env:\n      A: \"1\"\n"
	unitEditAfter   = "profiles:\n  p:\n    env:\n      A: \"2\"\n"
	unitEditBadName = "profiles:\n  p:\n    env:\n      A B: \"1\"\n"
	unitEditNoP     = "profiles:\n  q:\n    env:\n      A: \"1\"\n"
)

func TestSplitEditor(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"vim", []string{"vim"}},
		{"code --wait", []string{"code", "--wait"}},
		{"  nano\t-n ", []string{"nano", "-n"}},
		{`"C:\Program Files\Ed\ed.exe" -a`, []string{`C:\Program Files\Ed\ed.exe`, "-a"}},
		{"'/path with space/ed'", []string{"/path with space/ed"}},
		{`"-x"`, []string{"-x"}},
		{"ed ''", []string{"ed", ""}},
		{`a\b`, []string{`a\b`}},
	}
	for _, c := range cases {
		got, err := splitEditor(c.in)
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("splitEditor(%q) = %q, %v; want %q", c.in, got, err, c.want)
		}
	}
	for _, c := range []struct{ in, want string }{
		{"vim 'x", "unterminated ' quote"},
		{`vim "x`, `unterminated " quote`},
	} {
		if got, err := splitEditor(c.in); err == nil || err.Error() != c.want {
			t.Errorf("splitEditor(%q) = %q, %v; want error %q", c.in, got, err, c.want)
		}
	}
}

// editEditorCase is a cli ready for edit --editor on a user config holding
// the given content, with the output streams captured. The fixture pins the
// write target to the user config, as --global does.
func editEditorCase(t *testing.T, content string) (en *cli, path string, out, errOut *bytes.Buffer, cmd *cobra.Command) {
	t.Helper()
	en = newCLI()
	path = filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	en.withGlobalConfig(t, path)
	out, errOut = &bytes.Buffer{}, &bytes.Buffer{}
	en.errorOut = errOut
	cmd = &cobra.Command{}
	cmd.SetOut(out)
	return en, path, out, errOut, cmd
}

// scriptedEditor makes the editor seam write the given texts in turn into
// the copy it is handed, recording the program, its arguments and the bytes
// it found each time.
func scriptedEditor(t *testing.T, texts ...string) (run func(string, []string) error, found *[]string) {
	t.Helper()
	var seen []string
	calls := 0
	return func(name string, args []string) error {
		if name != "fake-editor" || len(args) != 1 || !strings.HasSuffix(args[0], ".yaml") {
			t.Errorf("editor started as %q %q, want fake-editor and one .yaml copy", name, args)
		}
		data, err := os.ReadFile(args[len(args)-1])
		if err != nil {
			return err
		}
		seen = append(seen, string(data))
		text := texts[min(calls, len(texts)-1)]
		calls++
		return os.WriteFile(args[len(args)-1], []byte(text), 0o600)
	}, &seen
}

func TestEditEditorSavesWhatTheEditorWrote(t *testing.T) {
	en, path, out, errOut, cmd := editEditorCase(t, unitEditBefore)
	t.Setenv("EDITOR", "fake-editor")
	run, found := scriptedEditor(t, unitEditAfter)
	en.runEditor = run

	if err := en.doEditEditor(cmd, []string{"p"}); err != nil {
		t.Fatalf("doEditEditor: %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != unitEditAfter {
		t.Fatalf("the config holds %q (%v), want the editor's text", data, err)
	}
	if !slices.Equal(*found, []string{unitEditBefore}) {
		t.Errorf("the copy the editor opened held %q, want the file's bytes", *found)
	}
	if out.String() != "✓ saved "+path+"\n" || errOut.String() != "" {
		t.Errorf("stdout %q, stderr %q", out.String(), errOut.String())
	}
}

func TestEditEditorRefusesAnInvalidDocument(t *testing.T) {
	en, path, out, errOut, cmd := editEditorCase(t, unitEditBefore)
	t.Setenv("EDITOR", "fake-editor")
	en.askable = func() bool { return false }
	run, _ := scriptedEditor(t, unitEditBadName)
	en.runEditor = run

	err := en.doEditEditor(cmd, []string{"p"})
	if apperr.CodeOf(err) != apperr.Config || err.Error() != path+" is unchanged; nothing was saved" {
		t.Fatalf("err = %v (code %d), want the unchanged refusal in the config class", err, apperr.CodeOf(err))
	}
	reason := "enver: parse " + path + `: profile "p" defines invalid env key name "A B" (want [A-Za-z_][A-Za-z0-9_]*)` + "\n"
	if errOut.String() != reason {
		t.Errorf("stderr %q, want the reason %q", errOut.String(), reason)
	}
	if out.String() != "" {
		t.Errorf("stdout %q, want nothing", out.String())
	}
	if data, _ := os.ReadFile(path); string(data) != unitEditBefore {
		t.Fatalf("a refused edit changed the file:\n%s", data)
	}
}

func TestEditEditorOffersToReopenOnTheSameCopy(t *testing.T) {
	en, path, out, errOut, cmd := editEditorCase(t, unitEditBefore)
	t.Setenv("EDITOR", "fake-editor")
	en.askable = func() bool { return true }
	en.editIn = strings.NewReader("YES\n")
	run, found := scriptedEditor(t, unitEditBadName, unitEditAfter)
	en.runEditor = run

	if err := en.doEditEditor(cmd, []string{"p"}); err != nil {
		t.Fatalf("doEditEditor: %v", err)
	}
	if data, _ := os.ReadFile(path); string(data) != unitEditAfter {
		t.Fatalf("the fixed edit was not saved:\n%s", data)
	}
	if !slices.Equal(*found, []string{unitEditBefore, unitEditBadName}) {
		t.Errorf("the editor saw %q, want the file's bytes then the refused edits", *found)
	}
	if want := "Edit again? [y/N] "; !strings.HasSuffix(errOut.String(), want) || !strings.Contains(errOut.String(), "defines invalid env key name") {
		t.Errorf("stderr %q, want the reason then %q", errOut.String(), want)
	}
	if out.String() != "✓ saved "+path+"\n" {
		t.Errorf("stdout %q", out.String())
	}
}

func TestEditEditorDeclineCancels(t *testing.T) {
	for _, answer := range []string{"n\n", "\n", ""} {
		en, path, out, errOut, cmd := editEditorCase(t, unitEditBefore)
		t.Setenv("EDITOR", "fake-editor")
		en.askable = func() bool { return true }
		en.editIn = strings.NewReader(answer)
		run, found := scriptedEditor(t, unitEditBadName, unitEditAfter)
		en.runEditor = run

		err := en.doEditEditor(cmd, []string{"p"})
		if apperr.CodeOf(err) != apperr.Config || err.Error() != path+" is unchanged; nothing was saved" {
			t.Fatalf("answer %q: err = %v, want the unchanged refusal", answer, err)
		}
		if len(*found) != 1 {
			t.Errorf("answer %q: the editor ran %d times, want once", answer, len(*found))
		}
		if !strings.HasSuffix(errOut.String(), "Edit again? [y/N] ") && !strings.HasSuffix(errOut.String(), "Edit again? [y/N] \n") {
			t.Errorf("answer %q: stderr %q, want the question at its end", answer, errOut.String())
		}
		if out.String() != "" {
			t.Errorf("answer %q: stdout %q", answer, out.String())
		}
		if data, _ := os.ReadFile(path); string(data) != unitEditBefore {
			t.Fatalf("answer %q changed the file:\n%s", answer, data)
		}
	}
}

func TestEditEditorRefusesAMissingProfile(t *testing.T) {
	en, path, _, errOut, cmd := editEditorCase(t, unitEditBefore)
	t.Setenv("EDITOR", "fake-editor")
	en.askable = func() bool { return false }
	run, _ := scriptedEditor(t, unitEditNoP)
	en.runEditor = run

	err := en.doEditEditor(cmd, []string{"p"})
	if apperr.CodeOf(err) != apperr.Config || err.Error() != path+" is unchanged; nothing was saved" {
		t.Fatalf("err = %v, want the unchanged refusal", err)
	}
	want := "enver: profile \"p\" is missing from the edited file\n" +
		"  hint: to delete or rename a profile, run enver remove or enver rename\n"
	if errOut.String() != want {
		t.Errorf("stderr %q, want %q", errOut.String(), want)
	}
}

func TestEditEditorNoChangeLeavesTheFile(t *testing.T) {
	en, path, out, errOut, cmd := editEditorCase(t, unitEditBefore)
	t.Setenv("EDITOR", "fake-editor")
	run, _ := scriptedEditor(t, unitEditBefore)
	en.runEditor = run

	if err := en.doEditEditor(cmd, []string{"p"}); err != nil {
		t.Fatalf("doEditEditor: %v", err)
	}
	if out.String() != "no changes were made to "+path+"\n" || errOut.String() != "" {
		t.Errorf("stdout %q, stderr %q", out.String(), errOut.String())
	}
}

func TestEditEditorRefusesABadEditorSetting(t *testing.T) {
	const hint = "set EDITOR to the editor to open the file with, e.g. export EDITOR=vi"
	cases := []struct {
		name, editor, fact string
	}{
		{"unset", "", "EDITOR is not set"},
		{"blank", "   ", "EDITOR is not set"},
		{"unterminated quote", "vim 'x", "cannot read EDITOR: unterminated ' quote"},
		{"empty program", `''`, "EDITOR names no program"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			en, _, out, _, cmd := editEditorCase(t, unitEditBefore)
			t.Setenv("EDITOR", c.editor)
			en.runEditor = func(string, []string) error {
				t.Fatal("the editor must not start")
				return nil
			}
			err := en.doEditEditor(cmd, []string{"p"})
			var ae *apperr.Error
			if !errors.As(err, &ae) || ae.Code != apperr.Usage || ae.Msg != c.fact || ae.Hint.Text != hint {
				t.Fatalf("err = %#v, want usage %q with the hint", err, c.fact)
			}
			if out.String() != "" {
				t.Errorf("stdout %q", out.String())
			}
		})
	}
}

func TestEditEditorUnstartableEditorIsUsage(t *testing.T) {
	en, _, _, _, cmd := editEditorCase(t, unitEditBefore)
	t.Setenv("EDITOR", "fake-editor")
	en.runEditor = func(string, []string) error { return errors.New("no such file") }

	err := en.doEditEditor(cmd, []string{"p"})
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != apperr.Usage || ae.Msg != `cannot start editor "fake-editor": no such file` {
		t.Fatalf("err = %v, want a usage refusal naming the editor", err)
	}
}

func TestEditEditorKeepsAnswersWrittenAhead(t *testing.T) {
	en, path, out, _, cmd := editEditorCase(t, unitEditBefore)
	t.Setenv("EDITOR", "fake-editor")
	en.askable = func() bool { return true }
	en.editIn = strings.NewReader("y\ny\n")
	run, found := scriptedEditor(t, unitEditBadName, unitEditBadName, unitEditAfter)
	en.runEditor = run

	if err := en.doEditEditor(cmd, []string{"p"}); err != nil {
		t.Fatalf("doEditEditor: %v", err)
	}
	if len(*found) != 3 {
		t.Fatalf("the editor ran %d times, want 3 (two answers were given)", len(*found))
	}
	if data, _ := os.ReadFile(path); string(data) != unitEditAfter {
		t.Fatalf("the fixed edit was not saved:\n%s", data)
	}
	if out.String() != "✓ saved "+path+"\n" {
		t.Errorf("stdout %q", out.String())
	}
}
