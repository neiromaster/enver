package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/model"
)

// validate reports the names a profile requires and no layer supplies, in
// declaration order; a variable the process environment exports closes the
// requirement and leaves the profile clean.
func TestValidateReportsUnmetRequires(t *testing.T) {
	cfg := Config{Profiles: map[string]Profile{
		"p": {
			Env: map[string]string{"ENVER_TEST_REQ_B": "v"},
			Requires: []model.Requirement{
				{Name: "ENVER_TEST_REQ_A", Secret: true},
				{Name: "ENVER_TEST_REQ_B"},
				{Name: "ENVER_TEST_REQ_C"},
			},
		},
	}}
	var found []Issue
	for _, is := range Validate(cfg) {
		if is.Kind == KindRequiresUnmet {
			found = append(found, is)
		}
	}
	if len(found) != 1 || found[0].Profile != "p" || found[0].Severity != SeverityWarning || found[0].Detail != "ENVER_TEST_REQ_A, ENVER_TEST_REQ_C" {
		t.Fatalf("issues = %+v, want one unmet-requires warning naming A, C", found)
	}
	if got := found[0].Reason(); got != "requires ENVER_TEST_REQ_A, ENVER_TEST_REQ_C" {
		t.Fatalf("Reason = %q", got)
	}

	t.Setenv("ENVER_TEST_REQ_A", "shell")
	t.Setenv("ENVER_TEST_REQ_C", "shell")
	for _, is := range Validate(cfg) {
		if is.Kind == KindRequiresUnmet {
			t.Fatalf("shell closes the requirement, still reported: %+v", is)
		}
	}
}

// An author's profile whose requires names a variable the same profile sets
// or unsets is a conflict finding, one per name.
func TestValidateOwnRequiresConflict(t *testing.T) {
	cfg := Config{Profiles: map[string]Profile{
		"set":   {Env: map[string]string{"A": "v", "K": "v"}, Requires: []model.Requirement{{Name: "A"}}},
		"unset": {Unset: []string{"A"}, Env: map[string]string{"K": "v"}, Requires: []model.Requirement{{Name: "A"}}},
		"ok":    {Env: map[string]string{"K": "v"}, Requires: []model.Requirement{{Name: "A"}}},
	}}
	got := map[string]int{}
	for _, is := range ValidateOwn(cfg) {
		if is.Kind == KindRequiresConflict {
			got[is.Profile]++
			if is.Target != "A" || is.Severity != SeverityWarning {
				t.Errorf("%s: issue = %+v, want a warning targeting A", is.Profile, is)
			}
			if want := `requires lists "A", which the profile also sets`; is.Reason() != want {
				t.Errorf("%s: Reason = %q, want %q", is.Profile, is.Reason(), want)
			}
		}
	}
	if got["set"] != 1 || got["unset"] != 1 || got["ok"] != 0 {
		t.Fatalf("conflicts = %v, want one each for set and unset and none for ok", got)
	}
}

// The global-only pass has no local file, so it leaves the requirement check
// to the merged pass: a variable the project's local config supplies must not
// read as missing there.
func TestValidateGlobalLeavesRequiresToTheMergedPass(t *testing.T) {
	dir := t.TempDir()
	globalPath := filepath.Join(dir, "global.yaml")
	body := "profiles:\n  p:\n    requires: [ENVER_TEST_REQ_SHELL]\n    env:\n      K: v\n"
	if err := os.WriteFile(globalPath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	issues, err := ValidateGlobal(globalPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, is := range issues {
		if is.Kind == KindRequiresUnmet {
			t.Fatalf("ValidateGlobal reported a requirement the merged pass owns: %+v", is)
		}
	}
}

// A file loaded the plain way decodes requires: with the secret mark kept in
// the requirement, in the scalar form too, and refuses a name that is not a
// valid variable.
func TestLoadFileDecodesRequires(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "c.yaml")
	body := "profiles:\n  p:\n    requires: [~API_TOKEN, DATABASE_URL]\n    env:\n      K: v\n  q:\n    requires: ~ONLY_TOKEN\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	wantP := []model.Requirement{{Name: "API_TOKEN", Secret: true}, {Name: "DATABASE_URL"}}
	if got := cfg.Profiles["p"].Requires; !slices.Equal(got, wantP) {
		t.Fatalf("p.Requires = %+v, want %+v", got, wantP)
	}
	wantQ := []model.Requirement{{Name: "ONLY_TOKEN", Secret: true}}
	if got := cfg.Profiles["q"].Requires; !slices.Equal(got, wantQ) {
		t.Fatalf("q.Requires = %+v, want %+v", got, wantQ)
	}

	bad := filepath.Join(dir, "bad.yaml")
	if err := os.WriteFile(bad, []byte("profiles:\n  p:\n    requires: [\"BAD-NAME\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFile(bad); err == nil || !strings.Contains(err.Error(), `requires invalid env key name "BAD-NAME"`) {
		t.Fatalf("err = %v, want the invalid requires name refused", err)
	}
}

// A profile that only declares what it requires is not an empty profile.
func TestRequiresOnlyProfileIsNotEmpty(t *testing.T) {
	cfg := Config{Profiles: map[string]Profile{
		"p": {Requires: Requirements{{Name: "ENVER_TEST_ONLY_A"}}},
	}}
	for _, is := range ValidateOwn(cfg) {
		if is.Kind == KindEmpty {
			t.Fatalf("a requires-only profile reported as empty: %+v", is)
		}
	}
}

// FromModel carries requires into the profile the per-file checks read.
func TestFromModelKeepsRequires(t *testing.T) {
	cfg := FromModel(model.Document{Profiles: map[model.ProfileName]model.Profile{
		"p": {Requires: []model.Requirement{{Name: "A", Secret: true}}},
	}})
	got := cfg.Profiles["p"].Requires
	want := []model.Requirement{{Name: "A", Secret: true}}
	if !slices.Equal(got, want) {
		t.Fatalf("Requires = %+v, want %+v", got, want)
	}
}
