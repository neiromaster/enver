package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/render"
	"github.com/neiromaster/enver/internal/resolve"
	"github.com/neiromaster/enver/internal/workspace"
)

// TestExitStatus: the one place a refusal becomes an exit status. A typed
// error or a lower layer's class wins; anything else is an ordinary failure.
func TestExitStatus(t *testing.T) {
	for _, tt := range []struct {
		row  string
		err  error
		want int
	}{
		{"no error", nil, 0},
		{"a plain error", errors.New("open /x: permission denied"), 1},
		{"a typed error", apperr.New(apperr.Remote, "fetch failed"), 5},
		{"a typed error in context", fmt.Errorf("cannot pull: %w", apperr.New(apperr.Remote, "fetch failed")), 5},
		{"a profile that is not there", &resolve.NotFoundError{Name: "glmm"}, 3},
		{"a value the key does not open", &crypto.DecryptError{}, 4},
		{"no key", fmt.Errorf("%w (encrypted: A)", app.ErrNoKey), 4},
		{"a policy refusal", &config.PolicyError{}, 3},
		{"an untrusted write", &config.UntrustedError{}, 3},
	} {
		t.Run(tt.row, func(t *testing.T) {
			if got := exitStatus(tt.err); got != tt.want {
				t.Fatalf("exitStatus = %d, want %d (err: %v)", got, tt.want, tt.err)
			}
		})
	}
}

// TestExitStatusCobra: a mistake in the invocation that the command parser
// reports is a usage mistake, whatever the parser's own wording. Each case
// goes through the whole command line, the way main runs it.
func TestExitStatusCobra(t *testing.T) {
	for _, tt := range []struct {
		what string
		args []string
	}{
		{"an unknown flag", []string{"encrypt", "--nope"}},
		{"a wrong number of arguments", []string{"import"}},
		{"an unknown command", []string{"enver-unknown"}},
	} {
		t.Run(tt.what, func(t *testing.T) {
			en := newCLI()
			en.rootCmd.SetArgs(tt.args)
			_, err := en.execute()
			if err == nil {
				t.Fatalf("%s was accepted", tt.what)
			}
			if got := exitStatus(err); got != int(apperr.Usage) {
				t.Fatalf("%s exits %d, want %d (err: %v)", tt.what, got, apperr.Usage, err)
			}
		})
	}
}

// TestExitStatusFlagConflict: flags that cannot go together are a usage
// mistake, refused before any command runs.
func TestExitStatusFlagConflict(t *testing.T) {
	_, err := workspace.New(workspace.Flags{Global: true, Local: true})
	if err == nil {
		t.Fatal("--global with --local was accepted")
	}
	if got := exitStatus(err); got != int(apperr.Usage) {
		t.Fatalf("exitStatus = %d, want %d (err: %v)", got, apperr.Usage, err)
	}
}

// TestExitStatusInteractiveOutsideTerminal: a command that needs a terminal
// and has none is a usage mistake.
func TestExitStatusInteractiveOutsideTerminal(t *testing.T) {
	en := newCLI()
	en.interactive = func() bool { return false }
	en.saveGlobalFlags(t)
	dir := t.TempDir()
	wd, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(wd) })
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"edit", "p"}, {"add"}} {
		en.rootCmd.SetArgs(args)
		err := en.rootCmd.Execute()
		if err == nil {
			t.Fatalf("%v ran without a terminal", args)
		}
		if got := exitStatus(err); got != int(apperr.Usage) {
			t.Fatalf("%v: exit %d, want %d (err: %v)", args, got, apperr.Usage, err)
		}
	}
}

// TestExitStatusValidate: validate's own failure is a configuration problem,
// in both of its forms.
func TestExitStatusValidate(t *testing.T) {
	for _, err := range []error{validateMergedError(t, true), runFileValidate(&bytes.Buffer{}, []string{filepath.Join(t.TempDir(), "none.yaml")}, false, render.Session{})} {
		if err == nil {
			t.Fatal("validate passed a config with errors")
		}
		if got := exitStatus(err); got != int(apperr.Config) {
			t.Fatalf("exitStatus = %d, want %d (err: %v)", got, apperr.Config, err)
		}
	}
}

// validateMergedError returns what the merged form of validate returns on a
// global config holding an error.
func validateMergedError(t *testing.T, strict bool) error {
	t.Helper()
	en := newCLI()
	en.validateStrict = strict
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("profiles:\n  p:\n    extends: ghost\n    env:\n      A: \"1\"\n"), 0o600); err != nil {
		return err
	}
	ws, err := workspace.New(workspace.Flags{ConfigPath: path})
	if err != nil {
		return err
	}
	return en.validateMerged(ws, &strings.Builder{}, &strings.Builder{})
}
