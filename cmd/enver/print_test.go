package main

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/resolve"
	"github.com/spf13/cobra"
)

// fail is the one place a refusal reaches the user. These tests pin what it
// prints; the flags come from the workspace of the command that refused.

// failInto runs fail on en, whose flags and output stream the test set.
func failInto(en *cli, err error, cmd *cobra.Command) string {
	var out bytes.Buffer
	en.errorOut = &out
	en.fail(err, cmd)
	return out.String()
}

func commandNamed(en *cli, name string) *cobra.Command {
	for _, c := range en.rootCmd.Commands() {
		if c.Name() == name {
			return c
		}
	}
	return nil
}

// TestFailCarriesTheSessionFlags: a refusal whose text holds a suggested
// command comes out with the flags of the session after the verb.
func TestFailCarriesTheSessionFlags(t *testing.T) {
	en := newCLI()
	en.globalFlags.file = "team.yaml"
	got := failInto(en, apperr.New(apperr.Config, "config file team.yaml does not exist; create it with `enver add`"), commandNamed(en, "show"))
	want := "enver: config file team.yaml does not exist; create it with `enver add --file team.yaml`\n"
	if got != want {
		t.Fatalf("fail = %q, want %q", got, want)
	}
}

// TestFailWithoutACommandPrintsNoFlags: a refusal raised before a command was
// chosen has no session to repeat, and is still printed.
func TestFailWithoutACommandPrintsNoFlags(t *testing.T) {
	en := newCLI()
	en.globalFlags.file = "team.yaml"
	got := failInto(en, errors.New("open /x: permission denied"), nil)
	want := "enver: open /x: permission denied\n"
	if got != want {
		t.Fatalf("fail = %q, want %q", got, want)
	}
}

// TestFailSanitizes: the exit point escapes a control character a name read
// from a file brought into a message. The input is built from a code point,
// so this file holds no invisible character of its own.
func TestFailSanitizes(t *testing.T) {
	got := failInto(newCLI(), errors.New("profile \"bad"+"\x1b"+"[31m\" not found"), nil)
	want := "enver: profile \"bad\\x1b[31m\" not found\n"
	if got != want {
		t.Fatalf("fail = %q, want %q", got, want)
	}
}

// TestFailKeepsTheNextStepOfATypedRefusal: a next step carried as data keeps
// its own line while the text above it is rewritten with the flags.
func TestFailKeepsTheNextStepOfATypedRefusal(t *testing.T) {
	err := apperr.New(apperr.Config, `profile "llm/x" not found`).WithHint(apperr.Hint{Run: &apperr.Command{Verb: "pull", Args: []string{"llm"}}})
	got := failInto(newCLI(), err, nil)
	want := "enver: profile \"llm/x\" not found\n  hint: enver pull llm\n"
	if got != want {
		t.Fatalf("fail = %q, want %q", got, want)
	}
}

// A refusal of a lower layer that states its own next step: the step
// survives the rewriting of the text above it. A rewrite that rebuilt the
// refusal from its text alone dropped the step with it.
type refusalWithStep struct{ step apperr.Hint }

func (refusalWithStep) Error() string           { return "remote value of H (remote:llm) references secret API" }
func (e refusalWithStep) NextStep() apperr.Hint { return e.step }

func TestFailKeepsTheNextStepALowerLayerStates(t *testing.T) {
	err := fmt.Errorf("cannot resolve: %w", refusalWithStep{apperr.Hint{Text: "patch H in your layer"}})
	got := failInto(newCLI(), err, nil)
	want := "enver: cannot resolve: remote value of H (remote:llm) references secret API\n  hint: patch H in your layer\n"
	if got != want {
		t.Fatalf("fail = %q, want %q", got, want)
	}
}

// TestFailRepeatsTheFlagsOfTheSessionInANextStep: a next step that is a
// command comes out with the flags of the session right after its verb, each
// once, and the key among them, so the command copied back into the shell
// reads the same files and opens the same values as the run that refused. The
// fact above it is not touched.
func TestFailRepeatsTheFlagsOfTheSessionInANextStep(t *testing.T) {
	err := apperr.New(apperr.Config, `profile "llm/x" not found`).WithHint(apperr.Hint{Run: &apperr.Command{Verb: "pull", Args: []string{"llm"}}})
	// One flag at a time too: a flag the exit point stops handing over must be
	// missed on its own, not hidden behind the three that still come through.
	// A config file and --file name the same thing, so a run carries one of the
	// two, never both; the two combinations are what a user can start.
	for _, c := range []struct {
		what  string
		flags globalOptions
		want  string
	}{
		{"a config file, a directory and a key", globalOptions{chdir: "my dir", configPath: "c.yaml", keyPath: "k dir/key"},
			"enver: profile \"llm/x\" not found\n  hint: enver pull --chdir \"my dir\" --config c.yaml --key \"k dir/key\" llm\n"},
		{"a file, a directory and a key", globalOptions{chdir: "my dir", file: "team file.yaml", keyPath: "k dir/key"},
			"enver: profile \"llm/x\" not found\n  hint: enver pull --chdir \"my dir\" --file \"team file.yaml\" --key \"k dir/key\" llm\n"},
		{"the directory only", globalOptions{chdir: "my dir"},
			"enver: profile \"llm/x\" not found\n  hint: enver pull --chdir \"my dir\" llm\n"},
		{"the config only", globalOptions{configPath: "c.yaml"},
			"enver: profile \"llm/x\" not found\n  hint: enver pull --config c.yaml llm\n"},
		{"the file only", globalOptions{file: "team file.yaml"},
			"enver: profile \"llm/x\" not found\n  hint: enver pull --file \"team file.yaml\" llm\n"},
		{"the key only", globalOptions{keyPath: "k dir/key"},
			"enver: profile \"llm/x\" not found\n  hint: enver pull --key \"k dir/key\" llm\n"},
	} {
		en := newCLI()
		en.globalFlags = c.flags
		if got := failInto(en, err, commandNamed(en, "show")); got != c.want {
			t.Errorf("%s: fail = %q, want %q", c.what, got, c.want)
		}
	}
}

// TestFailPrintsASentenceNextStepAsWritten: a next step that is a sentence is
// not a command line, so it gets no flags and is printed as written.
func TestFailPrintsASentenceNextStepAsWritten(t *testing.T) {
	en := newCLI()
	en.globalFlags.file = "team.yaml"
	err := apperr.New(apperr.Config, `profile "glmm" not found`).WithHint(apperr.Hint{Text: `did you mean "glm"?`})
	got := failInto(en, err, commandNamed(en, "show"))
	want := "enver: profile \"glmm\" not found\n  hint: did you mean \"glm\"?\n"
	if got != want {
		t.Fatalf("fail = %q, want %q", got, want)
	}
}

// TestFailPrintsTheShapeOfXWithTheDashUnderItsOwnName: the refusal of a run
// line without the dash comes out under the name of the command that runs a
// child. The next step is the shape of the line, a sentence that names no
// command to copy, so it repeats no flag of the session.
func TestFailPrintsTheShapeOfXWithTheDashUnderItsOwnName(t *testing.T) {
	en := newCLI()
	en.globalFlags.configPath = "c.yaml"
	err := apperr.New(apperr.Usage, "missing `--` before the command").WithHint(apperr.Hint{Text: "enver x <profile> -- <command>"})
	got := failInto(en, err, commandNamed(en, "x"))
	want := "enver x: missing `--` before the command\n  hint: enver x <profile> -- <command>\n"
	if got != want {
		t.Fatalf("fail = %q, want %q", got, want)
	}
}

// TestFailPrintsOneLineForARefusalWithoutANextStep: no second line appears
// when the error names none, whatever its class.
func TestFailPrintsOneLineForARefusalWithoutANextStep(t *testing.T) {
	for _, err := range []error{
		errors.New("open /x: permission denied"),
		&resolve.NotFoundError{Name: "glmm"},
		&config.PolicyError{},
		apperr.New(apperr.Usage, "a command is required after `--`"),
	} {
		if got := failInto(newCLI(), err, nil); strings.Count(got, "\n") != 1 {
			t.Fatalf("%v printed %d lines: %q", err, strings.Count(got, "\n"), got)
		}
	}
}

// TestFailOfARefusalWrappedInContext: a refusal a use case returns inside
// context keeps its next step, and the context is part of the text.
func TestFailOfARefusalWrappedInContext(t *testing.T) {
	err := apperr.New(apperr.Config, "cannot load the config").WithHint(apperr.Hint{Text: "fix the file, then run enver validate"})
	got := failInto(newCLI(), fmt.Errorf("while starting: %w", err), nil)
	want := "enver: while starting: cannot load the config\n  hint: fix the file, then run enver validate\n"
	if got != want {
		t.Fatalf("fail = %q, want %q", got, want)
	}
}

// editRefusedInto runs editRefused on en, whose output stream the test set.
func editRefusedInto(en *cli, err error) string {
	var out bytes.Buffer
	en.errorOut = &out
	en.editRefused(err)
	return out.String()
}

// showHintInto runs showHint on en, whose output stream the test set.
func showHintInto(en *cli, hint string) string {
	var out bytes.Buffer
	en.errorOut = &out
	en.showHint(hint)
	return out.String()
}

// TestEditRefusedPrintsTheReasonSetOffTheScreen: the editor says why it did
// not do what was asked on one line, with an empty line before it and one
// after, and with nothing else: no name of the program, no next step. The
// text is what it was when the editor wrote it to the terminal directly.
func TestEditRefusedPrintsTheReasonSetOffTheScreen(t *testing.T) {
	got := editRefusedInto(newCLI(), errors.New("this key cannot encrypt (ENVER_KEY carries no salt)"))
	want := "\nthis key cannot encrypt (ENVER_KEY carries no salt)\n\n"
	if got != want {
		t.Fatalf("editRefused = %q, want %q", got, want)
	}
}

// TestEditRefusedEscapesControlCharacters: the reason goes through the
// sanitizer like every line the program prints. A control character in a
// path, carried by the reason of a failed write, is shown as its escape, and
// a line break inside the reason cannot start a line that pretends to be
// another message.
func TestEditRefusedEscapesControlCharacters(t *testing.T) {
	// The escapes are built from code points; the file stays pure ASCII.
	reason := "write /tmp/a" + string(rune(0x07)) + "b: " + string(rune(0x1b)) + "[2Jfailed" + string(rune(0x0a)) + "enver: a line of its own"
	got := editRefusedInto(newCLI(), errors.New(reason))
	want := "\nwrite /tmp/a\\x07b: \\x1b[2Jfailed\\x0aenver: a line of its own\n\n"
	if got != want {
		t.Fatalf("editRefused = %q, want %q", got, want)
	}
	if n := strings.Count(got, "\n"); n != 3 {
		t.Fatalf("editRefused printed %d lines, want exactly three: the empty line, the reason, the empty line", n)
	}
}

// allowWarnedInto runs allowWarned on en, whose output stream the test set.
func allowWarnedInto(en *cli, why error) string {
	var out bytes.Buffer
	en.errorOut = &out
	en.allowWarned(why)
	return out.String()
}

// TestTrustShowShowsTheFileAsLines: the content goes through the sanitizer
// of the rendering package and comes out as lines, the way cat shows a file.
// A control character is its escape of a fixed width, the same as in every
// other line the program prints; a line break inside the file stays a line
// break. The cases are the shapes a file can have at its end.
func TestTrustShowShowsTheFileAsLines(t *testing.T) {
	for _, c := range []struct {
		what string
		data string
		want string
	}{
		{"a file that ends with its last line", "profiles:\n  p:\n", "profiles:\n  p:\n"},
		{"a file without a line break at its end", "profiles:\n  p:", "profiles:\n  p:\n"},
		{"a file with one empty line at its end", "p:\n\n", "p:\n\n"},
		{"a file with three empty lines at its end", "p:\n\n\n\n", "p:\n\n\n\n"},
		{"a file without line breaks", "", "\n"},
		{"a file with a tab", "p:\n\tA: 1\n", "p:\n\tA: 1\n"},
		{"a bell and an escape", "A: \a\x1b[2J\n", "A: \\x07\\x1b[2J\n"},
		{"a file written on Windows", "p:\r\n\tA: 1\r\n", "p:\\x0d\n\tA: 1\\x0d\n"},
		{"a file without a line break and a bell at its end", "A: \a", "A: \\x07\n"},
		{"a file with only line breaks", "\n\n\n", "\n\n\n"},
	} {
		var out bytes.Buffer
		trustShown(&out, ".enver.yaml", []byte(c.data))
		if got, want := out.String(), "--- .enver.yaml\n"+c.want+"---\n"; got != want {
			t.Errorf("%s: shown = %q, want %q", c.what, got, want)
		}
	}
}

// TestTrustShowHeaderEscapesControlCharacters: the header that names the
// file shown before it is trusted goes through the sanitizer. The path is
// the working directory's, so a control character in the name of that
// directory reaches the terminal of a person about to decide what to trust;
// it comes out as its escape, and a line break in it cannot start a line
// that reads as the end of the file. The content is shown as it was: its
// own view keeps line breaks and tabs and spells the rest as escapes.
func TestTrustShowHeaderEscapesControlCharacters(t *testing.T) {
	// The escapes are built from code points; the file stays pure ASCII.
	path := "/tmp/p" + string(rune(0x07)) + "roj/.enver.yaml" + string(rune(0x0a)) + "---"
	var out bytes.Buffer
	trustShown(&out, path, []byte("profiles:\n  p:\n    env:\n      A: 1\x1b[2J\n"))
	want := "--- /tmp/p\\x07roj/.enver.yaml\\x0a---\nprofiles:\n  p:\n    env:\n      A: 1\\x1b[2J\n---\n"
	if got := out.String(); got != want {
		t.Fatalf("trustShown = %q, want %q", got, want)
	}
}

// TestAllowWarnedEscapesControlCharacters: the warning that an allowed file
// does not load goes through the sanitizer. The file was named on the command
// line, so its path, and a control character in that path, reaches the
// reason; the character comes out as its escape and a line break cannot
// start a line that pretends to be another message.
func TestAllowWarnedEscapesControlCharacters(t *testing.T) {
	// The escapes are built from code points; the file stays pure ASCII.
	reason := "parse /tmp/bell" + string(rune(0x07)) + "name.yaml: " + string(rune(0x1b)) + "[2Jyaml" + string(rune(0x0a)) + "enver: a line of its own"
	got := allowWarnedInto(newCLI(), errors.New(reason))
	want := "warning: the file does not load: parse /tmp/bell\\x07name.yaml: \\x1b[2Jyaml\\x0aenver: a line of its own\n"
	if got != want {
		t.Fatalf("allowWarned = %q, want %q", got, want)
	}
	if n := strings.Count(got, "\n"); n != 1 {
		t.Fatalf("allowWarned printed %d lines, want exactly one", n)
	}
}

// TestShowHintIsOneSanitizedLine: the lead to encrypting is printed by the
// one sink that sanitizes, and stays the line it was. The commands inside it
// are quoted, and the quoting already spells a control or format character
// of a path as its escape, so nothing is left for the sanitizer to do: the
// test pins that the text does not change on its way through, and that it
// is one line.
func TestShowHintIsOneSanitizedLine(t *testing.T) {
	en := newCLI()
	en.globalFlags.configPath = "d" + string(rune(0x07)) + "/c.yaml"
	marked := map[string]bool{"A": true}
	sources := map[string]config.Source{"A": {Layer: config.LayerGlobal}}
	got := showHintInto(en, encryptHint(en.wsOf(nil), marked, nil, sources, true))
	want := "hint: run \"enver encrypt --config d\\a/c.yaml -g\" to encrypt 1 marked value(s)\n"
	if got != want {
		t.Fatalf("showHint = %q, want %q", got, want)
	}
	if n := strings.Count(got, "\n"); n != 1 {
		t.Fatalf("showHint printed %d lines, want exactly one", n)
	}
}
