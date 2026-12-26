package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/store"
)

// onlyGlobal is the fixture of the key filter: a default profile holding a
// plain value, a marked plaintext secret and a key its child unsets.
const onlyGlobal = `default: base
profiles:
  base:
    env:
      API_URL: https://api.example.com
      ~TOKEN: plain-secret-1
      DEBUG: "1"
  prod:
    extends: [base]
    unset: [DEBUG]
    env:
      API_URL: https://prod.example.com
`

// showOnlyFixture writes onlyGlobal and isolates the command from the real
// config directory and key.
func showOnlyFixture(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("ENVER_KEY", "")
	cfg := filepath.Join(dir, "config.yaml")
	writeDoc(t, cfg, onlyGlobal)
	return dir, cfg
}

// TestShowOnlyFiltersTheKeys pins the filter in every spelling: the repeated
// flag and its short form, separate words and the equals form. The listing
// keeps the composition header of the whole profile, the chosen live key with
// its provenance, and the chosen unset as its tombstone; nothing of the keys
// that were not asked for is printed.
func TestShowOnlyFiltersTheKeys(t *testing.T) {
	for _, args := range [][]string{
		{"show", "--only", "API_URL", "--only", "DEBUG", "prod"},
		{"show", "-k", "API_URL", "-k", "DEBUG", "prod"},
		{"show", "--only=API_URL", "-k", "DEBUG", "prod"},
	} {
		en := newCLI()
		dir, cfg := showOnlyFixture(t)
		var warnings bytes.Buffer
		en.errorOut = &warnings
		out, err := en.runCommand(t, append([]string{"--config", cfg, "--chdir", dir}, args...)...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if warnings.Len() != 0 {
			t.Errorf("%v printed to stderr: %q", args, warnings.String())
		}
		want := "# profile: prod → base\n" +
			"API_URL=https://prod.example.com  # from prod (global)\n" +
			"# DEBUG — unset by \"prod\""
		if out != want {
			t.Errorf("%v printed:\n%s\nwant:\n%s", args, out, want)
		}
	}
}

// TestShowOnlyFiltersTheJSONKeys pins the filter in the machine listing: the
// env and the provenance of the chosen key alone, under the label and chain
// of the whole composition.
func TestShowOnlyFiltersTheJSONKeys(t *testing.T) {
	en := newCLI()
	dir, cfg := showOnlyFixture(t)
	out, err := en.runCommand(t, "--config", cfg, "--chdir", dir, "show", "--format", "json", "--only", "API_URL", "prod")
	if err != nil {
		t.Fatalf("show: %v", err)
	}
	var got showDoc
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	if len(got.Env) != 1 || got.Env["API_URL"] != "https://prod.example.com" {
		t.Errorf("env = %v, want API_URL alone", got.Env)
	}
	if strings.Contains(out, "TOKEN") || strings.Contains(out, "DEBUG") || strings.Contains(out, "LOCAL_ONLY") {
		t.Errorf("JSON listing carries a key that was not asked for:\n%s", out)
	}
	if got.Profile != "prod" || len(got.Chain) != 2 || got.Chain[0] != "prod" || got.Chain[1] != "base" {
		t.Errorf("profile/chain = %q/%v, want the composition unchanged", got.Profile, got.Chain)
	}
}

// TestShowOnlyRefusesAnUnknownKey pins the refusal: nothing is printed, the
// class is the one of a config problem, the fact names the key and the
// profile, and the next step is the nearest key or the list of keys there are.
func TestShowOnlyRefusesAnUnknownKey(t *testing.T) {
	cases := []struct {
		name string
		only string
		fact string
		hint string
	}{
		{"nothing close", "NOPE", `key "NOPE" not found in profile "prod"`, "available: API_URL, DEBUG, TOKEN"},
		{"a near miss", "API_URLS", `key "API_URLS" not found in profile "prod"`, `did you mean "API_URL"?`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			en := newCLI()
			dir, cfg := showOnlyFixture(t)
			out, err := en.runCommand(t, "--config", cfg, "--chdir", dir, "show", "--only", c.only, "prod")
			var coded *apperr.Error
			if !errors.As(err, &coded) || coded.Code != apperr.Config {
				t.Fatalf("show --only %s must refuse with the class of a config problem, got %v", c.only, err)
			}
			if err.Error() != c.fact {
				t.Errorf("fact = %q, want %q", err.Error(), c.fact)
			}
			if coded.Hint.Text != c.hint {
				t.Errorf("hint = %q, want %q", coded.Hint.Text, c.hint)
			}
			if out != "" {
				t.Errorf("a refused listing printed:\n%s", out)
			}
		})
	}
}

// TestShowKeysOnlyPrintsNames pins --keys-only: the live keys of the
// composition, sorted, one name per line, with no header, no values and no
// tombstones — and no plaintext warning, since no value was shown.
func TestShowKeysOnlyPrintsNames(t *testing.T) {
	en := newCLI()
	dir, cfg := showOnlyFixture(t)
	var warnings bytes.Buffer
	en.errorOut = &warnings
	out, err := en.runCommand(t, "--config", cfg, "--chdir", dir, "show", "--keys-only", "prod")
	if err != nil {
		t.Fatalf("show: %v", err)
	}
	if want := "API_URL\nTOKEN"; out != want {
		t.Errorf("keys-only listing = %q, want %q", out, want)
	}
	if warnings.Len() != 0 {
		t.Errorf("keys-only printed to stderr: %q", warnings.String())
	}
}

// TestShowKeysOnlyNarrowsAndRefuses pins --keys-only beside the filter: the
// names of the chosen keys alone, and the same refusal for a key that is not
// there.
func TestShowKeysOnlyNarrowsAndRefuses(t *testing.T) {
	en := newCLI()
	dir, cfg := showOnlyFixture(t)
	var warnings bytes.Buffer
	en.errorOut = &warnings
	out, err := en.runCommand(t, "--config", cfg, "--chdir", dir, "show", "--keys-only", "-k", "TOKEN", "-k", "DEBUG", "prod")
	if err != nil {
		t.Fatalf("show: %v", err)
	}
	if want := "TOKEN"; out != want {
		t.Errorf("keys-only listing of TOKEN and DEBUG = %q, want %q (an unset is no live name)", out, want)
	}
	if warnings.Len() != 0 {
		t.Errorf("keys-only printed to stderr: %q", warnings.String())
	}

	en2 := newCLI()
	_, err = en2.runCommand(t, "--config", cfg, "--chdir", dir, "show", "--keys-only", "-k", "NOPE", "prod")
	var coded *apperr.Error
	if !errors.As(err, &coded) || coded.Code != apperr.Config {
		t.Fatalf("an unknown key under --keys-only must refuse as a config problem, got %v", err)
	}
}

// TestShowKeysOnlyRefusesTheJSONFormat pins the combination the flag does not
// have: the JSON shape always carries the values, so asking for names alone in
// JSON is a mistake in the invocation, refused before anything is resolved.
func TestShowKeysOnlyRefusesTheJSONFormat(t *testing.T) {
	en := newCLI()
	dir, cfg := showOnlyFixture(t)
	out, err := en.runCommand(t, "--config", cfg, "--chdir", dir, "show", "--keys-only", "--format", "json", "prod")
	var coded *apperr.Error
	if !errors.As(err, &coded) || coded.Code != apperr.Usage {
		t.Fatalf("--keys-only with --format json must be a usage refusal, got %v", err)
	}
	if err.Error() != "--keys-only cannot be combined with --format json" {
		t.Errorf("fact = %q", err.Error())
	}
	if out != "" {
		t.Errorf("a refused invocation printed:\n%s", out)
	}
}

// TestShowOnlyScopesThePlaintextWarning pins the warning to what was shown: a
// filtered listing warns about the marked plaintext values among the rows it
// prints, and stays quiet when the marked value is not one of them.
func TestShowOnlyScopesThePlaintextWarning(t *testing.T) {
	for _, c := range []struct {
		only    string
		warning bool
	}{
		{"TOKEN", true},
		{"API_URL", false},
	} {
		en := newCLI()
		dir, cfg := showOnlyFixture(t)
		var warnings bytes.Buffer
		en.errorOut = &warnings
		out, err := en.runCommand(t, "--config", cfg, "--chdir", dir, "show", "--only", c.only, "prod")
		if err != nil {
			t.Fatalf("show --only %s: %v", c.only, err)
		}
		if got := strings.Contains(warnings.String(), "warning: 1 marked value is stored in plaintext"); got != c.warning {
			t.Errorf("show --only %s: warning shown = %v, want %v (stderr: %q, stdout: %q)", c.only, got, c.warning, warnings.String(), out)
		}
	}
}

// TestShowOnlyBesideTheGlobalKeyFlag pins that the filter lives under its own
// name: the global --key flag still names the key file in the same run that
// passes -k, so the key opens the encrypted value and the filter selects the
// key asked for.
func TestShowOnlyBesideTheGlobalKeyFlag(t *testing.T) {
	en := newCLI()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("ENVER_KEY", "")
	keyPath := filepath.Join(dir, "key")
	if err := store.GenerateKey(keyPath, true); err != nil {
		t.Fatalf("generate key: %v", err)
	}
	key, salt, err := store.LoadKey(keyPath)
	if err != nil {
		t.Fatalf("load key: %v", err)
	}
	sealed, err := crypto.EncryptValue("secret", "TOKEN", key, salt, crypto.CurrentParams)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	cfg := filepath.Join(dir, "config.yaml")
	writeDoc(t, cfg, fmt.Sprintf("profiles:\n  work:\n    env:\n      TOKEN: %s\n      PLAIN: kept\n", sealed))
	var warnings bytes.Buffer
	en.errorOut = &warnings
	out, err := en.runCommand(t, "--config", cfg, "--key", keyPath, "--chdir", dir, "show", "-k", "PLAIN", "work")
	if err != nil {
		t.Fatalf("show: %v", err)
	}
	if want := "# profile: work\nPLAIN=kept  # from work (global)"; out != want {
		t.Errorf("show -k beside --key printed:\n%s\nwant:\n%s", out, want)
	}
	if warnings.Len() != 0 {
		t.Errorf("stderr = %q, want nothing", warnings.String())
	}
}
