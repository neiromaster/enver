package app

import (
	"errors"
	"testing"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
)

// An unmet requirement refuses the run with the configuration class, groups
// the names by the profile that declared them in declaration order, and names
// the commands that set them.
func TestCheckRequiresRefusesUnmet(t *testing.T) {
	r := config.Resolved{Requires: []config.Requirement{
		{Name: "A", Profile: "p1"},
		{Name: "B", Profile: "p1"},
		{Name: "C", Secret: true, Profile: "p2"},
	}}
	err := CheckRequires(r, Options{})
	if err == nil {
		t.Fatal("CheckRequires = nil, want a refusal")
	}
	want := `profile "p1" requires A, B; profile "p2" requires C`
	if err.Error() != want {
		t.Fatalf("CheckRequires = %q, want %q", err.Error(), want)
	}
	if code := apperr.CodeOf(err); code != apperr.Config {
		t.Fatalf("code = %v, want the configuration class", code)
	}
	typed, ok := errors.AsType[*apperr.Error](err)
	if !ok {
		t.Fatalf("err = %T, want the package of errors", err)
	}
	if typed.Hint.Text != "enver edit p1, or enver import <file> p1" {
		t.Fatalf("hint = %+v", typed.Hint)
	}
}

// A requirement the resolved env supplies is met; a required secret stored in
// plaintext warns, once per name in declaration order, and the run goes on.
func TestCheckRequiresEnvSupplied(t *testing.T) {
	r := config.Resolved{
		Env: map[string]string{"A": "v", "S": "plain", "T": "plain"},
		Requires: []config.Requirement{
			{Name: "A", Profile: "p1"},
			{Name: "S", Secret: true, Profile: "p1"},
			{Name: "T", Secret: true, Profile: "p2"},
		},
	}
	var warned [][]config.Warning
	opts := Options{Warn: func(w []config.Warning) { warned = append(warned, w) }}
	if err := CheckRequires(r, opts); err != nil {
		t.Fatalf("CheckRequires = %v", err)
	}
	if len(warned) != 1 || len(warned[0]) != 2 {
		t.Fatalf("warnings = %+v, want one call with two warnings", warned)
	}
	want := []string{
		`profile "p1" requires S as a secret; it is stored in plaintext`,
		`profile "p2" requires T as a secret; it is stored in plaintext`,
	}
	for i, w := range want {
		if warned[0][i].Text != w {
			t.Errorf("warning[%d] = %q, want %q", i, warned[0][i].Text, w)
		}
	}
}

// A requirement the process environment supplies closes silently, with no
// warning even when it expects a secret.
func TestCheckRequiresFromProcessEnv(t *testing.T) {
	t.Setenv("ENVER_TEST_REQUIRES_SHELL", "from-shell")
	r := config.Resolved{Requires: []config.Requirement{{Name: "ENVER_TEST_REQUIRES_SHELL", Secret: true, Profile: "p1"}}}
	var warned [][]config.Warning
	opts := Options{Warn: func(w []config.Warning) { warned = append(warned, w) }}
	if err := CheckRequires(r, opts); err != nil {
		t.Fatalf("CheckRequires = %v", err)
	}
	if len(warned) != 0 {
		t.Fatalf("warnings = %+v, want none", warned)
	}
}

// A required secret stored marked or encrypted is what the requires expected,
// so it warns nothing; a plain requirement is never checked for a mark.
func TestCheckRequiresSecretMarksSilenceTheWarning(t *testing.T) {
	cases := []struct {
		name string
		r    config.Resolved
	}{
		{"marked", config.Resolved{
			Env:      map[string]string{"S": "v"},
			Marked:   map[string]bool{"S": true},
			Requires: []config.Requirement{{Name: "S", Secret: true, Profile: "p1"}},
		}},
		{"encrypted", config.Resolved{
			Env:       map[string]string{"S": "v"},
			Encrypted: map[string]bool{"S": true},
			Requires:  []config.Requirement{{Name: "S", Secret: true, Profile: "p1"}},
		}},
		{"plain requirement", config.Resolved{
			Env:      map[string]string{"S": "v"},
			Requires: []config.Requirement{{Name: "S", Profile: "p1"}},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var warned [][]config.Warning
			opts := Options{Warn: func(w []config.Warning) { warned = append(warned, w) }}
			if err := CheckRequires(tc.r, opts); err != nil {
				t.Fatalf("CheckRequires = %v", err)
			}
			if len(warned) != 0 {
				t.Fatalf("warnings = %+v, want none", warned)
			}
		})
	}
}

// Without a warning sink the plaintext fact is dropped, not panicked on.
func TestCheckRequiresWithoutSink(t *testing.T) {
	r := config.Resolved{
		Env:      map[string]string{"S": "v"},
		Requires: []config.Requirement{{Name: "S", Secret: true, Profile: "p1"}},
	}
	if err := CheckRequires(r, Options{}); err != nil {
		t.Fatalf("CheckRequires = %v", err)
	}
}
