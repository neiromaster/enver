package render

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/envmap"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/resolve"
	"github.com/neiromaster/enver/internal/store"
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

// allowTrust answers the trust question for a local file the way a user who
// allows it does.
func allowTrust(string, []byte, bool) (bool, error) { return true, nil }

// loadLocalView reads the global file and the local file of the working
// directory, the local file trusted.
func loadLocalView(t *testing.T, global string) config.StackView {
	t.Helper()
	view, err := config.LoadStackWith(config.LoadOptions{GlobalOverride: global, UseLocal: true, Ask: allowTrust})
	if err != nil {
		t.Fatalf("LoadStackWith: %v", err)
	}
	return view
}

// listColumns is the header of the text listing in column order.
var listColumns = []string{"PROFILE", "EXTENDS", "LAYER", "OWN", "TOTAL", "DESCRIPTION"}

// listTable cuts a listing at the column starts of its header, so a test reads
// each row's cells without counting the padding. It returns the header line and
// the cells of every profile row, keyed by profile name.
func listTable(t *testing.T, out string) (string, map[string][]string) {
	t.Helper()
	lines := strings.Split(out, "\n")
	header := lines[0]
	starts := make([]int, 0, len(listColumns))
	rest, offset := header, 0
	for _, name := range listColumns {
		i := strings.Index(rest, name)
		if i < 0 {
			t.Fatalf("header %q misses the %s column", header, name)
		}
		starts = append(starts, offset+i)
		offset += i + len(name)
		rest = rest[i+len(name):]
	}
	rows := map[string][]string{}
	for _, line := range lines[1:] {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "* = default") {
			continue
		}
		cells := make([]string, len(starts))
		for i, s := range starts {
			end := len(line)
			if i+1 < len(starts) && starts[i+1] < end {
				end = starts[i+1]
			}
			if s > end {
				s = end
			}
			cells[i] = strings.TrimSpace(line[s:end])
		}
		if cells[0] == "" {
			t.Fatalf("row %q has no profile cell", line)
		}
		rows[cells[0]] = cells
	}
	return header, rows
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

// TestListColumns pins the text listing: the header, two spaces between the
// columns, the default marked with a star, and one row per profile with its
// extends list, the layer its copies come from, how many keys it sets itself,
// how many the composed profile resolves to, and its description. A chain that
// cannot resolve shows a question mark in TOTAL instead of blending in with
// the profiles that resolve.
func TestListColumns(t *testing.T) {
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
	// broken extends ghost (undefined) → resolve error, TOTAL must say so.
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

	header, rows := listTable(t, out.String())
	if want := "     PROFILE   EXTENDS  LAYER   OWN  TOTAL  DESCRIPTION"; header != want {
		t.Errorf("header = %q, want %q", header, want)
	}
	want := map[string][]string{
		"base":     {"base", "-", "global", "1", "1", ""},
		"basedata": {"basedata", "base", "global", "1", "2", ""},
		"broken":   {"broken", "ghost", "global", "0", "?", ""},
		"child":    {"child", "base", "global", "0", "1", ""},
		"mix":      {"mix", "base", "global", "2", "3", ""},
	}
	for name, cells := range want {
		if got := rows[name]; !reflect.DeepEqual(got, cells) {
			t.Errorf("row %q = %q, want %q", name, got, cells)
		}
	}
	if len(rows) != len(want) {
		t.Errorf("listing has %d profile rows, want %d:\n%s", len(rows), len(want), out.String())
	}

	if line := findListLine(out.String(), "base"); !strings.HasPrefix(line, "* ") {
		t.Errorf("default row must carry the star: %q", line)
	}
	if line := findListLine(out.String(), "child"); strings.HasPrefix(line, "*") {
		t.Errorf("a non-default row must not carry the star: %q", line)
	}
	if !strings.Contains(out.String(), "\n* = default\n") {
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

// TestListOwnAndTotalExcludeUnsetFenced pins list against show: a key fenced
// by the profile's own unset list is absent from the resolved env, so both the
// own count and the total must exclude it.
func TestListOwnAndTotalExcludeUnsetFenced(t *testing.T) {
	path := writeFencedConfig(t)

	var out bytes.Buffer
	if err := List(&out, loadView(t, path)); err != nil {
		t.Fatalf("List: %v", err)
	}

	_, rows := listTable(t, out.String())
	for _, c := range []struct{ profile, own, total string }{
		{"base", "1", "1"},
		{"fenced", "0", "0"},
		{"fencedext", "0", "0"},
	} {
		got := rows[c.profile]
		if len(got) != len(listColumns) || got[3] != c.own || got[4] != c.total {
			t.Errorf("%s row = %q, want OWN %s and TOTAL %s", c.profile, got, c.own, c.total)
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

	_, rows := listTable(t, out.String())
	want := map[string][]string{
		long:    {long, "-", "global", "1", "1", ""},
		"base":  {"base", "-", "global", "1", "1", ""},
		"child": {"child", "base", "global", "1", "2", ""},
	}
	for name, cells := range want {
		if got := rows[name]; !reflect.DeepEqual(got, cells) {
			t.Errorf("row %q = %q, want %q", name, got, cells)
		}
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
	if !reflect.DeepEqual(prod.Layers, []string{"global"}) {
		t.Errorf("prod.layers = %v, want [global]", prod.Layers)
	}
	if prod.Vars != 2 || prod.Resolved != 3 {
		t.Errorf("prod vars=%d resolved=%d, want 2/3", prod.Vars, prod.Resolved)
	}
	if base := byName["base"]; base.Default || base.Vars != 1 || base.Resolved != 1 || !reflect.DeepEqual(base.Layers, []string{"global"}) {
		t.Errorf("base = %+v, want false/1/1 on the global layer", base)
	}
	if strings.Contains(out.String(), `"description"`) {
		t.Errorf("a profile without a description must not carry the field:\n%s", out.String())
	}
}

// TestListJSONBrokenResolve pins the machine-readable contract: a profile
// whose extends chain cannot resolve is an error, not a silently-degraded row.
// Text output may show a question mark for a person; JSON consumers need to
// know the profile is broken.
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

// TestListOwnCountClosestWins: base defines A, mid unsets it, leaf redefines
// it — the closest mention wins, so leaf's definition survives and the own
// count claims it.
func TestListOwnCountClosestWins(t *testing.T) {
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
	_, rows := listTable(t, out.String())
	if got := rows["leaf"]; len(got) != len(listColumns) || got[3] != "1" || got[4] != "1" {
		t.Errorf("leaf row = %q, own count must claim the closest-wins redefinition (OWN 1, TOTAL 1)", got)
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

// TestListLayersAndDescription pins the LAYER column and the DESCRIPTION
// column over two layers: a profile's copies are named from the top one down,
// and the description is the one resolution folds — the topmost copy that has
// one — so a local patch copy without a description does not erase the
// description of the profile it patches. The JSON carries the same two as
// fields.
func TestListLayersAndDescription(t *testing.T) {
	project := t.TempDir()
	t.Chdir(project)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	global := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(global, []byte(
		"profiles:\n"+
			"  base:\n"+
			"    description: Base settings\n"+
			"    env:\n      G: \"1\"\n"+
			"  other:\n"+
			"    env:\n      O: \"1\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, ".enver.yaml"), []byte(
		"profiles:\n"+
			"  base:\n"+
			"    env:\n      L: \"1\"\n"+
			"  dev:\n"+
			"    description: Dev env\n"+
			"    env:\n      D: \"1\"\n"+
			"  prod:\n"+
			"    extends: [base]\n"+
			"    env:\n      P: \"1\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	view := loadLocalView(t, global)

	var out bytes.Buffer
	if err := List(&out, view); err != nil {
		t.Fatalf("List: %v", err)
	}
	_, rows := listTable(t, out.String())
	want := map[string][]string{
		"base":  {"base", "-", "local, global", "2", "2", "Base settings"},
		"dev":   {"dev", "-", "local", "1", "1", "Dev env"},
		"other": {"other", "-", "global", "1", "1", ""},
		"prod":  {"prod", "base", "local", "1", "3", ""},
	}
	for name, cells := range want {
		if got := rows[name]; !reflect.DeepEqual(got, cells) {
			t.Errorf("row %q = %q, want %q", name, got, cells)
		}
	}

	var jout bytes.Buffer
	if err := ListJSON(&jout, view); err != nil {
		t.Fatalf("ListJSON: %v", err)
	}
	var got listJSON
	if err := json.Unmarshal(jout.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, jout.String())
	}
	byName := make(map[string]listJSONEntry, len(got.Profiles))
	for _, p := range got.Profiles {
		byName[p.Name] = p
	}
	if !reflect.DeepEqual(byName["base"].Layers, []string{"local", "global"}) {
		t.Errorf("base.layers = %v, want [local global]", byName["base"].Layers)
	}
	if byName["base"].Description != "Base settings" {
		t.Errorf("base.description = %q, want Base settings", byName["base"].Description)
	}
	if byName["dev"].Description != "Dev env" {
		t.Errorf("dev.description = %q, want Dev env", byName["dev"].Description)
	}
	if byName["other"].Description != "" || strings.Contains(jout.String(), `"description": ""`) {
		t.Errorf("a profile without a description carries no field:\n%s", jout.String())
	}
}

// TestListLayerColumnRemote pins the layer labels of pulled content: a remote
// profile's layer names its record, and a local copy beside it comes first.
func TestListLayerColumnRemote(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	rs := store.DefaultRemotes()
	if err := config.WriteRemoteContent(rs, "llm", []byte("profiles:\n  app:\n    env:\n      R: \"1\"\n")); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteRemoteState(rs, "llm", config.RemoteState{URL: "https://example.com/llm.yaml", PulledAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	project := t.TempDir()
	t.Chdir(project)
	global := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(global, []byte("remotes:\n  llm:\n    url: https://example.com/llm.yaml\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, ".enver.yaml"), []byte("profiles:\n  llm/app:\n    env:\n      L: \"1\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	view := loadLocalView(t, global)

	var out bytes.Buffer
	if err := List(&out, view); err != nil {
		t.Fatalf("List: %v", err)
	}
	_, rows := listTable(t, out.String())
	if got, want := rows["llm/app"], []string{"llm/app", "-", "local, remote:llm", "2", "2", ""}; !reflect.DeepEqual(got, want) {
		t.Errorf("llm/app row = %q, want %q", got, want)
	}

	var jout bytes.Buffer
	if err := ListJSON(&jout, view); err != nil {
		t.Fatalf("ListJSON: %v", err)
	}
	var got listJSON
	if err := json.Unmarshal(jout.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, jout.String())
	}
	if len(got.Profiles) != 1 || !reflect.DeepEqual(got.Profiles[0].Layers, []string{"local", "remote:llm"}) {
		t.Errorf("profiles = %+v, want llm/app on [local remote:llm]", got.Profiles)
	}
}

// TestListExtendsTruncation pins the EXTENDS cell: a list too long for the
// column keeps the whole parents that fit and marks the rest with an ellipsis;
// a single parent too long for the column is cut hard with the same mark; a
// list that fits is printed whole.
func TestListExtendsTruncation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	mustUpsert := func(name string, p config.Profile) {
		t.Helper()
		if err := config.UpsertProfile(path, name, p, false, false); err != nil {
			t.Fatalf("upsert %s: %v", name, err)
		}
	}
	for n, name := range []string{"alpha-one", "alpha-two", "alpha-three", "alpha-four"} {
		mustUpsert(name, config.Profile{Env: map[string]string{"A" + string(rune('0'+n)): "1"}})
	}
	mustUpsert("many", config.Profile{Extends: config.Extends{"alpha-one", "alpha-two", "alpha-three", "alpha-four"}})

	long41 := "p" + strings.Repeat("x", 40)
	fit40 := "q" + strings.Repeat("x", 39)
	mustUpsert(long41, config.Profile{Env: map[string]string{"L": "1"}})
	mustUpsert(fit40, config.Profile{Env: map[string]string{"F": "1"}})
	mustUpsert("long-kid", config.Profile{Extends: config.Extends{long41}})
	mustUpsert("fit-kid", config.Profile{Extends: config.Extends{fit40}})

	var out bytes.Buffer
	if err := List(&out, loadView(t, path)); err != nil {
		t.Fatalf("List: %v", err)
	}
	_, rows := listTable(t, out.String())
	cases := map[string]string{
		"many":     "alpha-one, alpha-two, alpha-three, …",
		"long-kid": "p" + strings.Repeat("x", 38) + "…",
		"fit-kid":  fit40,
	}
	for name, want := range cases {
		if got := rows[name][1]; got != want {
			t.Errorf("%s EXTENDS = %q, want %q", name, got, want)
		}
	}
}

// TestListEscapesControlCharacters pins the text listing against data that
// carries terminal control: a description from a double-quoted YAML scalar,
// and every cell of a view built from names that would never pass the loader.
// None of them reaches the terminal as bytes it acts on.
func TestListEscapesControlCharacters(t *testing.T) {
	var env envmap.Map[model.EnvEntry]
	env.Set("K", model.EnvEntry{Value: "v"})
	view := config.StackView{Stack: resolve.Stack{
		{Kind: resolve.Remote, Record: "llm\x07", Doc: model.Document{Profiles: map[model.ProfileName]model.Profile{
			"r\x1b": {Env: env},
		}}},
		{Kind: resolve.Global, Doc: model.Document{Profiles: map[model.ProfileName]model.Profile{
			"evil\x1b[31m": {Env: env, Description: "d\x07esc"},
			"kid\x07":      {Extends: []model.ProfileName{"evil\x1b[31m"}, Env: env},
		}}},
	}}

	var out bytes.Buffer
	if err := List(&out, view); err != nil {
		t.Fatalf("List: %v", err)
	}
	s := out.String()
	if strings.ContainsAny(s, "\x1b\x07") {
		t.Fatalf("the listing hands control characters to the terminal: %q", s)
	}
	for _, want := range []string{`evil\x1b[31m`, `d\x07esc`, `kid\x07`, `r\x1b`, `remote:llm\x07`} {
		if !strings.Contains(s, want) {
			t.Errorf("escaped cell missing %q in:\n%s", want, s)
		}
	}
}
