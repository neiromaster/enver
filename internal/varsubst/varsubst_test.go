package varsubst

import (
	"errors"
	"testing"
)

func testLookup(m map[string]string) func(string) (expansion, bool) {
	return func(name string) (expansion, bool) {
		v, ok := m[name]
		return expansion{text: v}, ok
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
		if got := expandValue(c.in, lk).text; got != c.want {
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
		if got := expandValue(c.in, lk).text; got != c.want {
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

// TestExpandCyclesBetweenKeysAreEmpty: a reference loop through other keys is
// still a cycle and resolves to empty, whatever the process holds under those
// names — only a value's own name reaches the process environment.
func TestExpandCyclesBetweenKeysAreEmpty(t *testing.T) {
	osEnv := map[string]string{"A": "proc-a", "B": "proc-b", "C": "proc-c"}
	for _, env := range []map[string]string{
		{"A": "$B", "B": "$A"},
		{"A": "$B", "B": "$C", "C": "$A"},
	} {
		out := Expand(env, osEnv)
		for k := range env {
			if out[k] != "" {
				t.Errorf("%v: a cycle should resolve empty, %s = %q", env, k, out[k])
			}
		}
	}
	// The reference that closes the loop is what is unset, and a braced
	// operator sees exactly that: each key resolves with itself as the start.
	if out := Expand(map[string]string{"A": "${B:-x}", "B": "${A:+y}"}, osEnv); out["A"] != "x" || out["B"] != "y" {
		t.Errorf("A = %q, B = %q, want x and y", out["A"], out["B"])
	}
	// Inside a loop a value's own name still means the process value; only
	// the way back through the other key is cut, and each key is the start of
	// its own resolution.
	if out := Expand(map[string]string{"A": "$A/$B", "B": "[$A]"}, osEnv); out["A"] != "proc-a/[]" || out["B"] != "[proc-a/]" {
		t.Errorf("A = %q, B = %q, want proc-a/[] and [proc-a/]", out["A"], out["B"])
	}
}

// TestExpandSelfReferenceReadsTheProcessEnv: a value naming its own key
// starts from what the process already holds for that name, so a profile can
// put one entry in front of PATH without knowing the rest of it. Only the
// value's own name reads the process that way: another key's reference still
// gets the profile value, and without a process value the name is unset.
func TestExpandSelfReferenceReadsTheProcessEnv(t *testing.T) {
	osEnv := map[string]string{"PATH": "/usr/bin:/bin", "A": "x"}
	out := Expand(map[string]string{
		"PATH": "/tools:$PATH",
		// From another key, the reference gets the profile value, as always.
		"TAIL": "${PATH}/s",
		"A":    "<${A}>",
		// No process value under the name: it is unset.
		"C":   "${C:-fallback}",
		"HAS": "${A:+has}",
	}, osEnv)
	want := map[string]string{"PATH": "/tools:/usr/bin:/bin", "TAIL": "/tools:/usr/bin:/bin/s", "A": "<x>", "C": "fallback", "HAS": "has"}
	for k, w := range want {
		if out[k] != w {
			t.Errorf("%s = %q, want %q", k, out[k], w)
		}
	}
	if out := Expand(map[string]string{"A": "$A"}, nil); out["A"] != "" {
		t.Errorf("with no process value the name is unset, got %q", out["A"])
	}
	// The process value is a leaf, never expanded again.
	if out := Expand(map[string]string{"PATH": "/x:$PATH"}, map[string]string{"PATH": "$HOME"}); out["PATH"] != "/x:$HOME" {
		t.Errorf("PATH = %q, want /x:$HOME", out["PATH"])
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

func TestEvalBracedUnsupportedOperatorSkipsLookup(t *testing.T) {
	calls := 0
	got := evalBraced("S.foo", func(string) (expansion, bool) {
		calls++
		return expansion{text: "synthetic-secret", sensitive: true}, true
	})
	if got != (expansion{text: "${S.foo}"}) || calls != 0 {
		t.Fatalf("expected a literal without lookup; lookup called %d times", calls)
	}
}

func TestExpandRulesUnsupportedOperatorIsLiteral(t *testing.T) {
	rules := Rules{
		Restricted: func(k string) bool { return k == "H" },
		Secret:     func(k string) bool { return k == "S" },
	}
	got, err := ExpandRules(map[string]string{"H": "${S.foo}", "S": "synthetic-secret"}, nil, rules)
	if err != nil || got["H"] != "${S.foo}" {
		t.Fatal("unsupported form was evaluated")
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

// TestExpandRulesRestrictedSelfReferenceSkipsProcessEnv: a restricted value
// never reads the process environment, its own name included. A user's value
// keeps reading it by its own rules, even when a restricted value refers to it.
func TestExpandRulesRestrictedSelfReferenceSkipsProcessEnv(t *testing.T) {
	env := map[string]string{"R": "r$R", "V": "${V:-none}", "U": "$U/u"}
	rules := Rules{Restricted: func(k string) bool { return k == "R" || k == "V" }}
	osEnv := map[string]string{"R": "proc-r", "V": "proc-v", "U": "proc-u"}
	got, err := ExpandRules(env, osEnv, rules)
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{"R": "r", "V": "none", "U": "proc-u/u"} {
		if got[k] != want {
			t.Errorf("%s = %q, want %q", k, got[k], want)
		}
	}
	env = map[string]string{"R": "${DIR}/x", "DIR": "$DIR!"}
	rules = Rules{Restricted: func(k string) bool { return k == "R" }}
	got, err = ExpandRules(env, map[string]string{"DIR": "/h"}, rules)
	if err != nil {
		t.Fatal(err)
	}
	if got["R"] != "/h!/x" || got["DIR"] != "/h!" {
		t.Errorf("R = %q, DIR = %q, want /h!/x and /h!", got["R"], got["DIR"])
	}
}

func TestExpandPreviewSelectedValues(t *testing.T) {
	rules := Rules{Secret: func(k string) bool { return k == "S" }}
	for _, tc := range []struct {
		expr, want string
		derived    bool
	}{
		{"$COPY/$MODE", "value/public", true},
		{"${MODE:-$S}", "public", false},
		{"${MISSING:-${COPY}}", "value", true},
		{"${S:-public}", "value", true},
		{"${S-public}", "value", true},
		{"${EMPTY-$S}", "", false},
		{"${EMPTY:-$S}", "value", true},
		{"${S:+configured}", "configured", false},
		{"${COPY+configured}", "configured", false},
		{"${MODE:+$S}", "value", true},
		{"${EMPTY+$COPY}", "value", true},
		{"${EMPTY:+$S}", "", false},
		{"$$S", "$S", false},
		{"${S:invalid}", "${S:invalid}", false},
	} {
		env := map[string]string{"S": "value", "COPY": "$S", "MODE": "public", "EMPTY": "", "OUT": tc.expr}
		values, derived, err := ExpandPreview(env, nil, rules)
		if err != nil || values["OUT"] != tc.want || derived["OUT"] != tc.derived || !derived["COPY"] || derived["S"] {
			t.Errorf("wrong expansion or sensitivity for %s", tc.expr)
		}
	}
}

func TestExpandPreviewRestrictedCondition(t *testing.T) {
	rules := Rules{Restricted: func(k string) bool { return k == "REMOTE" }, Secret: func(k string) bool { return k == "S" }}
	env := map[string]string{"REMOTE": "$CHECK", "CHECK": "${S:+configured}", "S": "value"}
	values, derived, err := ExpandPreview(env, nil, rules)
	var ref *SecretRefError
	if !errors.As(err, &ref) || ref.Key != "REMOTE" || ref.Ref != "S" || values != nil || derived != nil {
		t.Fatal("restricted condition must still refuse secret reads")
	}
}
