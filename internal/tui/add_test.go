package tui

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/app/profiles"
	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/model/change"
	"github.com/neiromaster/enver/internal/store"
	"github.com/neiromaster/enver/internal/ui"
	"github.com/neiromaster/enver/internal/workspace"
)

// addFixture is a user config with a working directory that holds no local
// file until a test writes one.
type addFixture struct {
	global string
}

func newAddFixture(t *testing.T, body string) addFixture {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("ENVER_KEY", "")
	global := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(global, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	return addFixture{global: global}
}

// globalWS is the workspace scoped to the global file, reading nothing from
// the working directory.
func (f addFixture) globalWS() *workspace.Workspace {
	return workspace.Describe(workspace.Flags{ConfigPath: f.global, Global: true, NoLocal: true})
}

// localWS is the workspace scoped to the working directory's local file.
func (f addFixture) localWS() *workspace.Workspace {
	return workspace.Describe(workspace.Flags{ConfigPath: f.global, Local: true})
}

// local writes body as the working directory's .enver.yaml and allows it: a
// fixture file stands for a project file the user wrote and allowed.
func (f addFixture) local(t *testing.T, body string) *workspace.Workspace {
	t.Helper()
	path := store.LocalPath()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.DefaultTrust().Allow(path, []byte(body)); err != nil {
		t.Fatal(err)
	}
	return f.localWS()
}

func openAdd(t *testing.T, ws *workspace.Workspace, name string) profiles.Opened {
	t.Helper()
	opened, err := profiles.Open(ws, name, profiles.Options{})
	if err != nil {
		t.Fatalf("open %s: %v", name, err)
	}
	return opened
}

func addView(t *testing.T, ws *workspace.Workspace) config.StackView {
	t.Helper()
	view, err := app.LoadStack(ws.Opts)
	if err != nil {
		t.Fatal(err)
	}
	return view
}

// addWithExtends is the working copy an add on name collects on: the profile
// as the file holds it, with picked as its parents.
func addWithExtends(t *testing.T, ws *workspace.Workspace, opened profiles.Opened, picked []string) change.Draft {
	t.Helper()
	base := cloneDraft(opened.Draft)
	st := stageFor(ws, addView(t, ws))
	if err := applyAddExtends(st, string(opened.Draft.Name), &base, &opened.Context, picked); err != nil {
		t.Fatalf("extends %v: %v", picked, err)
	}
	return base
}

func readAddProfile(t *testing.T, path, name string) config.Profile {
	t.Helper()
	p, _, ok, err := config.ReadProfile(path, name)
	if err != nil || !ok {
		t.Fatalf("read profile %q from %s: ok=%v err=%v", name, path, ok, err)
	}
	return p
}

// ageFile moves a file's modification time far into the past, so a rewrite
// cannot hide behind the clock's resolution.
func ageFile(t *testing.T, path string) time.Time {
	t.Helper()
	old := time.Now().Add(-72 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	return old
}

// TestAddDraftExtendsPassesThrough pins that the picked extends reach the
// working copy in pick order, and that an empty pick clears the chain.
func TestAddDraftExtendsPassesThrough(t *testing.T) {
	f := newAddFixture(t, "profiles:\n  base:\n    env:\n      P: p\n  ci:\n    env:\n      C: c\n  work:\n    extends: base\n    env:\n      A: \"1\"\n")
	ws := f.globalWS()
	opened := openAdd(t, ws, "work")

	multi := addWithExtends(t, ws, opened, []string{"base", "ci"})
	if !slices.Equal(multi.Extends, []model.ProfileName{"base", "ci"}) {
		t.Fatalf("extends = %v, want [base ci] (picked order preserved)", multi.Extends)
	}
	d, _, err := addDraft(multi, &opened.Context, opened.Draft, []ui.EnvEntry{{Key: "A", Value: "1"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := profiles.Save(ws, "work", profiles.Options{}, d); err != nil {
		t.Fatal(err)
	}
	if got := readAddProfile(t, f.global, "work").Extends; !slices.Equal(got, config.Extends{"base", "ci"}) {
		t.Fatalf("file extends = %v, want [base ci]", got)
	}

	cleared := addWithExtends(t, ws, opened, nil)
	if len(cleared.Extends) != 0 {
		t.Fatalf("empty picked extends = %v, want none", cleared.Extends)
	}
	d, _, err = addDraft(cleared, &opened.Context, opened.Draft, []ui.EnvEntry{{Key: "A", Value: "1"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := profiles.Save(ws, "work", profiles.Options{}, d); err != nil {
		t.Fatal(err)
	}
	if got := readAddProfile(t, f.global, "work").Extends; len(got) != 0 {
		t.Fatalf("file extends = %v after the empty pick, want none", got)
	}
}

// TestAddDraftSplitsMark pins the collector's half of the mark: a key typed
// with one leading ~ writes its runtime name and a mark, and the marked form
// never reaches the env map. The card strips the ~ and flags the entry
// instead, so both spellings must land the same way.
func TestAddDraftSplitsMark(t *testing.T) {
	f := newAddFixture(t, "")
	ws := f.globalWS()
	opened := openAdd(t, ws, "work")
	d, _, err := addDraft(cloneDraft(opened.Draft), &opened.Context, opened.Draft, []ui.EnvEntry{
		{Key: "~K", Value: "v"},
		{Key: "FLAGGED", Value: "f", Secret: true},
		{Key: "PLAIN", Value: "p"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{"K": "v", "FLAGGED": "f", "PLAIN": "p"} {
		v, ok := d.Env.Get(k)
		if !ok || v.Value != want {
			t.Fatalf("%s = %+v, want the runtime name holding %q", k, v, want)
		}
	}
	if d.Env.Has("~K") {
		t.Fatal("the mark must never key the working copy")
	}
	if v, _ := d.Env.Get("K"); !v.Marked {
		t.Fatal("~K must land marked")
	}
	if v, _ := d.Env.Get("FLAGGED"); !v.Marked {
		t.Fatal("the card's flag must land marked")
	}
	if v, _ := d.Env.Get("PLAIN"); v.Marked {
		t.Fatal("PLAIN must stay unmarked")
	}
}

// TestAddDraftMergesIntoTheProfile pins that add merges: the keys, comments and
// fences the file holds stay next to the typed entry, the picked extends
// replaces the old chain, and the file written says so.
func TestAddDraftMergesIntoTheProfile(t *testing.T) {
	f := newAddFixture(t, "profiles:\n  base:\n    env:\n      P: p\n  other:\n    env:\n      O: o\n  work:\n    extends: other\n    unset: [GONE]\n    env:\n      # the kept one\n      A: \"1\"\n")
	ws := f.globalWS()
	opened := openAdd(t, ws, "work")
	base := addWithExtends(t, ws, opened, []string{"base"})
	d, notes, err := addDraft(base, &opened.Context, opened.Draft, []ui.EnvEntry{
		{Key: "NEW", Value: "9", Comment: "added by add"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 0 {
		t.Fatalf("notes = %v, want none", notes)
	}
	if v, _ := d.Env.Get("A"); v.Value != "1" || v.Comment != "the kept one" {
		t.Fatalf("existing entry = %+v, want the file's value and comment kept", v)
	}
	if v, _ := d.Env.Get("NEW"); v.Value != "9" || v.Comment != "added by add" {
		t.Fatalf("typed entry = %+v, want the typed value and comment", v)
	}
	if !slices.Equal(d.Unset, []string{"GONE"}) {
		t.Fatalf("unset = %v, want the file's fence kept", d.Unset)
	}
	if _, err := profiles.Save(ws, "work", profiles.Options{}, d); err != nil {
		t.Fatal(err)
	}
	got := readAddProfile(t, f.global, "work")
	if got.Env["A"] != "1" || got.Comments["A"] != "the kept one" {
		t.Fatalf("file env = %v comments = %v, want A kept with its comment", got.Env, got.Comments)
	}
	if got.Env["NEW"] != "9" || got.Comments["NEW"] != "added by add" {
		t.Fatalf("file env = %v comments = %v, want NEW typed", got.Env, got.Comments)
	}
	if !slices.Equal(got.Unset, config.Unsets{"GONE"}) {
		t.Fatalf("file unset = %v, want GONE kept", got.Unset)
	}
	if !slices.Equal(got.Extends, config.Extends{"base"}) {
		t.Fatalf("file extends = %v, want the picked chain replacing the old one", got.Extends)
	}
}

// TestAddDraftKeepsOwnCommentAndDropsInherited pins the comment rule of the
// collector: a typed key with no comment leaves the profile's own comment
// where it is, takes the entry's comment when it has one, and never carries a
// parent's comment into the profile's own entry.
func TestAddDraftKeepsOwnCommentAndDropsInherited(t *testing.T) {
	f := newAddFixture(t, "profiles:\n  base:\n    env:\n      # from the parent\n      SHARED: b\n  work:\n    extends: base\n    env:\n      # own note\n      MINE: m\n")
	ws := f.globalWS()
	opened := openAdd(t, ws, "work")
	d, _, err := addDraft(cloneDraft(opened.Draft), &opened.Context, opened.Draft, []ui.EnvEntry{
		{Key: "SHARED", Value: "typed"},
		{Key: "MINE", Value: "typed"},
		{Key: "FRESH", Value: "f", Comment: "a new note"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := d.Env.Get("SHARED"); v.Comment != "" {
		t.Fatalf("SHARED comment = %q, want the parent's comment left with the parent", v.Comment)
	}
	if v, _ := d.Env.Get("MINE"); v.Comment != "own note" {
		t.Fatalf("MINE comment = %q, want the profile's own comment kept", v.Comment)
	}
	if _, err := profiles.Save(ws, "work", profiles.Options{}, d); err != nil {
		t.Fatal(err)
	}
	got := readAddProfile(t, f.global, "work")
	if got.Comments["SHARED"] != "" {
		t.Fatalf("SHARED comment in the file = %q, want none", got.Comments["SHARED"])
	}
	if got.Comments["MINE"] != "own note" {
		t.Fatalf("MINE comment in the file = %q, want the kept one", got.Comments["MINE"])
	}
	if got.Comments["FRESH"] != "a new note" {
		t.Fatalf("FRESH comment in the file = %q, want the typed one", got.Comments["FRESH"])
	}
}

// TestAddDraftLiftsFence pins that defining a fenced key takes the fence away
// and says so, the way the core's rule asks.
func TestAddDraftLiftsFence(t *testing.T) {
	f := newAddFixture(t, "profiles:\n  base:\n    env:\n      X: from-base\n  work:\n    extends: base\n    unset: [X]\n")
	ws := f.globalWS()
	opened := openAdd(t, ws, "work")
	d, notes, err := addDraft(cloneDraft(opened.Draft), &opened.Context, opened.Draft, []ui.EnvEntry{{Key: "X", Value: "own"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 1 || notes[0].Kind != change.FenceLifted || notes[0].Key != "X" {
		t.Fatalf("notes = %v, want the lift of X", notes)
	}
	if len(d.Unset) != 0 {
		t.Fatalf("unset = %v, want X lifted", d.Unset)
	}
	var out string
	printed := map[string]bool{}
	out = captureStdout(t, func() {
		printLifted(notes, printed)
	})
	if !strings.Contains(out, "  unset X lifted: a profile cannot both set and unset a key\n") {
		t.Fatalf("the lift must be printed as a note, got %q", out)
	}
	again := captureStdout(t, func() {
		printLifted(notes, printed)
	})
	if again != "" {
		t.Fatalf("a rebuilt copy repeats the lift, and the note is about the profile: printed %q again", again)
	}
}

// TestAddDraftWritesTypedValueOverCiphertextPlain pins the write side of the
// clobber gate: with a key available the typed value replaces the ciphertext
// as typed, marked as the profile already marked it, and the secret only a key
// could read is the one the user typed over.
func TestAddDraftWritesTypedValueOverCiphertextPlain(t *testing.T) {
	sealed := sealedValue(t, "TOKEN", "hunter2")
	f := newAddFixture(t, "profiles:\n  work:\n    env:\n      ~TOKEN: \""+sealed+"\"\n      PLAIN: p\n")
	ws := f.globalWS()
	opened := openAdd(t, ws, "work")
	if v, _ := opened.Draft.Env.Get("TOKEN"); !v.Sealed || !crypto.IsEncrypted(v.Value) {
		t.Fatalf("opened TOKEN = %+v, want the ciphertext with the sealed flag", v)
	}
	d, _, err := addDraft(cloneDraft(opened.Draft), &opened.Context, opened.Draft, []ui.EnvEntry{{Key: "TOKEN", Value: "typed"}})
	if err != nil {
		t.Fatal(err)
	}
	v, _ := d.Env.Get("TOKEN")
	if v.Value != "typed" || v.Sealed || !v.Marked {
		t.Fatalf("typed TOKEN = %+v, want the typed plaintext, unsealed and still marked", v)
	}
	if _, err := profiles.Save(ws, "work", profiles.Options{}, d); err != nil {
		t.Fatal(err)
	}
	got := readAddProfile(t, f.global, "work")
	if got.Env["TOKEN"] != "typed" || !got.Marked["TOKEN"] {
		t.Fatalf("file TOKEN = %q marked=%v, want the typed plaintext marked", got.Env["TOKEN"], got.Marked["TOKEN"])
	}
	if got.Env["PLAIN"] != "p" {
		t.Fatalf("file PLAIN = %q, want the untouched sibling kept", got.Env["PLAIN"])
	}
}

// TestAddLeavesFileAloneWhenNothingChanges pins the visible half of the
// package's Changed rule on add: retyping the profile as the file holds it
// writes nothing, not even the file's modification time.
func TestAddLeavesFileAloneWhenNothingChanges(t *testing.T) {
	f := newAddFixture(t, "profiles:\n  work:\n    env:\n      A: \"1\"\n")
	ws := f.globalWS()
	opened := openAdd(t, ws, "work")
	old := ageFile(t, f.global)
	before, err := os.ReadFile(f.global)
	if err != nil {
		t.Fatal(err)
	}
	d, _, err := addDraft(cloneDraft(opened.Draft), &opened.Context, opened.Draft, []ui.EnvEntry{{Key: "A", Value: "1"}})
	if err != nil {
		t.Fatal(err)
	}
	res, err := profiles.Save(ws, "work", profiles.Options{}, d)
	if err != nil {
		t.Fatal(err)
	}
	if res.Changed {
		t.Fatalf("Changed = true for an add that repeats the file; result %+v", res)
	}
	info, err := os.Stat(f.global)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(old) {
		t.Fatalf("the file was rewritten: modtime %v, want %v", info.ModTime(), old)
	}
	after, err := os.ReadFile(f.global)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatal("the file's bytes changed under an add that repeats it")
	}
}

// TestAddRefusesNewKeyOnUnwalkableChain pins the package rule on the
// collector's write: a key the file does not hold yet cannot be judged
// against a chain that does not walk, so the save refuses it.
func TestAddRefusesNewKeyOnUnwalkableChain(t *testing.T) {
	f := newAddFixture(t, "profiles:\n  work:\n    extends: ghost\n    env:\n      A: a\n")
	ws := f.globalWS()
	opened := openAdd(t, ws, "work")
	before, err := os.ReadFile(f.global)
	if err != nil {
		t.Fatal(err)
	}
	d, _, err := addDraft(cloneDraft(opened.Draft), &opened.Context, opened.Draft, []ui.EnvEntry{{Key: "B", Value: "b"}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = profiles.Save(ws, "work", profiles.Options{}, d)
	if err == nil || !strings.Contains(err.Error(), `cannot set B in work: its extends chain cannot be walked (profile "ghost" not found)`) {
		t.Fatalf("error = %v, want the new key refused for the chain", err)
	}
	after, err := os.ReadFile(f.global)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatal("the refused save touched the file")
	}
}

func TestParentEnvForResolvesChain(t *testing.T) {
	cfg := config.Config{Profiles: map[string]config.Profile{
		"base": {Env: map[string]string{"A": "1"}},
		"ci":   {Env: map[string]string{"A": "2", "B": "3"}},
		"dev":  {Env: map[string]string{"A": "own", "C": "own"}, Unset: config.Unsets{"A"}},
	}}
	got, _, warns := parentEnvFor(stageOf(cfg), "dev", config.Extends{"base", "ci"})
	if len(warns) != 0 {
		t.Fatalf("healthy chain must not warn: %v", warns)
	}
	if got["A"] != "2" || got["B"] != "3" {
		t.Fatalf("parentEnv = %v, want A=2 (later parent wins), B=3", got)
	}
	if _, ok := got["C"]; ok {
		t.Fatalf("parentEnv = %v, own key C must not leak into inherited", got)
	}
	if _, stripped := got["A"]; !stripped {
		t.Fatal("self's declared unset must not strip the parent backdrop")
	}
}

func TestParentEnvForEmptyExtendsIsEmpty(t *testing.T) {
	cfg := config.Config{Profiles: map[string]config.Profile{
		"dev": {Env: map[string]string{"A": "own"}},
	}}
	got, _, warns := parentEnvFor(stageOf(cfg), "dev", nil)
	if len(got) != 0 || len(warns) != 0 {
		t.Fatalf("parentEnv = %v, warns = %v, want empty", got, warns)
	}
}

func TestParentEnvForCycleIsEmpty(t *testing.T) {
	cfg := config.Config{Profiles: map[string]config.Profile{
		"base": {Extends: config.Extends{"dev"}, Env: map[string]string{"A": "1"}},
		"dev":  {},
	}}
	got, _, warns := parentEnvFor(stageOf(cfg), "dev", config.Extends{"base"})
	if len(got) != 0 {
		t.Fatalf("parentEnv = %v, want empty (pending cycle)", got)
	}
	if len(warns) == 0 {
		t.Fatal("pending cycle must be reported as a warning")
	}
}

func TestParentEnvForSkipsBrokenBranch(t *testing.T) {
	// base's ancestry is broken (ghost is gone); ci is healthy and must
	// survive into the backdrop even though the whole chain fails to resolve.
	cfg := config.Config{Profiles: map[string]config.Profile{
		"base": {Extends: config.Extends{"ghost"}, Env: map[string]string{"A": "1"}},
		"ci":   {Env: map[string]string{"B": "3"}},
	}}
	got, _, warns := parentEnvFor(stageOf(cfg), "dev", config.Extends{"base", "ci"})
	if got["B"] != "3" {
		t.Fatalf("parentEnv = %v, want ci's B=3 to survive base's broken ancestry", got)
	}
	if _, ok := got["A"]; ok {
		t.Fatalf("parentEnv = %v, broken branch's keys must be absent", got)
	}
	if len(warns) != 1 || !strings.Contains(warns[0], "base") {
		t.Fatalf("warns = %v, want exactly one warning naming base", warns)
	}
}

// TestParentEnvForCarriesMarks pins the backdrop's mark set: the same probe that
// yields the inherited values yields their marks, on the whole-chain path and on
// the per-parent fallback, where a broken branch contributes neither and a later
// parent's unmarked definition clears an earlier one's mark.
func TestParentEnvForCarriesMarks(t *testing.T) {
	cfg := config.Config{Profiles: map[string]config.Profile{
		"base": {Env: map[string]string{"TOKEN": "t"}, Marked: map[string]bool{"TOKEN": true}},
		"ci":   {Env: map[string]string{"PLAIN": "p"}},
		"dev":  {},
	}}
	env, marked, warns := parentEnvFor(stageOf(cfg), "dev", config.Extends{"base", "ci"})
	if len(warns) != 0 {
		t.Fatalf("healthy chain must not warn: %v", warns)
	}
	if env["TOKEN"] != "t" || env["PLAIN"] != "p" {
		t.Fatalf("env = %v", env)
	}
	if !marked["TOKEN"] || marked["PLAIN"] {
		t.Fatalf("marked = %v, want TOKEN marked and PLAIN not", marked)
	}

	broken := config.Config{Profiles: map[string]config.Profile{
		"base": {Extends: config.Extends{"ghost"}, Env: map[string]string{"A": "1", "K": "1"}, Marked: map[string]bool{"A": true, "K": true}},
		"ci":   {Env: map[string]string{"B": "3", "K": "2"}, Marked: map[string]bool{"B": true}},
	}}
	env2, marked2, warns2 := parentEnvFor(stageOf(broken), "dev", config.Extends{"base", "ci"})
	if len(warns2) != 1 {
		t.Fatalf("warns = %v, want exactly the broken branch", warns2)
	}
	if env2["B"] != "3" || env2["K"] != "2" {
		t.Fatalf("env = %v, want the healthy parent's values", env2)
	}
	if !marked2["B"] {
		t.Fatalf("marked = %v, the healthy parent's mark must survive", marked2)
	}
	if marked2["A"] {
		t.Fatalf("marked = %v, a broken branch contributes no marks", marked2)
	}
	if marked2["K"] {
		t.Fatalf("marked = %v, ci defines K unmarked, so the nearer mention clears the mark", marked2)
	}
}

// TestParentEnvForResolvesThroughMergedParents pins the view rule: the
// backdrop resolves parents from the stack it is given — the same one the
// cycle check uses — so a parent the cycle check resolved never comes back as
// hidden.
func TestParentEnvForResolvesThroughMergedParents(t *testing.T) {
	merged := config.Config{Profiles: map[string]config.Profile{
		"child": {Extends: config.Extends{"base"}},
		"base":  {Env: map[string]string{"B": "1"}},
	}}
	env, _, warns := parentEnvFor(stageOf(merged), "newkid", config.Extends{"child"})
	if len(warns) != 0 {
		t.Fatalf("unexpected warns: %v", warns)
	}
	if env["B"] != "1" {
		t.Fatalf("env=%v, want inherited B=1", env)
	}
}

func TestBuildSummary(t *testing.T) {
	entries := []ui.EnvEntry{
		{Key: "PORT", Value: "5432"},
		{Key: "API_TOKEN", Value: "sk-abcdefghijklmnopqrstuvwxyz"},
	}
	parent := map[string]string{"API_TOKEN": "sk-old", "LOG_LEVEL": "info"}
	got := buildSummary(entries, parent, nil, nil)

	if got[0].Key != "PORT" || got[0].Kind != ui.EntryAdded {
		t.Fatalf("got[0] = %+v, want PORT/Added", got[0])
	}
	if got[1].Key != "API_TOKEN" || got[1].Kind != ui.EntryOverride {
		t.Fatalf("got[1] = %+v, want API_TOKEN/Override", got[1])
	}
	if got[1].Value != "sk-abcdefghijklmnopqrstuvwxyz" {
		t.Fatal("a bare name must mask nothing: the override value shows in clear")
	}
	if got[2].Key != "LOG_LEVEL" || got[2].Kind != ui.EntryInherited {
		t.Fatalf("got[2] = %+v, want LOG_LEVEL/Inherited (API_TOKEN is shadowed)", got[2])
	}
	if len(got) != 3 {
		t.Fatalf("got %d entries, want 3: %+v", len(got), got)
	}
	if entries[1].Value != "sk-abcdefghijklmnopqrstuvwxyz" {
		t.Fatal("buildSummary must not mutate its input entries")
	}

	marked := buildSummary(
		[]ui.EnvEntry{{Key: "API_TOKEN", Value: "sk-abcdefghijklmnopqrstuvwxyz", Secret: true}},
		map[string]string{"API_TOKEN": "sk-old"}, nil, nil)
	if marked[0].Key != "~API_TOKEN" || marked[0].Value == "sk-abcdefghijklmnopqrstuvwxyz" {
		t.Fatalf("the mark, not the name, must mask the same key: %+v", marked[0])
	}
}

// TestBuildSummaryMasksByMark pins the summary's display rule: a marked row is
// spelled ~KEY and masked, an inherited mark does the same for the inherited
// row, and neither value embeds URL credentials, so only the mark can be doing
// either. The override lookup and the own-key set keep the runtime name.
func TestBuildSummaryMasksByMark(t *testing.T) {
	const ownValue, inheritedValue = "plain-own-value", "plain-inherited-value"
	entries := []ui.EnvEntry{
		{Key: "OWN_MARKED", Value: ownValue, Secret: true},
		{Key: "SHADOWED", Value: "mine"},
		{Key: "SHADOWED_MARKED", Value: "mine", Secret: true},
	}
	parent := map[string]string{
		"INHERITED_MARKED": inheritedValue,
		"SHADOWED":         "theirs",
		"SHADOWED_MARKED":  "theirs",
	}

	got := buildSummary(entries, parent, map[string]bool{"INHERITED_MARKED": true}, nil)
	if len(got) != 4 {
		t.Fatalf("got %d entries, want 4: %+v", len(got), got)
	}
	if got[0].Key != "~OWN_MARKED" || strings.Contains(got[0].Value, ownValue) {
		t.Fatalf("a typed mark must spell and mask its own row: %+v", got[0])
	}
	if got[1].Kind != ui.EntryOverride || got[1].Key != "SHADOWED" {
		t.Fatalf("a shadowed row must stay an override under its runtime name: %+v", got[1])
	}
	if got[2].Kind != ui.EntryOverride || got[2].Key != "~SHADOWED_MARKED" {
		t.Fatalf("a marked shadowed row keeps both the mark and the override kind: %+v", got[2])
	}
	if got[3].Key != "~INHERITED_MARKED" || strings.Contains(got[3].Value, inheritedValue) {
		t.Fatalf("an inherited mark must spell and mask the inherited row: %+v", got[3])
	}
	if got[3].Kind != ui.EntryInherited {
		t.Fatalf("inherited row kind = %v: %+v", got[3].Kind, got[3])
	}

	plain := buildSummary(
		[]ui.EnvEntry{{Key: "OWN_MARKED", Value: ownValue}},
		map[string]string{"INHERITED_MARKED": inheritedValue}, nil, nil)
	if plain[0].Key != "OWN_MARKED" || plain[1].Key != "INHERITED_MARKED" {
		t.Fatalf("an unmarked row must stay bare: %+v", plain)
	}
	if plain[0].Value != ownValue || plain[1].Value != inheritedValue {
		t.Fatalf("unmarked values must stay readable: %+v", plain)
	}
}

// TestBuildSummaryMasksCiphertext pins the at-rest half: a value already sealed
// masks in the summary exactly as show masks it, own row and inherited row alike,
// whether or not the key carries a mark.
func TestBuildSummaryMasksCiphertext(t *testing.T) {
	sealed := sealedValue(t, "OWN_SEALED", "owner-secret")
	got := buildSummary(
		[]ui.EnvEntry{{Key: "OWN_SEALED", Value: sealed}},
		map[string]string{"INHERITED_SEALED": sealed}, nil, nil)
	for _, row := range got {
		if strings.Contains(row.Value, sealed) {
			t.Fatalf("a sealed value must never print raw: %+v", row)
		}
		if !strings.HasPrefix(row.Value, "enc:…") {
			t.Fatalf("a sealed value must mask like show masks it: %+v", row)
		}
	}
}

// TestBuildSummaryMarksWhatTheWriteKeeps pins the preview to the write it
// previews: an own row's mark is the one the save keeps — the profile's stored
// mark when it already holds the key, else the picked chain's — so a retype
// with a plain name can neither unmark a stored secret nor show a mark the
// write drops.
func TestBuildSummaryMarksWhatTheWriteKeeps(t *testing.T) {
	// PROJECT_PATH embeds no URL credentials, so only a mark
	// can mask it.
	const key, typed = "PROJECT_PATH", "plain-typed-value"
	entries := []ui.EnvEntry{{Key: key, Value: typed}}

	// The profile already holds the key marked, as a previous add left it.
	f := newAddFixture(t, "profiles:\n  work:\n    env:\n      ~PROJECT_PATH: old\n")
	ws := f.globalWS()
	opened := openAdd(t, ws, "work")
	d, _, err := addDraft(cloneDraft(opened.Draft), &opened.Context, opened.Draft, entries)
	if err != nil {
		t.Fatal(err)
	}
	sum := buildSummary(entries, map[string]string{}, nil, draftMarks(d, entries))
	if len(sum) != 1 || sum[0].Key != "~"+key {
		t.Fatalf("a stored mark must survive a plain retype in the preview: %+v", sum)
	}
	if strings.Contains(sum[0].Value, typed) {
		t.Fatalf("the stored mark must mask the preview value: %+v", sum[0])
	}
	if _, err := profiles.Save(ws, "work", profiles.Options{}, d); err != nil {
		t.Fatal(err)
	}
	if got := readAddProfile(t, f.global, "work"); !got.Marked[key] {
		t.Fatalf("the saved profile must keep the stored mark: %+v", got)
	}

	// Mirror: the chain marks the key, the profile stores it plainly, and an own
	// entry outranks an inherited mark — so the preview stays bare exactly as the
	// write leaves it.
	f = newAddFixture(t, "profiles:\n  base:\n    env:\n      ~PROJECT_PATH: parent\n  work:\n    extends: base\n    env:\n      PROJECT_PATH: old\n")
	ws = f.globalWS()
	opened = openAdd(t, ws, "work")
	d, _, err = addDraft(cloneDraft(opened.Draft), &opened.Context, opened.Draft, entries)
	if err != nil {
		t.Fatal(err)
	}
	sum = buildSummary(entries, map[string]string{key: "parent"}, map[string]bool{key: true}, draftMarks(d, entries))
	if len(sum) != 1 || sum[0].Key != key {
		t.Fatalf("an own entry outranks the inherited mark, so the preview must stay bare: %+v", sum)
	}
	if sum[0].Value != typed {
		t.Fatalf("an unmarked preview keeps its value readable: %+v", sum[0])
	}
	if _, err := profiles.Save(ws, "work", profiles.Options{}, d); err != nil {
		t.Fatal(err)
	}
	if got := readAddProfile(t, f.global, "work"); got.Marked[key] {
		t.Fatalf("the saved profile must stay unmarked: %+v", got)
	}
}

func TestUpsertEntry(t *testing.T) {
	entries := []ui.EnvEntry{{Key: "A", Value: "1"}, {Key: "B", Value: "2"}}
	entries = upsertEntry(entries, ui.EnvEntry{Key: "A", Value: "9"})
	if len(entries) != 2 || entries[0].Value != "9" {
		t.Fatalf("upsert should replace existing key: %+v", entries)
	}
	entries = upsertEntry(entries, ui.EnvEntry{Key: "C", Value: "3"})
	if len(entries) != 3 || entries[2].Key != "C" {
		t.Fatalf("upsert should append new key: %+v", entries)
	}
}

// TestAddMarksInheritAcrossLayers pins add's half of the write-side mark rule:
// an entry the picked chain marks is written marked, a key marked nowhere is
// not, and the target file's own unmarked entry outranks the inherited mark.
func TestAddMarksInheritAcrossLayers(t *testing.T) {
	entries := []ui.EnvEntry{{Key: "GH_TOKEN", Value: "typed"}, {Key: "PLAIN", Value: "p"}}
	f := newAddFixture(t, "profiles:\n  base:\n    env:\n      ~GH_TOKEN: parent\n")

	ws := f.localWS()
	opened := openAdd(t, ws, "work")
	base := addWithExtends(t, ws, opened, []string{"base"})
	d, _, err := addDraft(base, &opened.Context, opened.Draft, entries)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := d.Env.Get("GH_TOKEN"); !v.Marked {
		t.Fatalf("GH_TOKEN = %+v, want the inherited mark kept on a plain retype", v)
	}
	if v, _ := d.Env.Get("PLAIN"); v.Marked {
		t.Fatalf("PLAIN = %+v, want it unmarked", v)
	}

	ws = f.local(t, "profiles:\n  work:\n    extends: base\n    env:\n      GH_TOKEN: old\n")
	opened = openAdd(t, ws, "work")
	d, _, err = addDraft(cloneDraft(opened.Draft), &opened.Context, opened.Draft, entries)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := d.Env.Get("GH_TOKEN"); v.Marked {
		t.Fatalf("the target's own unmarked entry must win: %+v", v)
	}
}

// TestAddWritesInheritedMark pins add's wiring at the file level, not just the
// helper: the profile add writes carries the mark its picked parent supplies
// from the other layer, and a key nothing marks stays plain.
func TestAddWritesInheritedMark(t *testing.T) {
	entries := []ui.EnvEntry{{Key: "GH_TOKEN", Value: "typed"}, {Key: "PLAIN", Value: "p"}}
	f := newAddFixture(t, "profiles:\n  base:\n    env:\n      ~GH_TOKEN: parent\n")
	ws := f.localWS()
	opened := openAdd(t, ws, "work")
	base := addWithExtends(t, ws, opened, []string{"base"})
	d, _, err := addDraft(base, &opened.Context, opened.Draft, entries)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := profiles.Save(ws, "work", profiles.Options{}, d); err != nil {
		t.Fatalf("save: %v", err)
	}
	got := readAddProfile(t, store.LocalPath(), "work")
	if !got.Marked["GH_TOKEN"] {
		t.Fatalf("the inherited mark must reach the file: %#v", got.Marked)
	}
	if got.Marked["PLAIN"] {
		t.Fatalf("a key nothing marks must stay plain: %#v", got.Marked)
	}
	data, err := os.ReadFile(store.LocalPath())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "~GH_TOKEN") {
		t.Fatalf("file does not write the mark:\n%s", data)
	}
}

// TestAddMergesTypedMarks pins the two mark answers as a merge, not a
// choice: a typed mark outranks a file that implies none, while an inherited
// mark survives an entry the user typed plainly — a plain entry carries no
// information, so it can neither mark nor unmark.
func TestAddMergesTypedMarks(t *testing.T) {
	entries := []ui.EnvEntry{
		{Key: "GH_TOKEN", Value: "typed"},
		{Key: "PROJECT_PATH", Value: "/tmp", Secret: true},
		{Key: "~SECOND", Value: "s"},
	}
	f := newAddFixture(t, "profiles:\n  base:\n    env:\n      ~GH_TOKEN: parent\n")
	ws := f.localWS()
	opened := openAdd(t, ws, "work")
	base := addWithExtends(t, ws, opened, []string{"base"})
	d, _, err := addDraft(base, &opened.Context, opened.Draft, entries)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := profiles.Save(ws, "work", profiles.Options{}, d); err != nil {
		t.Fatalf("save: %v", err)
	}
	got := readAddProfile(t, store.LocalPath(), "work")
	if !got.Marked["GH_TOKEN"] {
		t.Fatalf("the inherited mark must survive: %#v", got.Marked)
	}
	if !got.Marked["PROJECT_PATH"] {
		t.Fatalf("the typed mark must reach the file: %#v", got.Marked)
	}
	if !got.Marked["SECOND"] {
		t.Fatalf("a key typed with ~ must reach the file marked: %#v", got.Marked)
	}
	if _, ok := got.Env["~SECOND"]; ok {
		t.Fatalf("env = %#v, the mark must never key the map", got.Env)
	}
}

// TestAddRefusesToClobberCiphertextWithoutKey pins the missing-key gate: writing
// a typed value over a value only a key can read destroys that secret, so the add
// refuses and names the keys instead of overwriting them.
func TestAddRefusesToClobberCiphertextWithoutKey(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ENVER_KEY", "")
	// A fresh user config directory holds no key cache.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	kpath := filepath.Join(dir, "key")
	if err := store.GenerateKey(kpath, true); err != nil {
		t.Fatal(err)
	}
	key, salt, err := store.LoadKey(kpath)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := crypto.EncryptValue("hunter2", "TOKEN", key, salt, crypto.CurrentParams)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, ".enver.yaml")
	if err := config.UpsertProfile(path, "work", config.Profile{Env: map[string]string{"PLAIN": "old"}}, false, false); err != nil {
		t.Fatal(err)
	}
	entries := []ui.EnvEntry{{Key: "TOKEN", Value: "typed"}, {Key: "PLAIN", Value: "typed"}, {Key: "~MARKED", Value: "typed"}}
	noKey := workspace.Describe(workspace.Flags{ConfigPath: path, Global: true, NoLocal: true})
	withKey := workspace.Describe(workspace.Flags{ConfigPath: path, KeyPath: kpath, Global: true, NoLocal: true})

	if err := ciphertextClobberError(noKey, path, "work", entries); err != nil {
		t.Fatalf("a profile holding no ciphertext has nothing to clobber: %v", err)
	}
	// The file gains the sealed value after the command loaded it: the gate
	// answers from the file as it stands, not from the load snapshot.
	if err := config.UpsertProfile(path, "work", config.Profile{Env: map[string]string{"TOKEN": sealed}}, false, false); err != nil {
		t.Fatal(err)
	}
	err = ciphertextClobberError(noKey, path, "work", entries)
	// The refusal states the fact alone and carries the next step apart: a
	// value that cannot be reproduced is overwritten only by a key holder.
	const want = "refusing to overwrite the encrypted value of TOKEN: no key is available"
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
	var typed *apperr.Error
	if !errors.As(err, &typed) || typed.Hint.Text != app.NoKeyHint {
		t.Fatalf("the next step must be the one of a missing key, carried apart from the fact, got %v", err)
	}
	if err := ciphertextClobberError(withKey, path, "work", entries); err != nil {
		t.Fatalf("with a key available the typed overwrite proceeds: %v", err)
	}
	if err := ciphertextClobberError(noKey, path, "missing", entries); err != nil {
		t.Fatalf("a profile the file does not hold has nothing to clobber: %v", err)
	}
}

// TestAddBootstrapOverRemoteWritesPatch pins the collector's half of the patch
// bootstrap: a profile that exists only as remote content is what add creates
// a user-layer copy of. The copy lands in the write target with the mark the
// remote declares, the pulled content stays byte-identical so a re-pull finds
// what it expects, and the patch composes on top: the remote's other keys
// still resolve and the patched one wins.
func TestAddBootstrapOverRemoteWritesPatch(t *testing.T) {
	const content = "profiles:\n  ollama:\n    env:\n      ~GH_TOKEN: remote-secret\n      MODEL: llama\n"
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("ENVER_KEY", "")
	t.Chdir(t.TempDir())
	rs := store.DefaultRemotes()
	if err := config.WriteRemoteContent(rs, "llm", []byte(content)); err != nil {
		t.Fatalf("write remote content: %v", err)
	}
	if err := config.WriteRemoteState(rs, "llm", config.RemoteState{URL: "https://example.com/enver.yaml", PulledAt: time.Now()}); err != nil {
		t.Fatalf("write remote state: %v", err)
	}
	global := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(global, []byte("remotes:\n  llm:\n    url: https://example.com/enver.yaml\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ws := workspace.Describe(workspace.Flags{ConfigPath: global, Global: true})
	const name = "llm/ollama"
	view := addView(t, ws)
	if !view.Has(name) || !config.IsRemoteLayer(view.Layer(name)) {
		t.Fatalf("fixture premise: %q must resolve through the remote projection (%v)", name, view.ProfileNames())
	}
	opened := openAdd(t, ws, name)
	if !opened.Created {
		t.Fatalf("fixture premise: the write target must not declare %q yet", name)
	}

	d, _, err := addDraft(cloneDraft(opened.Draft), &opened.Context, opened.Draft, []ui.EnvEntry{{Key: "GH_TOKEN", Value: "mine"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := profiles.Save(ws, name, profiles.Options{}, d); err != nil {
		t.Fatal(err)
	}
	prof := readAddProfile(t, global, name)
	if !prof.Marked["GH_TOKEN"] {
		t.Fatalf("the mark the remote declares must reach the patch: %#v", prof.Marked)
	}
	if _, ok := prof.Env["MODEL"]; ok {
		t.Fatalf("the backdrop must not be written into the patch copy: %#v", prof.Env)
	}
	data, err := os.ReadFile(global)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "~GH_TOKEN") {
		t.Fatalf("the target file must spell the inherited mark:\n%s", data)
	}
	pulled, err := os.ReadFile(rs.ContentPath("llm"))
	if err != nil {
		t.Fatal(err)
	}
	if string(pulled) != content {
		t.Fatalf("the pulled content must stay untouched:\n%s", pulled)
	}

	merged := addView(t, ws)
	r, err := merged.Resolve([]string{name})
	if err != nil {
		t.Fatalf("resolve the patched profile: %v", err)
	}
	if r.Env["MODEL"] != "llama" || r.Env["GH_TOKEN"] != "mine" {
		t.Fatalf("resolved env = %#v, want the remote's MODEL and the patch's GH_TOKEN", r.Env)
	}
	if !r.Marked["GH_TOKEN"] {
		t.Fatalf("the patched key must resolve marked: %#v", r.Marked)
	}
}
