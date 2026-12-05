package varsubst

import (
	"errors"
	"testing"
)

func testLookup(m map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		v, ok := m[name]
		return v, ok
	}
}

func TestExpandValueBare(t *testing.T) {
	lk := testLookup(map[string]string{"HOST": "db", "EMPTY": ""})
	cases := []struct{ in, want string }{
		{"plain", "plain"},
		{"$HOST", "db"},
		{"pre-$HOST-post", "pre-db-post"},
		{"$MISSING", ""},           // undefined -> empty
		{"a$$b", "a$b"},            // $$ literal $
		{"$$$HOST", "$db"},         // $$ then $HOST
		{"$(whoami)", "$(whoami)"}, // not a ref -> literal
		{"$5", "$5"},               // digit after $ -> literal
		{"trailing$", "trailing$"}, // trailing $ literal
	}
	for _, c := range cases {
		if got := expandValue(c.in, lk); got != c.want {
			t.Errorf("expandValue(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestExpandValueBraced(t *testing.T) {
	lk := testLookup(map[string]string{"SET": "v", "EMPTY": ""})
	cases := []struct{ in, want string }{
		{"${SET}", "v"},
		{"${MISSING}", ""},
		{"${EMPTY:-def}", "def"},     // empty -> default
		{"${SET:-def}", "v"},         // set non-empty -> value
		{"${EMPTY-def}", ""},         // set (even empty) -> value
		{"${MISSING-def}", "def"},    // unset -> default
		{"${SET:+alt}", "alt"},       // set non-empty -> alt
		{"${EMPTY:+alt}", ""},        // empty -> nothing
		{"${EMPTY+alt}", "alt"},      // set (even empty) -> alt
		{"${MISSING+alt}", ""},       // unset -> nothing
		{"${SET:-$EMPTY}", "v"},      // operand expanded
		{"${unclosed", "${unclosed"}, // no closing brace -> literal

		{"${SET:-${MISSING}}", "v"}, // nested operand skipped when value wins
		{"${MISSING:-${SET}}", "v"}, // nested operand expanded
		{"${EMPTY:-${SET}}", "v"},   // empty -> nested default
		{"${SET:+${MISSING}}", ""},  // nested alt expanded to empty
		{"${MISSING:-{a}}", "{a}"},  // literal brace in operand
		{"${A:-${B}", "${A:-${B}"},  // unclosed nested -> literal
	}
	for _, c := range cases {
		if got := expandValue(c.in, lk); got != c.want {
			t.Errorf("expandValue(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestExpandPrecedenceAndRefs(t *testing.T) {
	env := map[string]string{
		"DB_HOST": "localhost",
		"DB_URL":  "postgres://$DB_HOST/db", // intra-profile ref
		"TOKEN":   "$SECRET",                // resolves from osEnv
	}
	osEnv := map[string]string{"SECRET": "sk-live", "DB_HOST": "ignored"}
	out := Expand(env, osEnv)
	if out["DB_URL"] != "postgres://localhost/db" {
		t.Errorf("DB_URL = %q, want postgres://localhost/db (profile wins)", out["DB_URL"])
	}
	if out["TOKEN"] != "sk-live" {
		t.Errorf("TOKEN = %q, want sk-live (osEnv fallback)", out["TOKEN"])
	}
	if out["DB_HOST"] != "localhost" {
		t.Errorf("DB_HOST = %q, want localhost", out["DB_HOST"])
	}
}

func TestExpandForwardRefAndFixpoint(t *testing.T) {
	// DB_URL references DB_HOST which sorts after it; depth-first must still resolve.
	env := map[string]string{"DB_URL": "$DB_HOST/db", "DB_HOST": "h"}
	if out := Expand(env, nil); out["DB_URL"] != "h/db" {
		t.Errorf("forward ref: DB_URL = %q, want h/db", out["DB_URL"])
	}
}

func TestExpandCyclesAndSelfEmpty(t *testing.T) {
	out := Expand(map[string]string{"A": "$B", "B": "$A"}, nil) // 2-key cycle
	if out["A"] != "" || out["B"] != "" {
		t.Errorf("cycle should resolve empty: A=%q B=%q", out["A"], out["B"])
	}
	out = Expand(map[string]string{"A": "$A"}, nil) // self-ref
	if out["A"] != "" {
		t.Errorf("self-ref should resolve empty: A=%q", out["A"])
	}
}

func TestExpandUndefinedEmpty(t *testing.T) {
	if out := Expand(map[string]string{"A": "$NOPE"}, nil); out["A"] != "" {
		t.Errorf("undefined should be empty: A=%q", out["A"])
	}
}

func TestExpandRulesRestrictedSkipsProcessEnv(t *testing.T) {
	env := map[string]string{"R": "${HOME}", "U": "${HOME}/a"}
	rules := Rules{Restricted: func(k string) bool { return k == "R" }}
	got, err := ExpandRules(env, map[string]string{"HOME": "/h"}, rules)
	if err != nil {
		t.Fatal(err)
	}
	if got["R"] != "" || got["U"] != "/h/a" {
		t.Errorf("got %q", got)
	}
}

func TestExpandRulesRestrictedReadsPlainKeys(t *testing.T) {
	env := map[string]string{"URL": "https://h/${MODEL}", "MODEL": "m"}
	rules := Rules{Restricted: func(k string) bool { return k == "URL" }}
	got, err := ExpandRules(env, nil, rules)
	if err != nil {
		t.Fatal(err)
	}
	if got["URL"] != "https://h/m" {
		t.Errorf("URL = %q", got["URL"])
	}
}

func TestExpandRulesRestrictedSecretReference(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		ref  string
	}{
		{"direct", map[string]string{"H": "k=${API}", "API": "s"}, "API"},
		{"bare", map[string]string{"H": "k=$API", "API": "s"}, "API"},
		{"operand", map[string]string{"H": "${NOPE:-$API}", "API": "s"}, "API"},
		// A plain key of the user's that spells out a secret hands it over all
		// the same, so the rule follows the chain.
		{"through a plain key", map[string]string{"H": "${MID}", "MID": "${API}", "API": "s"}, "API"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rules := Rules{
				Restricted: func(k string) bool { return k == "H" },
				Secret:     func(k string) bool { return k == "API" },
			}
			_, err := ExpandRules(tt.env, nil, rules)
			var ref *SecretRefError
			if !errors.As(err, &ref) {
				t.Fatalf("err = %v, want a SecretRefError", err)
			}
			if ref.Key != "H" || ref.Ref != tt.ref {
				t.Errorf("got key %q ref %q", ref.Key, ref.Ref)
			}
		})
	}
}

func TestExpandRulesUserKeysReadSecrets(t *testing.T) {
	env := map[string]string{"H": "k=${API}", "API": "s"}
	rules := Rules{Secret: func(k string) bool { return k == "API" }}
	got, err := ExpandRules(env, nil, rules)
	if err != nil {
		t.Fatal(err)
	}
	if got["H"] != "k=s" {
		t.Errorf("H = %q", got["H"])
	}
}

func TestExpandRulesUserKeyUnderRemoteKeepsProcessEnv(t *testing.T) {
	// The user's own value reads the process environment by its own rules
	// even when a restricted value refers to it.
	env := map[string]string{"R": "${DIR}/x", "DIR": "${HOME}"}
	rules := Rules{Restricted: func(k string) bool { return k == "R" }}
	got, err := ExpandRules(env, map[string]string{"HOME": "/h"}, rules)
	if err != nil {
		t.Fatal(err)
	}
	if got["R"] != "/h/x" {
		t.Errorf("R = %q", got["R"])
	}
}

func TestExpandRulesFirstErrorIsStable(t *testing.T) {
	env := map[string]string{"B": "$S", "A": "$S", "S": "x"}
	rules := Rules{
		Restricted: func(k string) bool { return k != "S" },
		Secret:     func(k string) bool { return k == "S" },
	}
	for range 20 {
		_, err := ExpandRules(env, nil, rules)
		var ref *SecretRefError
		if !errors.As(err, &ref) || ref.Key != "A" {
			t.Fatalf("err = %v, want the first key in name order", err)
		}
	}
}

func TestExpandRulesSecretValueItselfIsFine(t *testing.T) {
	// A restricted secret's own value is not a reference to a secret.
	env := map[string]string{"T": "lit", "U": "$T"}
	rules := Rules{
		Restricted: func(string) bool { return true },
		Secret:     func(k string) bool { return k == "T" },
	}
	_, err := ExpandRules(env, nil, rules)
	var ref *SecretRefError
	if !errors.As(err, &ref) || ref.Key != "U" {
		t.Fatalf("err = %v", err)
	}
	delete(env, "U")
	if _, err := ExpandRules(env, nil, rules); err != nil {
		t.Fatal(err)
	}
}
