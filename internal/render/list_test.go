package render

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/config"
)

// writeConfig builds a global config file holding one profile and returns its
// path.
func writeConfig(t *testing.T, profile string, env map[string]string, setDefault bool) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := config.UpsertProfile(path, profile, config.Profile{Env: env}, setDefault, false); err != nil {
		t.Fatalf("UpsertProfile: %v", err)
	}
	return path
}

// loadView reads the stack of one global config file, the way a listing sees
// it.
func loadView(t *testing.T, path string) config.StackView {
	t.Helper()
	view, err := config.LoadStack(path, false, "")
	if err != nil {
		t.Fatalf("LoadStack: %v", err)
	}
	return view
}

func findListLine(out, profile string) string {
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		if len(f) == 0 {
			continue
		}
		i := 0
		if f[0] == "*" {
			i = 1
		}
		if i < len(f) && f[i] == profile {
			return l
		}
	}
	return ""
}

func TestListVarsColumn(t *testing.T) {
	// base: 1 own var; also the default.
	path := writeConfig(t, "base", map[string]string{"X": "1"}, true)
	// child extends base, 0 own vars → resolved total 1.
	if err := config.UpsertProfile(path, "child", config.Profile{Extends: config.Extends{"base"}}, false, false); err != nil {
		t.Fatalf("upsert child: %v", err)
	}
	// mix extends base, 2 own vars (A, B) → resolved total 3 (X + A + B).
	if err := config.UpsertProfile(path, "mix", config.Profile{Extends: config.Extends{"base"}, Env: map[string]string{"A": "1", "B": "2"}}, false, false); err != nil {
		t.Fatalf("upsert mix: %v", err)
	}
	// broken extends ghost (undefined) → resolve error, cell must say so instead
	// of blending in with parentless profiles.
	if err := config.UpsertProfile(path, "broken", config.Profile{Extends: config.Extends{"ghost"}}, false, false); err != nil {
		t.Fatalf("upsert broken: %v", err)
	}
	// basedata extends base: its name contains the extends string, which tripped
	// the old substring-based cell helper.
	if err := config.UpsertProfile(path, "basedata", config.Profile{Extends: config.Extends{"base"}, Env: map[string]string{"Y": "2"}}, false, false); err != nil {
		t.Fatalf("upsert basedata: %v", err)
	}

	var out bytes.Buffer
	if err := List(&out, loadView(t, path)); err != nil {
		t.Fatalf("List: %v", err)
	}

	header := strings.Split(out.String(), "\n")[0]
	varsCol := strings.Index(header, "VARS")
	if varsCol < 0 {
		t.Fatalf("missing VARS column in header:\n%s", out.String())
	}
	cases := []struct{ profile, want string }{
		{"base", "1"},
		{"child", "0 (→1)"},
		{"mix", "2 (→3)"},
		{"broken", "0 (→?)"},
		{"basedata", "1 (→2)"},
	}
	for _, c := range cases {
		line := findListLine(out.String(), c.profile)
		if line == "" {
			t.Fatalf("profile %q not found in output:\n%s", c.profile, out.String())
		}
		if got := strings.TrimRight(line[varsCol:], " "); got != c.want {
			t.Errorf("profile %q vars cell = %q, want %q (line: %q)", c.profile, got, c.want, line)
		}
	}

	if !strings.Contains(out.String(), "* = default") {
		t.Errorf("missing default footer:\n%s", out.String())
	}
}

// writeFencedConfig builds the unset-fencing fixture: base (one var, no unset)
// as the control, fenced (its only key stripped by its own unset list, no
// extends), and fencedext (same shape over a var-less parent so the extends
// branch resolves to an empty env).
func writeFencedConfig(t *testing.T) string {
	t.Helper()
	path := writeConfig(t, "base", map[string]string{"X": "1"}, false)
	// A copy may not set and unset one key, so the fenced key comes from a
	// parent and the profile's own unset hides it.
	if err := config.UpsertProfile(path, "src", config.Profile{Env: map[string]string{"A": "1"}}, false, false); err != nil {
		t.Fatalf("upsert src: %v", err)
	}
	if err := config.UpsertProfile(path, "fenced", config.Profile{Extends: config.Extends{"src"}, Unset: config.Unsets{"A"}}, false, false); err != nil {
		t.Fatalf("upsert fenced: %v", err)
	}
	if err := config.UpsertProfile(path, "bare", config.Profile{}, false, false); err != nil {
		t.Fatalf("upsert bare: %v", err)
	}
	if err := config.UpsertProfile(path, "fencedext", config.Profile{Extends: config.Extends{"bare", "src"}, Unset: config.Unsets{"A"}}, false, false); err != nil {
		t.Fatalf("upsert fencedext: %v", err)
	}
	return path
}

// TestListVarsColumnExcludesUnsetFenced pins list against show: a key fenced
// by the profile's own unset list is absent from the resolved env, so both the
// own count and the resolved count must exclude it.
func TestListVarsColumnExcludesUnsetFenced(t *testing.T) {
	path := writeFencedConfig(t)

	var out bytes.Buffer
	if err := List(&out, loadView(t, path)); err != nil {
		t.Fatalf("List: %v", err)
	}

	header := strings.Split(out.String(), "\n")[0]
	varsCol := strings.Index(header, "VARS")
	if varsCol < 0 {
		t.Fatalf("missing VARS column in header:\n%s", out.String())
	}
	cases := []struct{ profile, want string }{
		{"base", "1"},
		{"fenced", "0 (→0)"},
		{"fencedext", "0 (→0)"},
	}
	for _, c := range cases {
		line := findListLine(out.String(), c.profile)
		if line == "" {
			t.Fatalf("profile %q not found in output:\n%s", c.profile, out.String())
		}
		if got := strings.TrimRight(line[varsCol:], " "); got != c.want {
			t.Errorf("profile %q vars cell = %q, want %q (line: %q)", c.profile, got, c.want, line)
		}
	}
}

// TestListEmptyTextHintsCreation pins the empty-config listing: the first
// line stays, and the line after the blank one is the sentence the first-run
// refusal carries as its next step, word for word, so the listing and the
// refusal cannot drift apart. A listing is not a refusal: the sentence stands
// without the word hint, and a sentence names the commands without the flags
// of the session, even when the run was started with a flag naming the config.
func TestListEmptyTextHintsCreation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("profiles: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := List(&out, loadView(t, path)); err != nil {
		t.Fatalf("List: %v", err)
	}
	want := "(no profiles defined)\n\nrun enver add, or enver import <file> <profile>\n"
	if got := out.String(); got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
}

func TestListJSONUnsetFencedCounts(t *testing.T) {
	path := writeFencedConfig(t)

	var out bytes.Buffer
	if err := ListJSON(&out, loadView(t, path)); err != nil {
		t.Fatalf("ListJSON: %v", err)
	}
	var got listJSON
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out.String())
	}
	byName := make(map[string]listJSONEntry, len(got.Profiles))
	for _, p := range got.Profiles {
		byName[p.Name] = p
	}
	for _, name := range []string{"fenced", "fencedext"} {
		if p := byName[name]; p.Vars != 0 || p.Resolved != 0 {
			t.Errorf("%s vars=%d resolved=%d, want 0/0", name, p.Vars, p.Resolved)
		}
	}
	if b := byName["base"]; b.Vars != 1 || b.Resolved != 1 {
		t.Errorf("base vars=%d resolved=%d, want 1/1 (control without unset)", b.Vars, b.Resolved)
	}
}

func TestListAlignsLongProfileNames(t *testing.T) {
	const long = "a-very-long-profile-name-thirty-chars"
	path := writeConfig(t, long, map[string]string{"X": "1"}, true)
	if err := config.UpsertProfile(path, "base", config.Profile{Env: map[string]string{"Y": "2"}}, false, false); err != nil {
		t.Fatalf("upsert base: %v", err)
	}
	if err := config.UpsertProfile(path, "child", config.Profile{Extends: config.Extends{"base"}, Env: map[string]string{"Z": "3"}}, false, false); err != nil {
		t.Fatalf("upsert child: %v", err)
	}

	var out bytes.Buffer
	if err := List(&out, loadView(t, path)); err != nil {
		t.Fatalf("List: %v", err)
	}

	lines := strings.Split(out.String(), "\n")
	header := lines[0]
	extCol := strings.Index(header, "EXTENDS")
	varsCol := strings.Index(header, "VARS")
	if extCol < 0 || varsCol < 0 {
		t.Fatalf("missing EXTENDS/VARS in header:\n%s", out.String())
	}

	rows := []struct {
		name, extends, vars string
	}{
		{long, "-", "1"},
		{"base", "-", "1"},
		{"child", "base", "1 (→2)"},
	}
	for _, r := range rows {
		line := findListLine(out.String(), r.name)
		if line == "" {
			t.Fatalf("row %q not found:\n%s", r.name, out.String())
		}
		if !strings.Contains(line, r.name) {
			t.Errorf("row %q truncated (line: %q)", r.name, line)
		}
		if got := line[extCol : extCol+len(r.extends)]; got != r.extends {
			t.Errorf("row %q EXTENDS at col %d = %q, want %q (line: %q)", r.name, extCol, got, r.extends, line)
		}
		if got := strings.TrimRight(line[varsCol:], " "); got != r.vars {
			t.Errorf("row %q VARS at col %d = %q, want %q (line: %q)", r.name, varsCol, got, r.vars, line)
		}
	}

	if !strings.Contains(out.String(), "* = default") {
		t.Errorf("missing default footer:\n%s", out.String())
	}
}

func TestListJSON(t *testing.T) {
	path := writeConfig(t, "base", map[string]string{"X": "1"}, false)
	if err := config.UpsertProfile(path, "prod", config.Profile{Extends: config.Extends{"base"}, Env: map[string]string{"A": "1", "B": "2"}}, false, false); err != nil {
		t.Fatalf("upsert prod: %v", err)
	}
	if err := config.SetDefault(path, "prod"); err != nil {
		t.Fatalf("set default: %v", err)
	}

	var out bytes.Buffer
	if err := ListJSON(&out, loadView(t, path)); err != nil {
		t.Fatalf("ListJSON: %v", err)
	}
	var got listJSON
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out.String())
	}
	if len(got.Profiles) != 2 {
		t.Fatalf("got %d profiles, want 2:\n%s", len(got.Profiles), out.String())
	}
	byName := make(map[string]listJSONEntry, len(got.Profiles))
	for _, p := range got.Profiles {
		byName[p.Name] = p
	}
	prod := byName["prod"]
	if !prod.Default {
		t.Error("prod must be the default")
	}
	if !reflect.DeepEqual(prod.Extends, []string{"base"}) {
		t.Errorf("prod.extends = %v, want [base]", prod.Extends)
	}
	if prod.Vars != 2 || prod.Resolved != 3 {
		t.Errorf("prod vars=%d resolved=%d, want 2/3", prod.Vars, prod.Resolved)
	}
	if base := byName["base"]; base.Default || base.Vars != 1 || base.Resolved != 1 {
		t.Errorf("base default=%v vars=%d resolved=%d, want false/1/1", base.Default, base.Vars, base.Resolved)
	}
}

// TestListJSONBrokenResolve pins the machine-readable contract: a profile
// whose extends chain cannot resolve is an error, not a silently-degraded row.
// Text output may fall back to own-count for human display; JSON consumers need
// to know the profile is broken.
func TestListJSONBrokenResolve(t *testing.T) {
	path := writeConfig(t, "ok", map[string]string{"X": "1"}, false)
	if err := config.UpsertProfile(path, "broken", config.Profile{Extends: config.Extends{"ghost"}}, false, false); err != nil {
		t.Fatalf("upsert broken: %v", err)
	}

	var out bytes.Buffer
	if err := ListJSON(&out, loadView(t, path)); err == nil {
		t.Fatalf("ListJSON must fail on an unresolvable extends chain, got:\n%s", out.String())
	}
}

// TestListVarsCountClosestWins: base defines A, mid unsets it, leaf
// redefines it — the closest mention wins, so leaf's definition survives and
// the own count claims it.
func TestListVarsCountClosestWins(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	mustUpsert := func(name string, p config.Profile) {
		t.Helper()
		if err := config.UpsertProfile(path, name, p, false, false); err != nil {
			t.Fatalf("upsert %s: %v", name, err)
		}
	}
	mustUpsert("base", config.Profile{Env: map[string]string{"A": "0"}})
	mustUpsert("mid", config.Profile{Extends: config.Extends{"base"}, Unset: []string{"A"}})
	mustUpsert("leaf", config.Profile{Extends: config.Extends{"mid"}, Env: map[string]string{"A": "1"}})

	var out bytes.Buffer
	if err := List(&out, loadView(t, path)); err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(out.String(), "\n") {
		f := strings.Fields(line)
		if len(f) >= 4 && f[0] == "leaf" && (f[len(f)-2] != "1" || f[len(f)-1] != "(→1)") {
			t.Errorf("leaf row = %q, own count must claim the closest-wins redefinition (1 (→1))", line)
		}
	}

	var jout bytes.Buffer
	if err := ListJSON(&jout, loadView(t, path)); err != nil {
		t.Fatal(err)
	}
	var got listJSON
	if err := json.Unmarshal(jout.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	for _, p := range got.Profiles {
		if p.Name == "leaf" && (p.Vars != 1 || p.Resolved != 1) {
			t.Errorf("leaf vars=%d resolved=%d, want 1/1", p.Vars, p.Resolved)
		}
	}
}
