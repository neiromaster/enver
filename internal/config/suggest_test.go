package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/apperr"
)

// A profile that is not there is refused with the fact alone in its text; what
// to do about it travels next to the fact, as a next step: a sentence for a
// guess or a list, a command for the pull that would supply the profile. The
// shell prints the next step on its own line, with the flags of the session.

type notFoundCase struct {
	name  string
	cfg   Config
	query string
	fact  string
	hint  apperr.Hint
}

func suggestCases() []notFoundCase {
	cfgWith := func(names ...string) Config {
		c := Config{Profiles: map[string]Profile{}}
		for _, n := range names {
			c.Profiles[n] = Profile{Env: map[string]string{"A": "1"}}
		}
		return c
	}
	text := func(s string) apperr.Hint { return apperr.Hint{Text: s} }
	return []notFoundCase{
		{"one edit", cfgWith("prod", "dev"), "prdo", `profile "prdo" not found`, text(`did you mean "prod"?`)},
		{"shared prefix", cfgWith("base-anthropic", "other"), "base", `profile "base" not found`, text(`did you mean "base-anthropic"?`)},
		{"fewest edits wins", cfgWith("work", "worker"), "wrok", `profile "wrok" not found`, text(`did you mean "work"?`)},
		{"tie sorts first", cfgWith("dev2", "dev1"), "dev", `profile "dev" not found`, text(`did you mean "dev1"?`)},
		{"nothing close lists all", cfgWith("prod", "dev"), "zzzzz", `profile "zzzzz" not found`, text(`available: dev, prod`)},
		{"too many to list", cfgWith("a1", "a2", "a3", "a4", "a5", "a6", "a7", "a8", "a9", "b10", "b11"), "zzzzz", `profile "zzzzz" not found`, apperr.Hint{}},
		{"no profiles", cfgWith(), "x", `profile "x" not found`, apperr.Hint{}},
	}
}

func TestProfileNotFoundSuggests(t *testing.T) {
	for _, c := range suggestCases() {
		err := c.cfg.profileNotFound(c.query)
		checkNotFound(t, c, err)
	}
}

// checkNotFound fails unless err is the refusal of class config whose text is
// the fact alone and whose next step is the one wanted.
func checkNotFound(t *testing.T, c notFoundCase, err error) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: no error", c.name)
	}
	typed, ok := errors.AsType[*apperr.Error](err)
	if !ok || typed.Code != apperr.Config {
		t.Fatalf("%s: %v is not a refusal of class config", c.name, err)
	}
	if typed.Msg != c.fact {
		t.Errorf("%s: text = %q, want %q", c.name, typed.Msg, c.fact)
	}
	if typed.Hint.Text != c.hint.Text {
		t.Errorf("%s: next step as a sentence = %q, want %q", c.name, typed.Hint.Text, c.hint.Text)
	}
	switch {
	case c.hint.Run == nil && typed.Hint.Run != nil:
		t.Errorf("%s: next step is the command %v, want none", c.name, typed.Hint.Run)
	case c.hint.Run != nil && typed.Hint.Run == nil:
		t.Errorf("%s: no command in the next step, want %v", c.name, c.hint.Run)
	case c.hint.Run != nil:
		if typed.Hint.Run.Verb != c.hint.Run.Verb || strings.Join(typed.Hint.Run.Args, " ") != strings.Join(c.hint.Run.Args, " ") {
			t.Errorf("%s: next step is %v, want %v", c.name, typed.Hint.Run, c.hint.Run)
		}
	}
}

// The stack view refuses a name no layer holds the same way: the fact names
// the profile, the next step is the guess, and nothing of the next step is in
// the text. A parent of a declared record whose content was never pulled
// gets the pull as its next step.
func TestStackViewNotFoundCarriesItsNextStep(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	body := "remotes:\n  llm:\n    url: https://example.com/llm.yaml\nprofiles:\n  base: {env: {A: b}}\n  dev: {extends: base, env: {K: f}}\n"
	if err := os.WriteFile(cfgPath, []byte(body), 0o600); err != nil { //nolint:gosec // a test temp dir
		t.Fatal(err)
	}
	v, err := LoadStack(cfgPath, false, "")
	if err != nil {
		t.Fatal(err)
	}
	_, err = v.Resolve([]string{"bsae"})
	checkNotFound(t, notFoundCase{name: "typo", fact: `profile "bsae" not found`, hint: apperr.Hint{Text: `did you mean "base"?`}}, err)

	_, err = v.Resolve([]string{"llm/base"})
	checkNotFound(t, notFoundCase{name: "record never pulled", fact: `profile "llm/base" not found`, hint: apperr.Hint{Run: &apperr.Command{Verb: "pull", Args: []string{"llm"}}}}, err)
}
