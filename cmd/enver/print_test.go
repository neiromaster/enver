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
