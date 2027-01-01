package tui

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/app/profiles"
	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/envname"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/model/change"
	"github.com/neiromaster/enver/internal/resolve"
	"github.com/neiromaster/enver/internal/store"
	"github.com/neiromaster/enver/internal/ui"
	"github.com/neiromaster/enver/internal/workspace"
)

func TestNewEditStateSortedWithComments(t *testing.T) {
	prof := config.Profile{Extends: config.Extends{"base"}, Env: map[string]string{"B": "2", "A": "1"}}
	comments := map[string]string{"A": "the A"}
	s := plainState(t, "p", prof, comments, true)
	if !s.extends().Has("base") || !s.isDefault || len(s.entries()) != 2 {
		t.Fatalf("state = %+v", s)
	}
	if s.entries()[0].Key != "A" || s.entries()[1].Key != "B" {
		t.Fatalf("entries not sorted: %+v", s.entries())
	}
	if s.entries()[0].Comment != "the A" {
		t.Fatalf("comment lost: %+v", s.entries())
	}
}

func TestEditStateUpsertUpdateAndAppend(t *testing.T) {
	s := plainState(t, "p", config.Profile{Env: map[string]string{"A": "1"}}, nil, false)
	s.upsert(ui.EnvEntry{Key: "A", Value: "1-new", Comment: "c"})
	s.upsert(ui.EnvEntry{Key: "B", Value: "2"})
	if s.entries()[0].Value != "1-new" || s.entries()[0].Comment != "c" {
		t.Fatalf("update wrong: %+v", s.entries())
	}
	if len(s.entries()) != 2 || s.entries()[1].Key != "B" {
		t.Fatalf("append wrong: %+v", s.entries())
	}
}

func TestEditStateDeleteKey(t *testing.T) {
	s := plainState(t, "p", config.Profile{Env: map[string]string{"A": "1", "B": "2"}}, nil, false)
	s.deleteKey("A")
	if _, ok := s.find("A"); ok || len(s.entries()) != 1 {
		t.Fatalf("delete failed: %+v", s.entries())
	}
}

func TestEditStateCanCommitInvariant(t *testing.T) {
	empty := plainState(t, "p", config.Profile{}, nil, false)
	if err := empty.canCommit(); err == nil {
		t.Fatal("empty non-extending profile should not commit")
	}
	withExtends := plainState(t, "p", config.Profile{Extends: config.Extends{"base"}}, nil, false)
	if err := withExtends.canCommit(); err != nil {
		t.Fatalf("extends-only should commit: %v", err)
	}
}

func TestEditStateDirtyDetection(t *testing.T) {
	// Freshly loaded: clean, including a comment and extends and default.
	s := plainState(t, "p", config.Profile{Extends: config.Extends{"base"}, Env: map[string]string{"A": "1"}},
		map[string]string{"A": "c"}, true)
	if s.dirty() {
		t.Fatal("freshly loaded state should not be dirty")
	}

	// Net-zero edits: add then delete, modify then revert -> still clean.
	s.upsert(ui.EnvEntry{Key: "B", Value: "2"})
	s.deleteKey("B")
	if s.dirty() {
		t.Fatal("add-then-delete should be net clean")
	}
	s.upsert(ui.EnvEntry{Key: "A", Value: "1-new", Comment: "c"})
	if !s.dirty() {
		t.Fatal("modified value should be dirty")
	}
	s.upsert(ui.EnvEntry{Key: "A", Value: "1", Comment: "c"})
	if s.dirty() {
		t.Fatal("reverted value should be clean again")
	}

	s.deleteKey("A")
	if !s.dirty() {
		t.Fatal("deleted entry should be dirty")
	}

	// Changed extends from clean state.
	se := plainState(t, "p", config.Profile{Env: map[string]string{"A": "1"}}, nil, false)
	se.setExtends(config.Extends{"base"})
	if !se.dirty() {
		t.Fatal("changed extends should be dirty")
	}

	// Toggled default from clean state.
	sd := plainState(t, "p", config.Profile{Env: map[string]string{"A": "1"}}, nil, false)
	sd.isDefault = true
	if !sd.dirty() {
		t.Fatal("toggled default should be dirty")
	}

	// Pending profile deletion from clean state.
	sp := plainState(t, "p", config.Profile{Env: map[string]string{"A": "1"}}, nil, false)
	sp.deleteProfile = true
	if !sp.dirty() {
		t.Fatal("pending delete should be dirty")
	}
}

func TestMenuOptionsDoneMarksUnsaved(t *testing.T) {
	s := plainState(t, "p", config.Profile{Env: map[string]string{"A": "1"}}, nil, false)
	if got := doneLabelOf(s.menuOptions(nil, nil)); got != "Done" {
		t.Fatalf("clean Done label = %q, want %q", got, "Done")
	}
	s.upsert(ui.EnvEntry{Key: "A", Value: "2"})
	if got := doneLabelOf(s.menuOptions(nil, nil)); got != "Done • unsaved changes" {
		t.Fatalf("dirty Done label = %q, want unsaved marker", got)
	}
}

func doneLabelOf(opts []ui.Option) string {
	for _, o := range opts {
		if o.Value == actionDone {
			return o.Label
		}
	}
	return ""
}

func optionLabels(opts []ui.Option) string {
	var labels []string
	for _, o := range opts {
		labels = append(labels, o.Label)
	}
	return strings.Join(labels, "|")
}

func TestMenuOptionsContainsVarsInheritedAndActions(t *testing.T) {
	s := plainState(t, "p", config.Profile{Env: map[string]string{"OWN": "x"}}, nil, false)
	inherited := []ui.EnvEntry{{Key: "INH", Value: "y"}}
	labels := optionLabels(s.menuOptions(inherited, nil))
	for _, want := range []string{"OWN", "INH", "Add variable", "Change extends", "Done", "Delete variable", "Delete profile", "Set as default"} {
		if !strings.Contains(labels, want) {
			t.Fatalf("menu missing %q: %s", want, labels)
		}
	}
}

// TestMenuOptionsMaskSecretValues pins the masking policy: the edit menu is a
// display-only listing, so marked values mask there exactly as they do in
// show, and a bare name masks nothing. Selecting a row still opens the
// full-value card.
func TestMenuOptionsMaskSecretValues(t *testing.T) {
	marked := plainState(t, "p", config.Profile{
		Env:    map[string]string{"API_SECRET": "hunter2", "PLAIN": "visible"},
		Marked: map[string]bool{"API_SECRET": true},
	}, nil, false)
	labels := optionLabels(marked.menuOptions(nil, nil))
	if strings.Contains(labels, "hunter2") {
		t.Fatalf("menu leaked a marked secret: %s", labels)
	}
	if !strings.Contains(labels, "visible") {
		t.Fatalf("non-secret value missing: %s", labels)
	}

	bare := plainState(t, "p", config.Profile{Env: map[string]string{"API_SECRET": "hunter2"}}, nil, false)
	bareLabels := optionLabels(bare.menuOptions(nil, nil))
	if !strings.Contains(bareLabels, "hunter2") {
		t.Fatalf("a bare name must mask nothing: %s", bareLabels)
	}
}

// TestMenuOptionsMasksMarkedValue pins the mark's display half: a value whose
// key carries the secret mark masks whatever its name or value looks like,
// on own and inherited rows alike — and it stays visible without the mark.
func TestMenuOptionsMasksMarkedValue(t *testing.T) {
	marked := plainState(t, "p", config.Profile{
		Env:    map[string]string{"K": "hunter2"},
		Marked: map[string]bool{"K": true},
	}, nil, false)
	labels := optionLabels(marked.menuOptions([]ui.EnvEntry{{Key: "GH", Value: "hunter2", Secret: true}}, nil))
	if strings.Contains(labels, "hunter2") {
		t.Fatalf("menu leaked a marked value: %s", labels)
	}

	plain := plainState(t, "p", config.Profile{Env: map[string]string{"K": "hunter2"}}, nil, false)
	plainLabels := optionLabels(plain.menuOptions([]ui.EnvEntry{{Key: "GH", Value: "hunter2"}}, nil))
	if !strings.Contains(plainLabels, "hunter2") {
		t.Fatalf("an unmarked value must stay visible: %s", plainLabels)
	}
}

// TestMenuOptionsMasksInheritedRemoteCiphertext pins the inherited-row half of
// the menu's display policy: resolution never decrypts, so a remote profile's
// sealed value reaches the listing as ciphertext under a name and a mark that
// say nothing about secrecy. The row must mask it the way an own encrypted row
// masks instead of printing the ciphertext, and a readable inherited sibling
// must stay visible.
func TestMenuOptionsMasksInheritedRemoteCiphertext(t *testing.T) {
	sealed := sealedValue(t, "REMOTE_DATA", "author-secret")
	remote, err := config.Project(config.Config{Profiles: map[string]config.Profile{
		"base": {Env: map[string]string{"REMOTE_DATA": sealed, "REMOTE_PLAIN": "visible"}},
	}}, "llm", false)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.StackView{Stack: resolve.Stack{{Kind: resolve.Remote, Record: "llm", Doc: remote.Model()}}}
	pr, err := cfg.Resolve([]string{"llm/base"})
	if err != nil {
		t.Fatalf("resolve the remote profile: %v", err)
	}
	if s := pr.Sources["REMOTE_DATA"]; !config.IsRemoteLayer(s.Layer) {
		t.Fatalf("fixture premise broken: REMOTE_DATA layer = %q, want a remote layer", s.Layer)
	}

	s := plainState(t, "llm/local", config.Profile{
		Extends: config.Extends{"llm/base"},
		Env:     map[string]string{"OWN": "x"},
	}, nil, false)
	opts := s.menuOptions(listedInheritedForState(stage{view: cfg, target: resolve.Global}, s), nil)

	row := findOption(t, opts, "inherited:REMOTE_DATA")
	if strings.Contains(row.Label, sealed) {
		t.Fatalf("menu printed inherited ciphertext: %q", row.Label)
	}
	if !strings.Contains(row.Label, "(len=") {
		t.Fatalf("sealed inherited row should mask like an encrypted own row, got %q", row.Label)
	}
	if got := findOption(t, opts, "inherited:REMOTE_PLAIN"); !strings.HasSuffix(got.Label, "= visible") {
		t.Fatalf("readable inherited value must stay visible, got %q", got.Label)
	}
}

// TestMarkedRowsShowTheMark pins the label half of the mark: every picker that
// lists a variable — menu, Secrets, delete, manage unsets — spells a marked one
// ~KEY, while the row value stays the runtime name the commit writes and a
// declared fence keeps its own spelling.
func TestMarkedRowsShowTheMark(t *testing.T) {
	s := plainState(t, "p", config.Profile{
		Env:    map[string]string{"K": "hunter2hunter2", "PLAIN": "visible"},
		Marked: map[string]bool{"K": true},
	}, nil, false)

	for name, opts := range map[string][]ui.Option{
		"menu":    s.menuOptions(nil, nil),
		"secrets": secretsOptions(s, nil),
	} {
		row := findOption(t, opts, "K")
		if !strings.HasPrefix(row.Label, "~K = ") {
			t.Fatalf("%s row = %q, want the marked spelling", name, row.Label)
		}
		if plain := findOption(t, opts, "PLAIN"); strings.HasPrefix(plain.Label, "~") {
			t.Fatalf("%s row = %q, an unmarked key must not carry the mark", name, plain.Label)
		}
	}

	del := deleteVarOptions(s, nil)
	if got := findOption(t, del, "K"); got.Label != "~K" {
		t.Fatalf("delete row = %q, want ~K", got.Label)
	}
	if got := findOption(t, del, "PLAIN"); got.Label != "PLAIN" {
		t.Fatalf("delete row = %q, want PLAIN", got.Label)
	}

	fenced := plainState(t, "p", config.Profile{
		Env:    map[string]string{"K": "hunter2hunter2"},
		Marked: map[string]bool{"K": true},
		Unset:  config.Unsets{"FENCED"},
	}, nil, false)
	unsets := manageUnsetOptions(fenced, []ui.EnvEntry{{Key: "INH", Value: "x", Secret: true}})
	if got := findOption(t, unsets, "K").Label; got != "~K (own)" {
		t.Fatalf("manage-unsets own row = %q, want ~K (own)", got)
	}
	if got := findOption(t, unsets, "INH").Label; got != "~INH (inherited)" {
		t.Fatalf("manage-unsets inherited row = %q, want ~INH (inherited)", got)
	}
	if got := findOption(t, unsets, "FENCED").Label; got != "FENCED (declared here)" {
		t.Fatalf("a declared fence row holds a fence spelling, not a variable: %q", got)
	}
}

func TestParseMenuChoice(t *testing.T) {
	s := plainState(t, "p", config.Profile{Env: map[string]string{"OWN": "x"}}, nil, false)
	if kind, key := parseMenuChoice("OWN", s); kind != "own" || key != "OWN" {
		t.Fatalf("own choice: kind=%q key=%q", kind, key)
	}
	if kind, key := parseMenuChoice(actionDone, s); kind != "action" || key != actionDone {
		t.Fatalf("action choice: kind=%q key=%q", kind, key)
	}
	// An override row's Value is the bare key, so it classifies as "own".
	overrideState := plainState(t, "p", config.Profile{Extends: config.Extends{"base"}, Env: map[string]string{"SHADOW": "mine"}}, nil, false)
	if kind, key := parseMenuChoice("SHADOW", overrideState); kind != "own" || key != "SHADOW" {
		t.Fatalf("override choice: kind=%q key=%q", kind, key)
	}
}

func TestInheritedForStateReflectsWorkingExtends(t *testing.T) {
	cfg := config.Config{Profiles: map[string]config.Profile{
		"base": {Env: map[string]string{"FROM_BASE": "b"}},
	}}
	// Working copy starts with no extends: nothing inherited.
	s := plainState(t, "a", config.Profile{Env: map[string]string{"OWN": "x"}}, nil, false)
	if got := inheritedForState(stageOf(cfg), s); len(got) != 0 {
		t.Fatalf("expected no inherited before extends set, got %+v", got)
	}
	// User picks "extends base" inside the editor without committing.
	s.setExtends(config.Extends{"base"})
	got := inheritedForState(stageOf(cfg), s)
	if len(got) != 1 || got[0].Key != "FROM_BASE" {
		t.Fatalf("expected FROM_BASE inherited after extends change, got %+v", got)
	}
}

func TestInheritedForStateReexposesDeletedShadow(t *testing.T) {
	// own OWN shadows base OWN; deleting the own copy should re-expose the inherited one.
	cfg := config.Config{Profiles: map[string]config.Profile{
		"base": {Env: map[string]string{"OWN": "from-base"}},
	}}
	s := plainState(t, "a", config.Profile{Extends: config.Extends{"base"}, Env: map[string]string{"OWN": "mine"}}, nil, false)
	if got := inheritedForState(stageOf(cfg), s); len(got) != 0 {
		t.Fatalf("expected no inherited while own shadows, got %+v", got)
	}
	s.deleteKey("OWN")
	got := inheritedForState(stageOf(cfg), s)
	if len(got) != 1 || got[0].Key != "OWN" || got[0].Value != "from-base" {
		t.Fatalf("expected inherited OWN after shadow deleted, got %+v", got)
	}
}

func TestInheritedForStateEmptyOnCycle(t *testing.T) {
	cfg := config.Config{Profiles: map[string]config.Profile{
		"a": {Extends: config.Extends{"b"}},
		"b": {Extends: config.Extends{"a"}, Env: map[string]string{"K": "v"}},
	}}
	s := plainState(t, "a", config.Profile{Env: map[string]string{"OWN": "x"}}, nil, false)
	s.setExtends(config.Extends{"b"}) // would cycle
	if got := inheritedForState(stageOf(cfg), s); got != nil {
		t.Fatalf("expected nil inherited on pending cycle, got %+v", got)
	}
}

func TestCommitValidateCycleRejected(t *testing.T) {
	// a -> b -> a is a cycle.
	cfg := config.Config{Profiles: map[string]config.Profile{
		"a": {Extends: config.Extends{"b"}},
		"b": {Extends: config.Extends{"a"}},
	}}
	s := plainState(t, "a", config.Profile{Extends: config.Extends{"b"}, Env: map[string]string{"K": "v"}}, nil, false)
	s.setExtends(config.Extends{"b"}) // a extending b, where b extends a
	if err := commitValidate(stageOf(cfg), s); err == nil {
		t.Fatal("cycle not rejected")
	}
}

func TestApplyExtendsPickRejectsCycle(t *testing.T) {
	cfg := config.Config{Profiles: map[string]config.Profile{
		"a":    {Env: map[string]string{"K": "v"}},
		"b":    {Extends: config.Extends{"a"}},
		"base": {},
	}}
	s := plainState(t, "a", config.Profile{}, nil, false)
	s.setExtends(config.Extends{"base"})
	err := applyExtendsPick(stageOf(cfg), "a", &s, []string{"b"})
	if err == nil {
		t.Fatal("cycling pick accepted")
	}
	if len(s.extends()) != 1 || s.extends()[0] != "base" {
		t.Fatalf("state changed on rejected pick: %v", s.extends())
	}
}

func TestApplyExtendsPickAppliesAndClears(t *testing.T) {
	cfg := config.Config{Profiles: map[string]config.Profile{"base": {}}}
	s := plainState(t, "a", config.Profile{}, nil, false)
	if err := applyExtendsPick(stageOf(cfg), "a", &s, []string{"base"}); err != nil {
		t.Fatalf("valid pick rejected: %v", err)
	}
	if len(s.extends()) != 1 || s.extends()[0] != "base" {
		t.Fatalf("pick not applied: %v", s.extends())
	}
	if err := applyExtendsPick(stageOf(cfg), "a", &s, nil); err != nil {
		t.Fatalf("clear rejected: %v", err)
	}
	if s.extends() != nil {
		t.Fatalf("clear left extends: %v", s.extends())
	}
}

func TestCommitValidateValidExtends(t *testing.T) {
	cfg := config.Config{Profiles: map[string]config.Profile{
		"base": {Env: map[string]string{"K": "v"}},
		"a":    {Env: map[string]string{"K2": "v2"}},
	}}
	s := plainState(t, "a", config.Profile{Extends: config.Extends{"base"}, Env: map[string]string{"K2": "v2"}}, nil, false)
	if err := commitValidate(stageOf(cfg), s); err != nil {
		t.Fatalf("valid extends rejected: %v", err)
	}
}

func TestCommitValidateEmpty(t *testing.T) {
	s := plainState(t, "a", config.Profile{}, nil, false)
	if err := commitValidate(stageOf(config.Config{}), s); err == nil {
		t.Fatal("empty non-extending profile should not validate")
	}
}

func TestCommitEditRoundTripsCommentsAndDefault(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := config.UpsertProfile(path, "p",
		config.Profile{Env: map[string]string{"A": "1", "B": "2"}, Comments: map[string]string{"A": "a-hint", "B": "b-hint"}},
		true, false); err != nil {
		t.Fatal(err)
	}
	prof, isDefault, _, err := config.ReadProfile(path, "p")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Default: "p", Profiles: map[string]config.Profile{"p": prof}}
	s := plainState(t, "p", prof, prof.Comments, isDefault)
	// Edit A (keep comment), delete B, add C with a comment.
	s.upsert(ui.EnvEntry{Key: "A", Value: "1-new", Comment: "a-hint"})
	s.deleteKey("B")
	s.upsert(ui.EnvEntry{Key: "C", Value: "3", Comment: "c-hint"})
	if _, err := commitEdit(testWS(path), stageOf(cfg), s, true, nil); err != nil {
		t.Fatalf("commitEdit: %v", err)
	}
	p, isDef, _, err := config.ReadProfile(path, "p")
	if err != nil {
		t.Fatal(err)
	}
	got := p.Comments
	if got["A"] != "a-hint" || got["C"] != "c-hint" {
		t.Fatalf("comments not preserved on surviving vars: %v", got)
	}
	if _, has := got["B"]; has {
		t.Fatal("deleted var's comment survived")
	}
	if !isDef {
		t.Fatal("default not preserved through edit")
	}
}

func TestMenuOptionsMarksOverrides(t *testing.T) {
	cfg := config.Config{Profiles: map[string]config.Profile{
		"base": {Env: map[string]string{"SHADOW": "from-base"}},
	}}
	s := plainState(t, "p", config.Profile{Extends: config.Extends{"base"}, Env: map[string]string{"SHADOW": "mine", "OWN": "x"}}, nil, false)
	// Integration reality: SHADOW is an override, so inheritedForState excludes it.
	if got := inheritedForState(stageOf(cfg), s); len(got) != 0 {
		t.Fatalf("shadowed key leaked into inherited set: %+v", got)
	}
	opts := s.menuOptions(inheritedForState(stageOf(cfg), s), overrideKeySet(stageOf(cfg), s))
	for _, o := range opts {
		switch o.Value {
		case "SHADOW":
			if o.Icon != ui.IconOverride {
				t.Fatalf("override SHADOW should carry IconOverride, got %q", o.Icon)
			}
		case "OWN":
			if o.Icon != "" {
				t.Fatalf("non-override OWN should have no icon, got %q", o.Icon)
			}
		}
	}
}

func TestWorkingCopyResolvesWorkingExtendsAndEnv(t *testing.T) {
	cfg := config.Config{Profiles: map[string]config.Profile{
		"base":  {Env: map[string]string{"FROM_BASE": "b"}},
		"other": {Env: map[string]string{"O": "o"}},
	}}
	s := plainState(t, "a", config.Profile{Env: map[string]string{"OWN": "x"}}, nil, false)
	s.setExtends(config.Extends{"base"}) // changed in-session, not yet committed
	st := stageOf(cfg)
	r, err := st.resolveAs("a", workingCopy(s))
	if err != nil {
		t.Fatal(err)
	}
	if r.Env["FROM_BASE"] != "b" {
		t.Fatalf("the working extends must resolve: %v", r.Env)
	}
	if r.Env["OWN"] != "x" {
		t.Fatalf("the working env must resolve: %v", r.Env)
	}
	if !st.view.Has("other") || st.view.Has("a") {
		t.Fatal("the probe must leave the view it was built from untouched")
	}
}

func TestOverrideSeedFillsValueAndComment(t *testing.T) {
	inherited := []ui.EnvEntry{{Key: "FOO", Value: "inherited"}}
	seed := overrideSeed(inherited, map[string]string{"FOO": "the comment"}, "FOO")
	if seed.Key != "FOO" || seed.Value != "inherited" || seed.Comment != "the comment" {
		t.Fatalf("seed = %+v", seed)
	}
	// No comment resolved → empty comment, value still filled.
	seed2 := overrideSeed(inherited, nil, "FOO")
	if seed2.Value != "inherited" || seed2.Comment != "" {
		t.Fatalf("seed2 = %+v", seed2)
	}
	// Unknown key → no value filled.
	seed3 := overrideSeed(inherited, nil, "MISSING")
	if seed3.Value != "" {
		t.Fatalf("seed3 = %+v", seed3)
	}
}

// TestOverrideSeedCarriesSealedFlag pins the carry that makes the re-seal real:
// a row that reached the menu sealed seeds the card with its sealed flag, so a
// typed replacement is committed sealed instead of in the clear, while a readable
// row seeds no flag.
func TestOverrideSeedCarriesSealedFlag(t *testing.T) {
	sealed := sealedValue(t, "REMOTE_DATA", "author-secret")
	inherited := []ui.EnvEntry{{Key: "REMOTE_DATA", Value: sealed, Secret: true, Encrypted: true}}
	seed := overrideSeed(inherited, map[string]string{"REMOTE_DATA": "why"}, "REMOTE_DATA")
	if !seed.Encrypted {
		t.Fatalf("seed = %+v, want the inherited sealed flag carried", seed)
	}
	if seed.Value != sealed || !seed.Secret || seed.Comment != "why" {
		t.Fatalf("seed = %+v, want value, mark and comment carried too", seed)
	}

	plain := overrideSeed([]ui.EnvEntry{{Key: "REMOTE_PLAIN", Value: "visible"}}, nil, "REMOTE_PLAIN")
	if plain.Encrypted {
		t.Fatalf("seed = %+v, a readable row must not seed a sealed flag", plain)
	}
}

// TestOverrideSeedDropsDegradedValue pins the seed as the last line of defense:
// a degraded row's note is display text, so seeding the card with it would let a
// confirm write the note into the file as the value. Only the key and its comment
// survive.
func TestOverrideSeedDropsDegradedValue(t *testing.T) {
	degraded := ui.EnvEntry{Key: "K", Value: DegradedValue("no key"), Secret: true, Encrypted: true}
	seed := overrideSeed([]ui.EnvEntry{degraded}, nil, "K")
	if seed.Key != "K" || seed.Value != "" || seed.Secret || seed.Encrypted {
		t.Fatalf("seed = %+v, want only the key from a degraded row", seed)
	}

	withComment := overrideSeed([]ui.EnvEntry{degraded}, map[string]string{"K": "why"}, "K")
	if withComment.Value != "" || withComment.Secret || withComment.Encrypted || withComment.Comment != "why" {
		t.Fatalf("seed = %+v, want the comment kept beside an empty value", withComment)
	}
}

func TestDeleteVarOptionsMarksFences(t *testing.T) {
	s := plainState(t, "p",
		config.Profile{Env: map[string]string{"FKEY": "v", "OWN": "x"}, Unset: config.Unsets{"FKEY"}},
		nil, false)
	opts := deleteVarOptions(s, nil)
	fenced := findOption(t, opts, "FKEY")
	if fenced.Icon != ui.IconUnset || !strings.Contains(fenced.Label, "· unset") {
		t.Fatalf("fenced row = %q / %q, want ⊘ · unset", fenced.Icon, fenced.Label)
	}
	plain := findOption(t, opts, "OWN")
	if plain.Icon != "" || strings.Contains(plain.Label, "· unset") {
		t.Fatalf("unfenced row = %q / %q, want plain", plain.Icon, plain.Label)
	}
}

func TestOverrideKeySetIgnoresWorkingFences(t *testing.T) {
	cfg := config.Config{Profiles: map[string]config.Profile{
		"base": {Env: map[string]string{"SHADOW": "from-base"}},
	}}
	s := plainState(t, "p",
		config.Profile{Extends: config.Extends{"base"},
			Env:   map[string]string{"SHADOW": "mine"},
			Unset: config.Unsets{"SHADOW"}},
		nil, false)
	if !overrideKeySet(stageOf(cfg), s)["SHADOW"] {
		t.Fatal("a fenced override should still count as parent-contributed")
	}
	// The resolved inherited view stays fence-aware — the two probes disagree on purpose.
	if got := inheritedForState(stageOf(cfg), s); len(got) != 0 {
		t.Fatalf("fenced key leaked into the resolved inherited view: %+v", got)
	}
}

// TestUpsertLiftsTheDefineFence pins that defining a key drops the copy's own
// unset of it — one copy cannot both set and unset a key — through the rule of
// the core, which lifts the fence when the variable is set; the rest of the
// list is left alone. The lift is printed once for the key it touches, as the
// screen always said: the unset was a decision the user once made.
func TestUpsertLiftsTheDefineFence(t *testing.T) {
	s := plainState(t, "p",
		config.Profile{Env: map[string]string{"A": "1"}, Unset: config.Unsets{"X", "FKEY"}}, nil, false)
	out := captureStdout(t, func() {
		s.upsert(ui.EnvEntry{Key: "PLAIN", Value: "2"})
	})
	if !nameSetsEqual(s.unset(), config.Unsets{"X", "FKEY"}) {
		t.Fatalf("an unfenced define touched the list: %v", s.unset())
	}
	if out != "" {
		t.Fatalf("an unfenced define printed: %q", out)
	}
	out = captureStdout(t, func() {
		s.upsert(ui.EnvEntry{Key: "FKEY", Value: "2"})
	})
	if !nameSetsEqual(s.unset(), config.Unsets{"X"}) {
		t.Fatalf("defining FKEY must lift its unset: %v", s.unset())
	}
	if want := "  unset FKEY lifted: a profile cannot both set and unset a key\n"; out != want {
		t.Fatalf("lifted note = %q, want %q", out, want)
	}
}

// TestCommitValidateRefusesSetAndUnset pins the last line before the write: a
// copy that sets and unsets one key would not load again, so it is refused.
func TestCommitValidateRefusesSetAndUnset(t *testing.T) {
	s := plainState(t, "p", config.Profile{Env: map[string]string{"A": "1"}}, nil, false)
	s.setUnset(config.Unsets{"A"})
	if err := commitValidate(stageOf(config.Config{}), s); err == nil || !strings.Contains(err.Error(), `both sets and unsets "A"`) {
		t.Fatalf("commitValidate = %v, want the set-and-unset refusal", err)
	}
	s.setUnset(config.Unsets{"B"})
	if err := commitValidate(stageOf(config.Config{}), s); err != nil {
		t.Fatalf("an unset of another key is fine: %v", err)
	}
}

func TestDeleteVarOptionsMarksOverrides(t *testing.T) {
	cfg := config.Config{Profiles: map[string]config.Profile{
		"base": {Env: map[string]string{"SHADOW": "from-base"}},
	}}
	s := plainState(t, "p", config.Profile{Extends: config.Extends{"base"}, Env: map[string]string{"SHADOW": "mine", "OWN": "x"}}, nil, false)
	opts := deleteVarOptions(s, overrideKeySet(stageOf(cfg), s))
	find := func(val string) ui.Option {
		for _, o := range opts {
			if o.Value == val {
				return o
			}
		}
		t.Fatalf("option %q not found", val)
		return ui.Option{}
	}
	shadow := find("SHADOW")
	if shadow.Icon != ui.IconOverride {
		t.Fatalf("override SHADOW should carry IconOverride, got %q", shadow.Icon)
	}
	if !strings.Contains(shadow.Label, "→ inherited") {
		t.Fatalf("SHADOW label should hint revert, got %q", shadow.Label)
	}
	own := find("OWN")
	if own.Icon != "" {
		t.Fatalf("non-override OWN should have no icon, got %q", own.Icon)
	}
	if strings.Contains(own.Label, "→ inherited") {
		t.Fatalf("OWN label should not hint revert, got %q", own.Label)
	}
}

func TestMenuOptionsInheritedUsesIcon(t *testing.T) {
	s := plainState(t, "p", config.Profile{Env: map[string]string{"OWN": "x"}}, nil, false)
	inherited := []ui.EnvEntry{{Key: "INH", Value: "y"}}
	opts := s.menuOptions(inherited, nil)
	for _, o := range opts {
		if o.Value == "inherited:INH" {
			if o.Icon != ui.IconInherited {
				t.Fatalf("inherited option icon = %q, want %q", o.Icon, ui.IconInherited)
			}
			if strings.Contains(o.Label, "(inherited)") {
				t.Fatalf("inherited label should drop the suffix: %q", o.Label)
			}
			return
		}
	}
	t.Fatal("inherited option not found in menu")
}

func findOption(t *testing.T, opts []ui.Option, value string) ui.Option {
	t.Helper()
	for _, o := range opts {
		if o.Value == value {
			return o
		}
	}
	t.Fatalf("option %q not found", value)
	return ui.Option{}
}

func TestEditStateDirtyDetectsUnsetChanges(t *testing.T) {
	s := plainState(t, "p", config.Profile{Env: map[string]string{"A": "1"}, Unset: config.Unsets{"X"}}, nil, false)
	if s.dirty() {
		t.Fatal("freshly loaded unset list should be clean")
	}
	s.setUnset(append(s.unset(), "Y"))
	if !s.dirty() {
		t.Fatal("appended unset should be dirty")
	}
	s.setUnset(config.Unsets{"X"})
	if s.dirty() {
		t.Fatal("restored unset list should be clean again")
	}
	s.setUnset(nil)
	if !s.dirty() {
		t.Fatal("removed unset fence should be dirty")
	}
}

// TestInheritedViaProbeUnionsBaseAndChain pins the rows of a base session:
// the remote base first, then the working chain's keys the base lacks, the
// base winning a shared key, own keys dropped, and a fence honored by both.
func TestInheritedViaProbeUnionsBaseAndChain(t *testing.T) {
	cfg := config.Config{Profiles: map[string]config.Profile{
		"parent": {Env: map[string]string{"B": "99", "C": "3"}},
		"p":      {},
	}}
	s := plainState(t, "p", config.Profile{Extends: config.Extends{"parent"}, Env: map[string]string{"A": "mine"}}, nil, false)
	s.base = &patchBase{env: map[string]string{"A": "1", "B": "2"}, marked: nil}

	keys := func(rows []ui.EnvEntry) []string {
		var out []string
		for _, e := range rows {
			out = append(out, e.Key+"="+e.Value)
		}
		return out
	}
	got := keys(inheritedViaProbe(stageOf(cfg), s, true))
	if want := []string{"B=2", "C=3"}; !slices.Equal(got, want) {
		t.Fatalf("rows = %v, want %v (own A kept out, base B over the parent's 99)", got, want)
	}

	s.setUnset(config.Unsets{"B"})
	if got, want := keys(inheritedViaProbe(stageOf(cfg), s, true)), []string{"C=3"}; !slices.Equal(got, want) {
		t.Fatalf("resolved view with a fence on B = %v, want %v", got, want)
	}
	if got, want := keys(inheritedViaProbe(stageOf(cfg), s, false)), []string{"B=2", "C=3"}; !slices.Equal(got, want) {
		t.Fatalf("listing with a fence on B = %v, want %v (kept, dimmed elsewhere)", got, want)
	}
}

// TestOverrideKeySetUnionsBaseAndChain pins the override marks of a base
// session: an own entry overrides when it hits a base key or a chain key.
func TestOverrideKeySetUnionsBaseAndChain(t *testing.T) {
	cfg := config.Config{Profiles: map[string]config.Profile{
		"parent": {Env: map[string]string{"C": "3"}},
		"p":      {},
	}}
	s := plainState(t, "p", config.Profile{Extends: config.Extends{"parent"}, Env: map[string]string{"A": "", "C": "", "D": ""}}, nil, false)
	s.base = &patchBase{env: map[string]string{"A": "1", "B": "2"}}

	got := overrideKeySet(stageOf(cfg), s)
	if !got["A"] || !got["C"] || got["D"] || len(got) != 2 {
		t.Fatalf("override set = %v, want exactly A (base) and C (chain)", got)
	}
}

// TestMenuOptionsOffersDeleteOnPatchedCopy separates the two flags: a session
// with a remote base keeps Delete profile as long as the copy exists, and
// hides it on a bootstrap that has nothing to delete.
func TestMenuOptionsOffersDeleteOnPatchedCopy(t *testing.T) {
	s := plainState(t, "p", config.Profile{Env: map[string]string{"A": "1"}}, nil, false)
	s.base = &patchBase{env: map[string]string{}}

	has := func(bootstrap bool) bool {
		s.bootstrap = bootstrap
		for _, o := range s.menuOptions(nil, nil) {
			if o.Value == actionDeleteProfile {
				return true
			}
		}
		return false
	}
	if !has(false) {
		t.Fatal("an existing copy must offer Delete profile")
	}
	if has(true) {
		t.Fatal("a bootstrap must hide Delete profile")
	}
}

func TestMenuOptionsManageUnsetsRow(t *testing.T) {
	s := plainState(t, "p", config.Profile{Env: map[string]string{"A": "1"}, Unset: config.Unsets{"X"}}, nil, false)
	opt := findOption(t, s.menuOptions(nil, nil), actionManageUnsets)
	if opt.Icon != ui.IconUnset {
		t.Fatalf("manage row icon = %q, want %q", opt.Icon, ui.IconUnset)
	}
	if !strings.Contains(opt.Label, "Manage unsets") || !strings.Contains(opt.Label, "(1)") {
		t.Fatalf("manage row label missing name/count: %q", opt.Label)
	}

	s0 := plainState(t, "p", config.Profile{Env: map[string]string{"A": "1"}}, nil, false)
	if got := findOption(t, s0.menuOptions(nil, nil), actionManageUnsets).Label; strings.Contains(got, "(") {
		t.Fatalf("empty list should omit the count suffix: %q", got)
	}
}

func TestMenuOptionsMarksFencedOwnVar(t *testing.T) {
	cfg := config.Config{Profiles: map[string]config.Profile{
		"base": {Env: map[string]string{"SHADOW": "from-base"}},
	}}
	s := plainState(t, "p",
		config.Profile{Extends: config.Extends{"base"},
			Env:   map[string]string{"SHADOW": "mine", "PLAIN": "v"},
			Unset: config.Unsets{"SHADOW"}},
		nil, false)
	opts := s.menuOptions(listedInheritedForState(stageOf(cfg), s), overrideKeySet(stageOf(cfg), s))
	fenced := findOption(t, opts, "SHADOW")
	if !fenced.Dim {
		t.Fatal("fenced var should render as a dimmed row (fence outranks the override mark)")
	}
	if fenced.Icon != "" || strings.Contains(fenced.Label, "· unset") {
		t.Fatalf("fence is conveyed by dimming only, got icon %q / label %q", fenced.Icon, fenced.Label)
	}
	plain := findOption(t, opts, "PLAIN")
	if plain.Dim || plain.Icon != "" {
		t.Fatalf("unfenced own var should render plain, got %+v", plain)
	}
}

func TestMenuOptionsListsFencedInheritedDimmed(t *testing.T) {
	cfg := config.Config{Profiles: map[string]config.Profile{
		"base": {Env: map[string]string{"FROM_BASE": "b", "LIVE": "l"}},
	}}
	s := plainState(t, "a",
		config.Profile{Extends: config.Extends{"base"}, Env: map[string]string{"OWN": "x"},
			Unset: config.Unsets{"FROM_BASE"}},
		nil, false)
	listed := listedInheritedForState(stageOf(cfg), s)
	if len(listed) != 2 {
		t.Fatalf("fenced inherited key must stay listed for display, got %+v", listed)
	}
	opts := s.menuOptions(listed, nil)
	fenced := findOption(t, opts, "inherited:FROM_BASE")
	if !fenced.Dim || fenced.Icon != ui.IconInherited {
		t.Fatalf("listed fenced inherited = %+v, want Dim with the inherited icon", fenced)
	}
	live := findOption(t, opts, "inherited:LIVE")
	if live.Dim {
		t.Fatal("an unfenced inherited key must not be dimmed")
	}
}

// workingCopyOver stands under up as the global layer and edits name's copy in
// the local layer above it.
func workingCopyOver(under config.Config) stage {
	return stage{view: config.StackView{Stack: resolve.Stack{{Kind: resolve.Global, Doc: under.Model()}}}, target: resolve.Local}
}

// TestListedInheritedHonorsLowerCopyUnset pins how an edit meets an unset in a
// copy below it: copies are read from the top down and the first mention
// decides, so the lower copy's unset hides the parent's key in both the
// resolved and the listed view — lifting it is not the working copy's to do,
// only an own unset is.
func TestListedInheritedHonorsLowerCopyUnset(t *testing.T) {
	under := config.Config{Profiles: map[string]config.Profile{
		"a":    {Unset: config.Unsets{"FROM_BASE"}},
		"base": {Env: map[string]string{"FROM_BASE": "b", "LIVE": "l"}},
	}}
	s := plainState(t, "a", config.Profile{Extends: config.Extends{"base"}, Env: map[string]string{"OWN": "x"}}, nil, false)
	if listed := listedInheritedForState(workingCopyOver(under), s); len(listed) != 1 || listed[0].Key != "LIVE" {
		t.Fatalf("listed view = %+v, want only LIVE", listed)
	}
	if got := inheritedForState(workingCopyOver(under), s); len(got) != 1 || got[0].Key != "LIVE" {
		t.Fatalf("resolved view = %+v, want only LIVE", got)
	}
}

// TestOverrideKeySetSurvivesLowerCopyUnset pins that an unset says nothing
// about who contributes a key: an own key the parent provides still counts as
// an override while a copy below unsets it, and so does one a copy below sets.
func TestOverrideKeySetSurvivesLowerCopyUnset(t *testing.T) {
	under := config.Config{Profiles: map[string]config.Profile{
		"a":    {Env: map[string]string{"LOWER": "g"}, Unset: config.Unsets{"SHADOW"}},
		"base": {Env: map[string]string{"SHADOW": "from-base"}},
	}}
	s := plainState(t, "a", config.Profile{Extends: config.Extends{"base"}, Env: map[string]string{"SHADOW": "mine", "LOWER": "l", "MINE": "m"}}, nil, false)
	got := overrideKeySet(workingCopyOver(under), s)
	if !got["SHADOW"] || !got["LOWER"] || got["MINE"] {
		t.Fatalf("overrides = %v, want SHADOW and LOWER only", got)
	}
}

func TestInheritedForStateExcludesDeclaredUnset(t *testing.T) {
	cfg := config.Config{Profiles: map[string]config.Profile{
		"base": {Env: map[string]string{"FROM_BASE": "b"}},
	}}
	s := plainState(t, "a",
		config.Profile{Extends: config.Extends{"base"}, Env: map[string]string{"OWN": "x"},
			Unset: config.Unsets{"FROM_BASE"}},
		nil, false)
	if got := inheritedForState(stageOf(cfg), s); len(got) != 0 {
		t.Fatalf("declared-unset inherited key still resolved: %+v", got)
	}
	s.setUnset(nil)
	if got := inheritedForState(stageOf(cfg), s); len(got) != 1 || got[0].Key != "FROM_BASE" {
		t.Fatalf("lifting the fence should re-expose inherited key, got %+v", got)
	}
}

func TestManageUnsetOptionsGroupsOrderAndDedupe(t *testing.T) {
	inherited := []ui.EnvEntry{{Key: "API_KEY", Value: "k"}, {Key: "CACHE_TTL", Value: "c"}}
	s := plainState(t, "p",
		config.Profile{Env: map[string]string{"RETRIES": "5", "OWN": "x"},
			Unset: config.Unsets{"CACHE_TTL", "ZZZ"}},
		nil, false)
	var vals []string
	for _, o := range manageUnsetOptions(s, inherited) {
		if o.Separator {
			continue
		}
		vals = append(vals, o.Value)
	}
	want := []string{"CACHE_TTL", "ZZZ", "OWN", "RETRIES", "API_KEY", actionCancel}
	if len(vals) != len(want) {
		t.Fatalf("option values = %v, want %v", vals, want)
	}
	for i := range want {
		if vals[i] != want[i] {
			t.Fatalf("option values[%d] = %q, want %q (full: %v)", i, vals[i], want[i], vals)
		}
	}
	declared := findOption(t, manageUnsetOptions(s, inherited), "CACHE_TTL")
	if declared.Icon != ui.IconUnset || !strings.Contains(declared.Label, "(declared here)") {
		t.Fatalf("declared option should carry ⊘ + hint, got %q / %q", declared.Icon, declared.Label)
	}
	if got := findOption(t, manageUnsetOptions(s, inherited), "RETRIES").Label; !strings.Contains(got, "(own)") {
		t.Fatalf("own candidate label missing (own): %q", got)
	}
	if got := findOption(t, manageUnsetOptions(s, inherited), "API_KEY").Label; !strings.Contains(got, "(inherited)") {
		t.Fatalf("inherited candidate label missing (inherited): %q", got)
	}
}

func TestPlanUnsetsSurvivorsAppendConflicts(t *testing.T) {
	own := map[string]bool{"B": true}
	next, conflicts := planUnsets(config.Unsets{"X"}, []string{"B", "X", "NEW"}, func(k string) bool { return own[k] })
	if !slices.Equal(next, config.Unsets{"X", "B", "NEW"}) {
		t.Fatalf("next = %v, want [X B NEW] (survivors keep order, adds append)", next)
	}
	if len(conflicts) != 1 || conflicts[0] != "B" {
		t.Fatalf("same-layer conflicts = %v, want [B]", conflicts)
	}
	// Re-planning the same set is stable with no fresh conflicts.
	next2, conflicts2 := planUnsets(next, []string{"B", "X", "NEW"}, func(k string) bool { return own[k] })
	if conflicts2 != nil || !slices.Equal(next2, config.Unsets{"X", "B", "NEW"}) {
		t.Fatalf("re-plan changed the list or reported conflicts: %v / %v", conflicts2, next2)
	}
}

func TestPlanUnsetsCollapsesDuplicatePicks(t *testing.T) {
	next, _ := planUnsets(nil, []string{"A", "A", "B", "A"}, func(string) bool { return false })
	if !slices.Equal(next, config.Unsets{"A", "B"}) {
		t.Fatalf("next = %v, want [A B]", next)
	}
}

func TestDropUnsetKeyStripsOnlyTarget(t *testing.T) {
	got := dropUnsetKey(config.Unsets{"A", "B", "C"}, "B")
	if !slices.Equal(got, config.Unsets{"A", "C"}) {
		t.Fatalf("drop = %v, want [A C]", got)
	}
	if kept := dropUnsetKey(config.Unsets{"A"}, "ZZZ"); !slices.Equal(kept, config.Unsets{"A"}) {
		t.Fatalf("missing key should be a no-op, got %v", kept)
	}
	if len(dropUnsetKey(nil, "A")) != 0 {
		t.Fatal("empty input should stay empty")
	}
}

func TestEditStateDirtyIgnoresUnsetReorder(t *testing.T) {
	s := plainState(t, "p",
		config.Profile{Env: map[string]string{"A": "1"}, Unset: config.Unsets{"FA", "FB"}}, nil, false)
	s.setUnset(config.Unsets{"FB", "FA"})
	if s.dirty() {
		t.Fatal("semantically inert unset reorder flagged as unsaved changes")
	}
	s.setUnset(config.Unsets{"FB"})
	if !s.dirty() {
		t.Fatal("a dropped fence was not detected through the reorder path")
	}
}

func TestCommitEditRoundTripsUnset(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := config.UpsertProfile(path, "p",
		config.Profile{Env: map[string]string{"A": "1"}, Comments: map[string]string{"A": "hint"},
			Unset: config.Unsets{"F1", "F2"}},
		false, false); err != nil {
		t.Fatal(err)
	}
	prof, isDefault, _, err := config.ReadProfile(path, "p")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Profiles: map[string]config.Profile{"p": prof}}
	s := plainState(t, "p", prof, prof.Comments, isDefault)
	s.upsert(ui.EnvEntry{Key: "A", Value: "1-new"})
	if _, err := commitEdit(testWS(path), stageOf(cfg), s, false, nil); err != nil {
		t.Fatalf("commitEdit: %v", err)
	}
	gotProf, _, _, err := config.ReadProfile(path, "p")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(gotProf.Unset, config.Unsets{"F1", "F2"}) {
		t.Fatalf("unset not round-tripped through edit: %v", gotProf.Unset)
	}
}

// TestInheritedEntriesExcludesOwnKeys pins the read-only backdrop: keys the
// profile defines itself never show up as inherited rows. Membership goes
// through envname.Has so Windows case folding matches resolution.
func TestInheritedEntriesSortedByKey(t *testing.T) {
	out := inheritedEntries(
		map[string]string{"ZED": "1", "ALPHA": "2", "MID": "3"},
		nil,
		map[string]string{"MID": "own"},
	)
	if len(out) != 2 || out[0].Key != "ALPHA" || out[1].Key != "ZED" {
		t.Fatalf("got %v, want ALPHA then ZED", out)
	}
}

func TestInheritedEntriesExcludesOwnKeys(t *testing.T) {
	resolved := map[string]string{"A": "1", "B": "2", "C": "3"}
	own := map[string]string{"B": "over"}

	got := inheritedEntries(resolved, nil, own)

	keys := make([]string, 0, len(got))
	for _, e := range got {
		keys = append(keys, e.Key)
	}
	if !slices.Equal(keys, []string{"A", "C"}) {
		t.Errorf("inheritedEntries keys = %v, want [A C]", keys)
	}
}

// TestEditMarkMapAuthoritative pins the map handed to the writer: non-nil even
// when no entry is marked — nil would mean "no information" and hand the
// decision back to the file — and keyed by runtime name, never by the marked
// spelling.
func TestEditMarkMapAuthoritative(t *testing.T) {
	s := plainState(t, "p", config.Profile{
		Env:    map[string]string{"A": "1", "B": "2"},
		Marked: map[string]bool{"B": true},
	}, nil, false)
	m := s.markMap()
	if m == nil {
		t.Fatal("a profile with a mark must still hand the writer a non-nil map")
	}
	if !m["B"] || m["A"] || len(m) != 1 {
		t.Fatalf("markMap = %#v, want exactly the runtime name B", m)
	}
	if _, has := m["~B"]; has {
		t.Fatalf("markMap is keyed by the marked spelling: %#v", m)
	}
	empty := plainState(t, "p", config.Profile{Env: map[string]string{"A": "1"}}, nil, false).markMap()
	if empty == nil || len(empty) != 0 {
		t.Fatalf("unmarked working copy = %#v, want a non-nil empty map", empty)
	}
}

// TestEditStateMarksSurviveCommit pins the carry end to end: a mark spelled on a
// key in the file reaches the working copy and comes back out of a commit that
// rewrites the whole env mapping.
func TestEditStateMarksSurviveCommit(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := config.UpsertProfile(path, "p", config.Profile{
		Env:    map[string]string{"K": "v", "PLAIN": "x"},
		Marked: map[string]bool{"K": true},
	}, false, false); err != nil {
		t.Fatal(err)
	}
	prof, isDefault, ok, err := config.ReadProfile(path, "p")
	if err != nil || !ok {
		t.Fatalf("ReadProfile: ok=%v err=%v", ok, err)
	}
	s := plainState(t, "p", prof, prof.Comments, isDefault)
	if !s.entries()[0].Secret {
		t.Fatalf("mark lost on load: %+v", s.entries())
	}
	if s.entries()[1].Secret {
		t.Fatalf("unmarked key read as marked: %+v", s.entries())
	}
	if _, err := commitEdit(testWS(path), stageOf(config.Config{Profiles: map[string]config.Profile{"p": prof}}), s, false, nil); err != nil {
		t.Fatalf("commitEdit: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "~K") {
		t.Fatalf("the secret mark did not survive the commit:\n%s", raw)
	}
	got, _, _, err := config.ReadProfile(path, "p")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Marked["K"] || got.Marked["PLAIN"] {
		t.Fatalf("marks after commit = %#v", got.Marked)
	}
}

// TestEditOverrideInheritsMark pins the seed half of the transaction: overriding
// an inherited marked key starts from its value and its mark, and the commit
// writes the override with that mark so the child does not silently declassify
// the variable.
func TestEditOverrideInheritsMark(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := config.UpsertProfile(path, "base", config.Profile{
		Env:    map[string]string{"GH_TOKEN": "from-base"},
		Marked: map[string]bool{"GH_TOKEN": true},
	}, false, false); err != nil {
		t.Fatal(err)
	}
	if err := config.UpsertProfile(path, "work", config.Profile{
		Extends: config.Extends{"base"}, Env: map[string]string{"OWN": "1"},
	}, false, false); err != nil {
		t.Fatal(err)
	}
	base, _, _, err := config.ReadProfile(path, "base")
	if err != nil {
		t.Fatal(err)
	}
	prof, isDefault, _, err := config.ReadProfile(path, "work")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Profiles: map[string]config.Profile{"base": base, "work": prof}}
	s := plainState(t, "work", prof, prof.Comments, isDefault)
	seed := overrideSeed(inheritedForState(stageOf(cfg), s), nil, "GH_TOKEN")
	if !seed.Secret || seed.Value != "from-base" {
		t.Fatalf("override seed = %+v, want the inherited value and its mark", seed)
	}

	s.upsert(seed)
	if _, err := commitEdit(testWS(path), stageOf(cfg), s, false, nil); err != nil {
		t.Fatalf("commitEdit: %v", err)
	}
	got, _, _, err := config.ReadProfile(path, "work")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Marked["GH_TOKEN"] {
		t.Fatalf("override written without its inherited mark: env=%#v marks=%#v", got.Env, got.Marked)
	}
}

// TestEditOverrideResealsInheritedCiphertext pins the write half of the
// inherited-ciphertext transaction end to end: a profile whose own values are all
// plaintext still gets a key when a typed value replaces an inherited sealed row,
// so the override lands in the user's layer sealed and readable with the local
// key. Deciding the key from the profile's own env alone starves exactly this
// archetype and refuses the save with "no key is available" while a key sits
// right there.
func TestEditOverrideResealsInheritedCiphertext(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ENVER_KEY", "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	keyPath := filepath.Join(dir, "key")
	if err := store.GenerateKey(keyPath, true); err != nil {
		t.Fatal(err)
	}
	key, _, err := store.LoadKey(keyPath)
	if err != nil {
		t.Fatal(err)
	}

	rs := store.DefaultRemotes()
	if err := os.MkdirAll(rs.Root(), 0o700); err != nil {
		t.Fatal(err)
	}
	remoteBody := "profiles:\n  base:\n    env:\n      REMOTE_DATA: \"" + sealedValue(t, "REMOTE_DATA", "author-secret") + "\"\n"
	if err := os.WriteFile(rs.ContentPath("llm"), []byte(remoteBody), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteRemoteState(rs, "llm", config.RemoteState{URL: "https://example.com/llm.yaml", SHA256: config.RemoteChecksum([]byte(remoteBody))}); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(dir, "config.yaml")
	body := "remotes:\n  llm:\n    url: https://example.com/llm.yaml\nprofiles:\n  llm/local:\n    extends: [llm/base]\n    env:\n      OWN: x\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	prof, isDefault, ok, err := config.ReadProfile(path, "llm/local")
	if err != nil || !ok {
		t.Fatalf("ReadProfile: ok=%v err=%v", ok, err)
	}

	ws := workspace.Describe(workspace.Flags{ConfigPath: path, Global: true, NoLocal: true, KeyPath: keyPath})
	view, err := app.LoadStack(ws.Opts)
	if err != nil {
		t.Fatal(err)
	}
	st := stageFor(ws, view)
	pr, err := view.Resolve([]string{"llm/local"})
	if err != nil {
		t.Fatalf("resolve the user profile: %v", err)
	}
	if src := pr.Sources["REMOTE_DATA"]; !config.IsRemoteLayer(src.Layer) {
		t.Fatalf("fixture premise broken: REMOTE_DATA layer = %q, want a remote layer", src.Layer)
	}

	s := plainState(t, "llm/local", prof, prof.Comments, isDefault)
	onDemand := newEditCrypter(ws, path)
	if c, cerr := onDemand.own(prof); c != nil || cerr != nil {
		t.Fatalf("fixture premise broken: the profile's own env holds no sealed value, got (%v, %v)", c, cerr)
	}
	inherited := listedInheritedForState(st, s)
	var row ui.EnvEntry
	for _, e := range inherited {
		if e.Key == "REMOTE_DATA" {
			row = e
		}
	}
	if !row.Encrypted || !crypto.IsEncrypted(row.Value) {
		t.Fatalf("fixture premise broken: the inherited row must arrive sealed, got %+v", row)
	}

	edited := overrideSeed(inherited, nil, "REMOTE_DATA")
	edited.Value = "mine" // the user types a replacement over the sealed row
	s.upsert(edited)
	if keys := s.plaintextSecrets(); !slices.Equal(keys, []string{"REMOTE_DATA"}) {
		t.Fatalf("fixture premise broken: the typed value is what has to be sealed, got %q", keys)
	}

	crypter, err := onDemand.sealing(s.plaintextSecrets())
	if err != nil {
		t.Fatalf("resolving the sealing key: %v", err)
	}
	if crypter == nil {
		t.Fatal("a typed value over an inherited sealed row must get a key to seal it")
	}
	if _, err := commitEdit(ws, st, s, false, crypter); err != nil {
		t.Fatalf("commitEdit: %v", err)
	}

	got, _, _, err := config.ReadProfile(path, "llm/local")
	if err != nil {
		t.Fatal(err)
	}
	written := got.Env["REMOTE_DATA"]
	if !crypto.IsEncrypted(written) {
		t.Fatalf("the override landed in the clear: %q", written)
	}
	plain, err := crypto.DecryptValue(written, "REMOTE_DATA", key)
	if err != nil {
		t.Fatalf("the override must be readable with the local key: %v", err)
	}
	if plain != "mine" {
		t.Fatalf("decrypted override = %q, want mine", plain)
	}
	if got.Env["OWN"] != "x" {
		t.Fatalf("the commit dropped an untouched value: env=%#v", got.Env)
	}
}

// TestEditAddKeepsInheritedMark pins the Add row's half of the carry: adding a
// key that shadows a marked inherited variable with a freshly typed value must
// not declassify it, since the working copy's authoritative mark map leaves the
// writer no fallback to the ancestor.
func TestEditAddKeepsInheritedMark(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := config.UpsertProfile(path, "base", config.Profile{
		Env:    map[string]string{"GH_TOKEN": "from-base"},
		Marked: map[string]bool{"GH_TOKEN": true},
	}, false, false); err != nil {
		t.Fatal(err)
	}
	if err := config.UpsertProfile(path, "work", config.Profile{
		Extends: config.Extends{"base"}, Env: map[string]string{"OWN": "1"},
	}, false, false); err != nil {
		t.Fatal(err)
	}
	base, _, _, err := config.ReadProfile(path, "base")
	if err != nil {
		t.Fatal(err)
	}
	prof, isDefault, _, err := config.ReadProfile(path, "work")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Profiles: map[string]config.Profile{"base": base, "work": prof}}
	s := plainState(t, "work", prof, prof.Comments, isDefault)

	s.addEntry(ui.EnvEntry{Key: "GH_TOKEN", Value: "typed"}, listedInheritedForState(stageOf(cfg), s))
	if _, err := commitEdit(testWS(path), stageOf(cfg), s, false, nil); err != nil {
		t.Fatalf("commitEdit: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(raw), "~GH_TOKEN"); got != 2 {
		t.Fatalf("the added override was written unmarked (%d marked entries):\n%s", got, raw)
	}
	got, _, _, err := config.ReadProfile(path, "work")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Marked["GH_TOKEN"] {
		t.Fatalf("added key lost the inherited mark: env=%#v marks=%#v", got.Env, got.Marked)
	}
	if got.Env["GH_TOKEN"] != "typed" {
		t.Fatalf("added value did not land: %#v", got.Env)
	}
}

// TestEditAddKeepsOwnMark pins the other door an Add can declassify through:
// collecting a name the working copy already defines marked replaces that entry,
// so the own entry's mark — the closer authority — must ride into the collected
// one. The inherited set is nil here on purpose: nothing outside the copy can
// supply the answer.
func TestEditAddKeepsOwnMark(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := config.UpsertProfile(path, "p", config.Profile{
		Env:    map[string]string{"K": "old", "OTHER": "1"},
		Marked: map[string]bool{"K": true},
	}, false, false); err != nil {
		t.Fatal(err)
	}
	prof, isDefault, _, err := config.ReadProfile(path, "p")
	if err != nil {
		t.Fatal(err)
	}
	s := plainState(t, "p", prof, prof.Comments, isDefault)
	if cur, ok := s.find("K"); !ok || !cur.Secret {
		t.Fatalf("setup: own entry should load marked: %+v", s.entries())
	}

	s.addEntry(ui.EnvEntry{Key: "K", Value: "typed"}, nil)
	if _, err := commitEdit(testWS(path), stageOf(config.Config{Profiles: map[string]config.Profile{"p": prof}}), s, false, nil); err != nil {
		t.Fatalf("commitEdit: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "~K") {
		t.Fatalf("re-adding an own marked key wrote it unmarked:\n%s", raw)
	}
	got, _, _, err := config.ReadProfile(path, "p")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Marked["K"] {
		t.Fatalf("own mark lost on re-add: env=%#v marks=%#v", got.Env, got.Marked)
	}
	if got.Env["K"] != "typed" {
		t.Fatalf("the typed value did not land: %#v", got.Env)
	}
	if got.Env["OTHER"] != "1" {
		t.Fatalf("an unrelated key did not survive: %#v", got.Env)
	}
}

// TestEditDeleteMatchesMarkedKey pins that entries hold the runtime name, so a
// deletion matches a key the file spells with a mark and takes the mark with it.
func TestEditDeleteMatchesMarkedKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := config.UpsertProfile(path, "p", config.Profile{
		Env:    map[string]string{"GH_TOKEN": "secret", "KEEP": "1"},
		Marked: map[string]bool{"GH_TOKEN": true},
	}, false, false); err != nil {
		t.Fatal(err)
	}
	prof, isDefault, _, err := config.ReadProfile(path, "p")
	if err != nil {
		t.Fatal(err)
	}
	s := plainState(t, "p", prof, prof.Comments, isDefault)
	entry, ok := s.find("GH_TOKEN")
	if !ok || !entry.Secret {
		t.Fatalf("the runtime name does not carry the mark: %+v", s.entries())
	}

	s.deleteKey("GH_TOKEN")
	if _, err := commitEdit(testWS(path), stageOf(config.Config{Profiles: map[string]config.Profile{"p": prof}}), s, false, nil); err != nil {
		t.Fatalf("commitEdit: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "GH_TOKEN") {
		t.Fatalf("deleted marked key survived, marked or not:\n%s", raw)
	}
	got, _, _, err := config.ReadProfile(path, "p")
	if err != nil {
		t.Fatal(err)
	}
	if _, has := got.Env["GH_TOKEN"]; has {
		t.Fatalf("deleted key still resolves: %#v", got.Env)
	}
	if got.Env["KEEP"] != "1" {
		t.Fatalf("the surviving key did not make it through the commit: %#v", got.Env)
	}
}

// TestEditFoldsKeyCaseOnWindows pins the working copy to the loader's key
// semantics: on Windows a case variant is the same variable, so editing PATH
// over an entry spelled Path rewrites that entry — and the commit writes one
// env entry per variable, not two spellings the decoder refuses.
func TestEditFoldsKeyCaseOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("env names are case-sensitive elsewhere")
	}
	t.Run("write", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "config.yaml")
		if err := os.WriteFile(path, []byte("profiles:\n  p:\n    env:\n      Path: old\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		prof, isDefault, ok, err := config.ReadProfile(path, "p")
		if err != nil || !ok {
			t.Fatalf("ReadProfile: ok=%v err=%v", ok, err)
		}
		s := plainState(t, "p", prof, prof.Comments, isDefault)
		s.upsert(ui.EnvEntry{Key: "PATH", Value: "new"})
		if len(s.entries()) != 1 {
			t.Fatalf("working copy holds %d entries, want one: %+v", len(s.entries()), s.entries())
		}
		if _, err := commitEdit(testWS(path), stageOf(config.Config{Profiles: map[string]config.Profile{"p": prof}}), s, false, nil); err != nil {
			t.Fatalf("commitEdit: %v", err)
		}
		got, _, _, err := config.ReadProfile(path, "p")
		if err != nil {
			t.Fatalf("re-read after commit: %v", err)
		}
		if len(got.Env) != 1 || got.Env["PATH"] != "new" {
			t.Fatalf("env after commit = %#v, want exactly {PATH: new}", got.Env)
		}
	})

	t.Run("delete", func(t *testing.T) {
		s := plainState(t, "p", config.Profile{Env: map[string]string{"Path": "old"}}, nil, false)
		if _, ok := s.find("PATH"); !ok {
			t.Fatalf("find misses the case variant: %+v", s.entries())
		}
		s.deleteKey("PATH")
		if len(s.entries()) != 0 {
			t.Fatalf("deleting the case variant left %+v behind", s.entries())
		}
	})
}

// TestMenuErrorAction pins how a failed menu Select is classified: real
// errors propagate (exit stays loud), cancels — including wrapped
// ErrCanceled — only ask before discarding pending edits, and a clean cancel
// with nothing pending just exits.
func TestMenuErrorAction(t *testing.T) {
	boom := errors.New("tea exploded")
	if got, ask := menuErrorAction(boom, true); !errors.Is(got, boom) || ask {
		t.Errorf("real error must propagate, got (%v, ask=%v)", got, ask)
	}

	wrapped := fmt.Errorf("menu: %w", ui.ErrCanceled)
	if got, ask := menuErrorAction(wrapped, false); got != nil || ask {
		t.Errorf("clean wrapped cancel must exit nil, got (%v, ask=%v)", got, ask)
	}
	if got, ask := menuErrorAction(wrapped, true); got != nil || !ask {
		t.Errorf("wrapped cancel with pending edits must ask, got (%v, ask=%v)", got, ask)
	}

	if got, ask := menuErrorAction(ui.ErrCanceled, true); got != nil || !ask {
		t.Errorf("bare cancel with pending edits must ask, got (%v, ask=%v)", got, ask)
	}
}

// TestSecretsActionTogglesMarks pins the staging contract: a confirmed Secrets
// selection is the authoritative mark set for own entries, and the Encrypt-now
// row schedules the encrypt step without itself counting as an unsaved change.
func TestSecretsActionTogglesMarks(t *testing.T) {
	s := plainState(t, "p", config.Profile{Env: map[string]string{"A": "1", "B": "2"}}, nil, false)
	applySecretsPick(&s, []string{"A"}, nil, nil)
	if !s.entries()[0].Secret || s.entries()[1].Secret {
		t.Fatalf("selection [A] staged %+v, want A marked and B clear", s.entries())
	}
	if s.encryptNow {
		t.Fatal("a mark-only selection must not schedule encryption")
	}

	applySecretsPick(&s, []string{"B", actionEncryptNow}, nil, nil)
	if s.entries()[0].Secret || !s.entries()[1].Secret {
		t.Fatalf("selection [B] staged %+v, want B marked and A clear", s.entries())
	}
	if !s.encryptNow {
		t.Fatal("the Encrypt-now row must schedule the encrypt step")
	}

	scheduled := plainState(t, "p", config.Profile{
		Env:    map[string]string{"A": "1"},
		Marked: map[string]bool{"A": true},
	}, nil, false)
	applySecretsPick(&scheduled, append(secretsChecked(scheduled), actionEncryptNow), nil, nil)
	if !scheduled.encryptNow {
		t.Fatal("the Encrypt-now row did not set the flag")
	}
	if scheduled.dirty() {
		t.Fatal("scheduling encryption changes no entry and must not read as unsaved changes")
	}
}

// TestSecretsMenuListsInheritedKeys pins the picker's shape and its inherited
// half: own entries in working order, then the inherited keys the copy does not
// own, sorted, then the Encrypt-now row. A picked inherited key materializes as
// an own marked entry carrying the value and comment the picker showed.
func TestSecretsMenuListsInheritedKeys(t *testing.T) {
	s := plainState(t, "p", config.Profile{
		Env:    map[string]string{"OWN": "x", "K": "hunter2hunter2"},
		Marked: map[string]bool{"K": true},
		Unset:  config.Unsets{"OWN", "REGION"},
	}, nil, false)
	inherited := []ui.EnvEntry{
		{Key: "ZZZ", Value: "z"},
		{Key: "GH_TOKEN", Value: "from-base", Secret: true},
		{Key: "REGION", Value: "eu-west-1"},
		{Key: "OWN", Value: "shadowed"},
	}
	opts := secretsOptions(s, inherited)

	var values []string
	for _, o := range opts {
		if o.Separator || o.Action {
			continue
		}
		values = append(values, o.Value)
	}
	want := []string{"K", "OWN", "GH_TOKEN", "REGION", "ZZZ", actionEncryptNow}
	if !slices.Equal(values, want) {
		t.Fatalf("picker values = %v, want %v", values, want)
	}

	marked := findOption(t, opts, "K")
	if marked.Icon != ui.IconSecret {
		t.Fatalf("a marked key must carry the secret glyph: %+v", marked)
	}
	if strings.Contains(marked.Label, "hunter2hunter2") {
		t.Fatalf("the picker leaked a marked value: %q", marked.Label)
	}
	if got := findOption(t, opts, "REGION"); !strings.Contains(got.Label, "eu-west-1") {
		t.Fatalf("a non-sensitive value must stay readable: %q", got.Label)
	}
	if got := findOption(t, opts, "GH_TOKEN"); strings.Contains(got.Label, "from-base") {
		t.Fatalf("the picker must mask what the menu listing masks: %q", got.Label)
	}
	for _, fenced := range []string{"OWN", "REGION"} {
		if got := findOption(t, opts, fenced); !got.Dim {
			t.Fatalf("a fenced key must read as dimmed, like the menu shows it: %+v", got)
		}
	}
	if got := findOption(t, opts, "K"); got.Dim {
		t.Fatalf("an unfenced key must not dim: %+v", got)
	}

	seed := secretsChecked(s)
	if !slices.Contains(seed, "K") {
		t.Fatalf("the picker must open with the current marks checked: %v", seed)
	}
	if _, owned := s.find("GH_TOKEN"); owned {
		t.Fatal("setup: GH_TOKEN must be inherited, not owned")
	}

	applySecretsPick(&s, append(seed, "GH_TOKEN"), inherited, map[string]string{"GH_TOKEN": "base token"})
	entry, ok := s.find("GH_TOKEN")
	if !ok || !entry.Secret || entry.Value != "from-base" || entry.Comment != "base token" {
		t.Fatalf("inherited pick = %+v, want an own marked entry seeded from the inherited row", entry)
	}
	if !s.markMap()["K"] {
		t.Fatalf("the picker's inherited half must not clear own marks: %#v", s.markMap())
	}
}

// TestApplySecretsPickSkipsDegradedRow pins the Secrets menu against the note:
// a picked inherited row whose value is a degraded note must stage nothing, while
// a healthy sibling in the same selection still materializes. Staging the note
// would write display text into the file as the variable's value.
func TestApplySecretsPickSkipsDegradedRow(t *testing.T) {
	s := plainState(t, "p", config.Profile{Env: map[string]string{"OWN": "x"}}, nil, false)
	inherited := []ui.EnvEntry{
		{Key: "REMOTE_SECRET", Value: DegradedValue("wrong key (remote)"), Secret: true},
		{Key: "GH_TOKEN", Value: "from-base", Secret: true},
	}
	applySecretsPick(&s, []string{"REMOTE_SECRET", "GH_TOKEN"}, inherited, nil)

	if _, ok := s.find("REMOTE_SECRET"); ok {
		t.Fatalf("a degraded inherited row must not become an own entry: %+v", s.entries())
	}
	for _, e := range s.entries() {
		if IsDegradedValue(e.Value) {
			t.Fatalf("the note was staged as a value: %+v", s.entries())
		}
	}
	entry, ok := s.find("GH_TOKEN")
	if !ok || !entry.Secret || entry.Value != "from-base" {
		t.Fatalf("a healthy inherited pick must still stage: %+v", s.entries())
	}
}

// TestSecretsEncryptRunsAfterCommit pins the order of the two writes: the Done
// commit lands the mark in the file, and the encrypt step that follows finds the
// marked plaintext there and seals it under the file's own key.
func TestSecretsEncryptRunsAfterCommit(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ENVER_KEY", "")
	keyPath := filepath.Join(dir, "key")
	if err := store.GenerateKey(keyPath, true); err != nil {
		t.Fatal(err)
	}
	ws := workspace.Describe(workspace.Flags{KeyPath: keyPath})

	path := filepath.Join(dir, "config.yaml")
	if err := config.UpsertProfile(path, "p", config.Profile{
		Env: map[string]string{"TOKEN": "plain-value", "OTHER": "visible"},
	}, false, false); err != nil {
		t.Fatal(err)
	}
	prof, isDefault, ok, err := config.ReadProfile(path, "p")
	if err != nil || !ok {
		t.Fatalf("ReadProfile: ok=%v err=%v", ok, err)
	}
	s := plainState(t, "p", prof, prof.Comments, isDefault)
	applySecretsPick(&s, []string{"TOKEN", actionEncryptNow}, nil, nil)
	if _, err := commitEdit(testWS(path), stageOf(config.Config{Profiles: map[string]config.Profile{"p": prof}}), s, false, nil); err != nil {
		t.Fatalf("commitEdit: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "~TOKEN") {
		t.Fatalf("the staged mark did not reach the file:\n%s", raw)
	}

	if err := EncryptMarked(ws, path, "p"); err != nil {
		t.Fatalf("encrypt step: %v", err)
	}
	got, _, _, err := config.ReadProfile(path, "p")
	if err != nil {
		t.Fatal(err)
	}
	if !crypto.IsEncrypted(got.Env["TOKEN"]) {
		t.Fatalf("the marked value stayed plaintext: %#v", got.Env)
	}
	key, _, err := store.LoadKey(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := crypto.DecryptValue(got.Env["TOKEN"], "TOKEN", key)
	if err != nil || plain != "plain-value" {
		t.Fatalf("round trip = %q, %v; want the committed plaintext", plain, err)
	}
	if crypto.IsEncrypted(got.Env["OTHER"]) || got.Env["OTHER"] != "visible" {
		t.Fatalf("an unmarked value must stay plaintext: %#v", got.Env)
	}
	if !got.Marked["TOKEN"] {
		t.Fatalf("the mark did not survive encryption: %#v", got.Marked)
	}
}

// TestSecretsEncryptWithoutKeyKeepsMarks pins the degraded encrypt step: with no
// key at all the marks stay saved, the file stays plaintext, and the command
// still succeeds — the mark is a hint, so a missing key is not a failure.
func TestSecretsEncryptWithoutKeyKeepsMarks(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ENVER_KEY", "")
	// A fresh user config directory holds no key cache.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	ws := workspace.Describe(workspace.Flags{})
	ws.Opts.Interactive = func() bool { return false }

	path := filepath.Join(dir, "config.yaml")
	if err := config.UpsertProfile(path, "p", config.Profile{
		Env:    map[string]string{"TOKEN": "plain-value"},
		Marked: map[string]bool{"TOKEN": true},
	}, false, false); err != nil {
		t.Fatal(err)
	}

	if err := EncryptMarked(ws, path, "p"); err != nil {
		t.Fatalf("a missing key must not fail the encrypt step: %v", err)
	}
	got, _, _, err := config.ReadProfile(path, "p")
	if err != nil {
		t.Fatal(err)
	}
	if got.Env["TOKEN"] != "plain-value" || !got.Marked["TOKEN"] {
		t.Fatalf("the mark must stay saved with the value plaintext: env=%#v marks=%#v", got.Env, got.Marked)
	}
}

// TestSecretsEncryptCancelledPassphraseKeepsMarks pins that declining the
// passphrase prompt is the same benign situation as having no key: recovery
// needs a salt, so the fixture keeps an encrypted value, and the marked
// plaintext plus its mark must come through untouched with no error.
func TestSecretsEncryptCancelledPassphraseKeepsMarks(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ENVER_KEY", "")
	// A fresh user config directory holds no key cache.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	ws := workspace.Describe(workspace.Flags{})
	ws.Opts.Interactive = func() bool { return true }
	ws.Opts.Prompt = func(string) (string, error) { return "", ui.ErrCanceled }

	path := filepath.Join(dir, "config.yaml")
	sealed := ciphertext(t, "old")
	if err := config.UpsertProfile(path, "p", config.Profile{
		Env:    map[string]string{"TOKEN": "plain-value", "SEALED": sealed},
		Marked: map[string]bool{"TOKEN": true},
	}, false, false); err != nil {
		t.Fatal(err)
	}

	if err := EncryptMarked(ws, path, "p"); err != nil {
		t.Fatalf("a declined passphrase must not fail the encrypt step: %v", err)
	}
	got, _, _, err := config.ReadProfile(path, "p")
	if err != nil {
		t.Fatal(err)
	}
	if got.Env["TOKEN"] != "plain-value" || !got.Marked["TOKEN"] {
		t.Fatalf("the mark must stay saved with the value plaintext: env=%#v marks=%#v", got.Env, got.Marked)
	}
	if got.Env["SEALED"] != sealed {
		t.Fatalf("the existing ciphertext must be left alone: %#v", got.Env)
	}
}

// TestSecretsEncryptWithEnvKeyKeepsMarks pins the saltless-key guard: an
// ENVER_KEY key can decrypt but not encrypt, so the encrypt step notes the
// plaintext rather than calling EncryptFile with a nil salt.
func TestSecretsEncryptWithEnvKeyKeepsMarks(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ENVER_KEY", crypto.EncodeKey(make([]byte, 32)))
	ws := workspace.Describe(workspace.Flags{})

	path := filepath.Join(dir, "config.yaml")
	if err := config.UpsertProfile(path, "p", config.Profile{
		Env:    map[string]string{"TOKEN": "plain-value"},
		Marked: map[string]bool{"TOKEN": true},
	}, false, false); err != nil {
		t.Fatal(err)
	}

	if err := EncryptMarked(ws, path, "p"); err != nil {
		t.Fatalf("an ENVER_KEY run must not fail the encrypt step: %v", err)
	}
	got, _, _, err := config.ReadProfile(path, "p")
	if err != nil {
		t.Fatal(err)
	}
	if got.Env["TOKEN"] != "plain-value" || !got.Marked["TOKEN"] {
		t.Fatalf("the mark must stay saved with the value plaintext: env=%#v marks=%#v", got.Env, got.Marked)
	}
}

// plainState builds the working copy of a profile the way the reader hands it
// over: entries in name order, comments folded in, a value the file stores
// encrypted kept as the ciphertext it is and flagged, and a snapshot of the
// same copy to tell the first change from it.
func plainState(t *testing.T, name string, prof config.Profile, comments map[string]string, isDefault bool) editState {
	t.Helper()
	d := change.Draft{Name: model.ProfileName(name), Unset: slices.Clone(prof.Unset)}
	for _, p := range prof.Extends {
		d.Extends = append(d.Extends, model.ProfileName(p))
	}
	for _, k := range slices.Sorted(maps.Keys(prof.Env)) {
		secret, _ := envname.Get(prof.Marked, k)
		comment, _ := envname.Get(prof.Comments, k)
		if c, ok := comments[k]; ok {
			comment = c
		}
		v := prof.Env[k]
		d.Env.Set(k, change.Var{Value: v, Marked: secret, Comment: comment, Sealed: crypto.IsEncrypted(v)})
	}
	return editState{name: name, draft: d, isDefault: isDefault, orig: cloneDraft(d), origIsDefault: isDefault}
}

// setExtends sets the working copy's parents, the way a confirmed picker does.
func (s *editState) setExtends(extends config.Extends) {
	parents := make([]model.ProfileName, len(extends))
	for i, p := range extends {
		parents[i] = model.ProfileName(p)
	}
	s.draft.Extends = parents
}

// setUnset sets the working copy's fences.
func (s *editState) setUnset(unset config.Unsets) {
	s.draft.Unset = slices.Clone(unset)
}

// stageOf stands cfg up as the global layer of a stack, the layer the working
// copy is written to.
func stageOf(cfg config.Config) stage {
	return stage{view: config.StackView{Stack: resolve.Stack{{Kind: resolve.Global, Doc: cfg.Model()}}}, target: resolve.Global}
}

// captureStdout swaps os.Stdout for a pipe while fn runs and returns what fn
// printed: the notes the screen writes go straight to os.Stdout.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	orig := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = orig }()
	fn()
	if err := w.Close(); err != nil {
		t.Fatalf("close pipe: %v", err)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read pipe: %v", err)
	}
	return string(out)
}

// testWS is the workspace a commit writes through: the global file at path,
// with nothing read from the working directory.
func testWS(path string) *workspace.Workspace {
	return workspace.Describe(workspace.Flags{ConfigPath: path, Global: true, NoLocal: true})
}

// ciphertext encrypts value under a throwaway key so a fixture can carry an
// encrypted value no test key can read.
func ciphertext(t *testing.T, value string) string {
	t.Helper()
	salt := []byte("0123456789abcdef")
	key, err := crypto.DeriveKey("hunter2", salt, crypto.CurrentParams)
	if err != nil {
		t.Fatalf("derive: %v", err)
	}
	enc, err := crypto.EncryptValue(value, "K", key, salt, crypto.CurrentParams)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	return enc
}

// testKey and testSalt seal the edit tests' fixtures, so a crypter can be handed
// to the editor without touching the real key ladder.
var (
	testKey  = bytes.Repeat([]byte{0x2a}, 32)
	testSalt = []byte("0123456789abcdef")
)

func testCrypter() *valueCrypter {
	return &valueCrypter{Key: testKey, Salt: testSalt, Params: crypto.CurrentParams}
}

func sealedValue(t *testing.T, name, value string) string {
	t.Helper()
	enc, err := crypto.EncryptValue(value, name, testKey, testSalt, crypto.CurrentParams)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	return enc
}

// TestEditDecryptsForDisplay pins the load half: an encrypted value reaches the
// editor as the ciphertext the file holds, carrying the flag that says so, and a
// plain sibling comes through untouched. The plaintext is derived for the card
// only, under the key the session resolved; the copy itself stays clean — an
// unchanged profile may never read as unsaved.
func TestEditDecryptsForDisplay(t *testing.T) {
	sealed := sealedValue(t, "TOKEN", "plain-value")
	prof := config.Profile{Env: map[string]string{"TOKEN": sealed, "PLAIN": "visible"}}
	s := plainState(t, "p", prof, nil, false)
	if s.dirty() {
		t.Fatal("a freshly loaded encrypted profile must read as clean")
	}
	token, ok := s.find("TOKEN")
	if !ok || !token.Encrypted || token.Value != sealed {
		t.Fatalf("encrypted entry = %+v, want the ciphertext kept and flagged", token)
	}
	card, err := cardEntry(token, testCrypter())
	if err != nil {
		t.Fatalf("cardEntry: %v", err)
	}
	if !card.Encrypted || card.Value != "plain-value" {
		t.Fatalf("card entry = %+v, want the plaintext flagged Encrypted", card)
	}
	plain, _ := s.find("PLAIN")
	if plain.Encrypted || plain.Value != "visible" {
		t.Fatalf("plain entry = %+v, want it untouched and not Encrypted", plain)
	}
	if s.dirty() {
		t.Fatal("a freshly loaded encrypted profile must read as clean")
	}
}

// TestEditSaveReencrypts pins the save half: the plaintext the card showed goes
// back to the file as fresh ciphertext that decrypts to the edited text.
func TestEditSaveReencrypts(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := config.UpsertProfile(path, "p", config.Profile{
		Env: map[string]string{"TOKEN": sealedValue(t, "TOKEN", "old-value"), "OTHER": "1"},
	}, false, false); err != nil {
		t.Fatal(err)
	}
	prof, isDefault, ok, err := config.ReadProfile(path, "p")
	if err != nil || !ok {
		t.Fatalf("ReadProfile: ok=%v err=%v", ok, err)
	}
	c := testCrypter()
	s := plainState(t, "p", prof, prof.Comments, isDefault)
	cur, _ := s.find("TOKEN")
	cur, err = cardEntry(cur, c)
	if err != nil {
		t.Fatalf("cardEntry: %v", err)
	}
	cur.Value = "new-value"
	s.upsert(cur)
	if _, err := commitEdit(testWS(path), stageOf(config.Config{Profiles: map[string]config.Profile{"p": prof}}), s, false, c); err != nil {
		t.Fatalf("commitEdit: %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "new-value") {
		t.Fatalf("the edited plaintext reached the file:\n%s", raw)
	}
	got, _, _, err := config.ReadProfile(path, "p")
	if err != nil {
		t.Fatal(err)
	}
	stored := got.Env["TOKEN"]
	if !crypto.IsEncrypted(stored) {
		t.Fatalf("the saved value is not ciphertext: %q", stored)
	}
	plain, err := crypto.DecryptValue(stored, "TOKEN", testKey)
	if err != nil || plain != "new-value" {
		t.Fatalf("saved ciphertext decrypts to %q (%v), want the edited text", plain, err)
	}
	if got.Env["OTHER"] != "1" {
		t.Fatalf("an unrelated key did not survive: %#v", got.Env)
	}
}

// TestEditSaveWithoutKeyKeepsCiphertext pins the degrade: without a crypter the
// entry keeps the ciphertext it already holds and its flag, its card stays shut,
// and a commit touching another key writes that ciphertext back byte for byte.
func TestEditSaveWithoutKeyKeepsCiphertext(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	sealed := sealedValue(t, "TOKEN", "old-value")
	if err := config.UpsertProfile(path, "p", config.Profile{
		Env: map[string]string{"TOKEN": sealed, "OTHER": "1"},
	}, false, false); err != nil {
		t.Fatal(err)
	}
	prof, isDefault, ok, err := config.ReadProfile(path, "p")
	if err != nil || !ok {
		t.Fatalf("ReadProfile: ok=%v err=%v", ok, err)
	}
	s := plainState(t, "p", prof, prof.Comments, isDefault)
	token, _ := s.find("TOKEN")
	if !token.Encrypted || token.Value != sealed {
		t.Fatalf("entry without a key = %+v, want the ciphertext kept and flagged", token)
	}
	if !editCardBlocked(token, nil) {
		t.Fatal("an encrypted entry with no key must not open its card")
	}
	other, _ := s.find("OTHER")
	other.Value = "2"
	s.upsert(other)
	if _, err := commitEdit(testWS(path), stageOf(config.Config{Profiles: map[string]config.Profile{"p": prof}}), s, false, nil); err != nil {
		t.Fatalf("commitEdit: %v", err)
	}

	got, _, _, err := config.ReadProfile(path, "p")
	if err != nil {
		t.Fatal(err)
	}
	if got.Env["TOKEN"] != sealed {
		t.Fatalf("the ciphertext was rewritten behind the user's back: %q", got.Env["TOKEN"])
	}
	if got.Env["OTHER"] != "2" {
		t.Fatalf("the edited key did not land: %#v", got.Env)
	}
}

// TestEditCannotReencryptWithEnvKey pins the saltless guard: an ENVER_KEY key
// decrypts but cannot seal, so a save that would have to write a decrypted value
// back fails loudly and leaves the file exactly as it was.
func TestEditCannotReencryptWithEnvKey(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ENVER_KEY", crypto.EncodeKey(testKey))
	path := filepath.Join(dir, "config.yaml")
	sealed := sealedValue(t, "TOKEN", "old-value")
	if err := config.UpsertProfile(path, "p", config.Profile{Env: map[string]string{"TOKEN": sealed}}, false, false); err != nil {
		t.Fatal(err)
	}
	prof, isDefault, ok, err := config.ReadProfile(path, "p")
	if err != nil || !ok {
		t.Fatalf("ReadProfile: ok=%v err=%v", ok, err)
	}
	ws := workspace.Describe(workspace.Flags{ConfigPath: path, Global: true, NoLocal: true})
	c, err := crypterFor(ws, path)
	if err != nil {
		t.Fatalf("crypterFor: %v", err)
	}
	if c.Salt != nil {
		t.Fatalf("ENVER_KEY must resolve a saltless crypter, got salt %x", c.Salt)
	}
	s := plainState(t, "p", prof, prof.Comments, isDefault)
	cur, _ := s.find("TOKEN")
	cur.Value = "new-value"
	s.upsert(cur)

	_, err = commitEdit(ws, stageOf(config.Config{Profiles: map[string]config.Profile{"p": prof}}), s, false, c)
	if err == nil || !strings.Contains(err.Error(), "cannot encrypt") {
		t.Fatalf("commit error = %v, want a loud saltless-key refusal", err)
	}
	got, _, _, err := config.ReadProfile(path, "p")
	if err != nil {
		t.Fatal(err)
	}
	if got.Env["TOKEN"] != sealed {
		t.Fatalf("a failed commit must not touch the file: %q", got.Env["TOKEN"])
	}
}

// TestEditCrypterNeedsNoKey pins the prompt discipline: a profile with nothing
// encrypted, and a commit with nothing to seal, never resolve a key, and a
// session that does need one degrades to a nil crypter when the key is absent
// instead of failing.
func TestEditCrypterNeedsNoKey(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ENVER_KEY", "")
	// A fresh user config directory holds no key cache.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	ws := workspace.Describe(workspace.Flags{})
	ws.Opts.Interactive = func() bool { return false }

	path := filepath.Join(dir, "config.yaml")
	if err := config.UpsertProfile(path, "p", config.Profile{
		Env: map[string]string{"PLAIN": "1", "TOKEN": sealedValue(t, "TOKEN", "sealed")},
	}, false, false); err != nil {
		t.Fatal(err)
	}
	prof, _, _, err := config.ReadProfile(path, "p")
	if err != nil {
		t.Fatal(err)
	}

	onDemand := newEditCrypter(ws, path)
	c, err := onDemand.own(config.Profile{Env: map[string]string{"PLAIN": "1"}})
	if c != nil || err != nil {
		t.Fatalf("a profile with no encrypted value = (%v, %v), want no key and no error", c, err)
	}
	c, err = onDemand.sealing(nil)
	if c != nil || err != nil {
		t.Fatalf("a commit with nothing to seal = (%v, %v), want no key and no error", c, err)
	}
	c, err = onDemand.own(prof)
	if c != nil || err != nil {
		t.Fatalf("an absent key must degrade = (%v, %v), want nil, nil", c, err)
	}
}

// TestEditCardBlockedWithoutCrypter pins the one thing that keeps a card shut:
// ciphertext in hand with no key to open it. A sealed flag over a readable value
// — the typed replacement of an inherited sealed row — must leave it open.
func TestEditCardBlockedWithoutCrypter(t *testing.T) {
	encrypted := ui.EnvEntry{Key: "K", Value: sealedValue(t, "K", "hunter2"), Encrypted: true}
	if !editCardBlocked(encrypted, nil) {
		t.Fatal("an encrypted entry without a crypter must not open its card")
	}
	if editCardBlocked(encrypted, testCrypter()) {
		t.Fatal("a resolved crypter must open the card")
	}
	if editCardBlocked(ui.EnvEntry{Key: "K", Value: "v"}, nil) {
		t.Fatal("a plaintext entry needs no key")
	}
	if editCardBlocked(ui.EnvEntry{Key: "K", Value: "typed", Encrypted: true}, nil) {
		t.Fatal("a typed replacement of a sealed row is readable now; its flag only seals it on write")
	}
}

// TestEditCardBlockedDegradedValue pins the other reason a card stays shut: the
// row holds a note, not a value, so a resolved crypter opens nothing — submitting
// the note as text would replace the secret with it.
func TestEditCardBlockedDegradedValue(t *testing.T) {
	degraded := ui.EnvEntry{Key: "K", Value: DegradedValue("wrong key (remote)")}
	if !editCardBlocked(degraded, testCrypter()) {
		t.Fatal("a degraded note must keep the card shut even with a resolved crypter")
	}
	if !editCardBlocked(degraded, nil) {
		t.Fatal("a degraded note must keep the card shut without a crypter too")
	}
}

// TestEditMenuMasksEncryptedPlaintext pins the labels: the working copy holds
// an encrypted value as the ciphertext the file stores, and Encrypted masks it
// in the menu and the Secrets picker alike — neither the ciphertext nor the
// plaintext a card would show reaches a listing.
func TestEditMenuMasksEncryptedPlaintext(t *testing.T) {
	sealed := sealedValue(t, "K", "hunter2hunter2")
	prof := config.Profile{Env: map[string]string{"K": sealed}}
	s := plainState(t, "p", prof, nil, false)
	entry, _ := s.find("K")
	if !entry.Encrypted || entry.Value != sealed {
		t.Fatalf("setup: the entry must hold the ciphertext flagged Encrypted, got %+v", entry)
	}
	labels := map[string]string{
		"menu":    optionLabels(s.menuOptions(nil, nil)),
		"secrets": optionLabels(secretsOptions(s, nil)),
	}
	for name, got := range labels {
		if strings.Contains(got, "hunter2hunter2") || strings.Contains(got, sealed) {
			t.Fatalf("the %s leaked the value: %s", name, got)
		}
	}
}

// TestEditAddKeepsEncryptedFlag pins the Add row's carry: no text field can
// express the encryption state, so re-adding an encrypted key must keep sealing
// the typed value instead of writing it to the file in the clear.
func TestEditAddKeepsEncryptedFlag(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := config.UpsertProfile(path, "p", config.Profile{Env: map[string]string{"K": sealedValue(t, "K", "old")}}, false, false); err != nil {
		t.Fatal(err)
	}
	prof, isDefault, ok, err := config.ReadProfile(path, "p")
	if err != nil || !ok {
		t.Fatalf("ReadProfile: ok=%v err=%v", ok, err)
	}
	s := plainState(t, "p", prof, prof.Comments, isDefault)
	s.addEntry(ui.EnvEntry{Key: "K", Value: "typed"}, nil)
	entry, ok := s.find("K")
	if !ok || !entry.Encrypted || entry.Value != "typed" {
		t.Fatalf("re-added entry = %+v, want the typed value still Encrypted", entry)
	}
	if _, err := commitEdit(testWS(path), stageOf(config.Config{Profiles: map[string]config.Profile{"p": prof}}), s, false, testCrypter()); err != nil {
		t.Fatalf("commitEdit: %v", err)
	}
	got, _, _, err := config.ReadProfile(path, "p")
	if err != nil {
		t.Fatal(err)
	}
	plain, err := crypto.DecryptValue(got.Env["K"], "K", testKey)
	if err != nil || plain != "typed" {
		t.Fatalf("written value decrypts to %q (%v), want the typed text sealed", plain, err)
	}
}

// TestEditRenameKeepsEncryptedFlag pins the rename path a card drives: the card
// hands the entry back with its flag, and the flag rides with the renamed entry,
// so the value is sealed under the new name.
func TestEditRenameKeepsEncryptedFlag(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := config.UpsertProfile(path, "p", config.Profile{Env: map[string]string{"K": sealedValue(t, "K", "old")}}, false, false); err != nil {
		t.Fatal(err)
	}
	prof, isDefault, ok, err := config.ReadProfile(path, "p")
	if err != nil || !ok {
		t.Fatalf("ReadProfile: ok=%v err=%v", ok, err)
	}
	s := plainState(t, "p", prof, prof.Comments, isDefault)
	cur, _ := s.find("K")
	entry, err := cardEntry(cur, testCrypter())
	if err != nil {
		t.Fatalf("cardEntry: %v", err)
	}
	entry.Key = "RENAMED"
	s.deleteKey("K") // the card path renames by deleting the old key first
	s.upsert(entry)
	if _, ok := s.find("K"); ok {
		t.Fatal("setup: the old name must be gone")
	}
	renamed, _ := s.find("RENAMED")
	if !renamed.Encrypted {
		t.Fatalf("renamed entry = %+v, want the encryption state carried", renamed)
	}
	if _, err := commitEdit(testWS(path), stageOf(config.Config{Profiles: map[string]config.Profile{"p": prof}}), s, false, testCrypter()); err != nil {
		t.Fatalf("commitEdit: %v", err)
	}
	got, _, _, err := config.ReadProfile(path, "p")
	if err != nil {
		t.Fatal(err)
	}
	plain, err := crypto.DecryptValue(got.Env["RENAMED"], "RENAMED", testKey)
	if err != nil || plain != "old" {
		t.Fatalf("renamed value decrypts to %q (%v), want the sealed original", plain, err)
	}
	// Sealed again, not carried over: the value no longer reads as K.
	if _, err := crypto.DecryptValue(got.Env["RENAMED"], "K", testKey); err == nil {
		t.Fatal("the renamed value must be bound to its new name")
	}
}

// TestEditRefusesPlaintextOverSecretWithoutKey pins the boundary the task exists
// for: with no key the editor cannot seal anything, so it must not write a typed
// plaintext over an encrypted variable. The Add row is the only way to reach that
// state, since the card of an encrypted entry stays shut.
func TestEditRefusesPlaintextOverSecretWithoutKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	sealed := sealedValue(t, "TOKEN", "old-value")
	if err := config.UpsertProfile(path, "p", config.Profile{Env: map[string]string{"TOKEN": sealed}}, false, false); err != nil {
		t.Fatal(err)
	}
	prof, isDefault, ok, err := config.ReadProfile(path, "p")
	if err != nil || !ok {
		t.Fatalf("ReadProfile: ok=%v err=%v", ok, err)
	}
	s := plainState(t, "p", prof, prof.Comments, isDefault)
	s.addEntry(ui.EnvEntry{Key: "TOKEN", Value: "typed"}, nil)

	_, err = commitEdit(testWS(path), stageOf(config.Config{Profiles: map[string]config.Profile{"p": prof}}), s, false, nil)
	// The refusal states the fact alone and carries the next step apart, the
	// one of a missing key: sealing needs the same key reading does.
	if got, want := err.Error(), "refusing to write TOKEN in plaintext: no key is available"; got != want {
		t.Fatalf("commit error = %q, want the fact alone %q", got, want)
	}
	var typed *apperr.Error
	if !errors.As(err, &typed) || typed.Hint.Text != app.NoKeyHint {
		t.Fatalf("the next step must be the one of a missing key, carried apart from the fact, got %v", err)
	}
	got, _, _, err := config.ReadProfile(path, "p")
	if err != nil {
		t.Fatal(err)
	}
	if got.Env["TOKEN"] != sealed {
		t.Fatalf("the secret was overwritten: %q", got.Env["TOKEN"])
	}
}

func TestRestrictedSeedCopy(t *testing.T) {
	s := plainState(t, "p", config.Profile{Env: map[string]string{"A": "ok"}}, nil, false)
	r := model.Restriction{Source: "team"}
	seed := overrideSeed([]ui.EnvEntry{{Key: "H", Value: "$Z", Restriction: r}}, nil, "H")
	seed.Key = "J"
	s.upsert(seed)
	if workingCopy(s).Restrictions["J"] != r {
		t.Error("renamed seed lost restriction")
	}
}

func TestRestrictedInheritedCard(t *testing.T) {
	r := model.Restriction{Source: "team"}
	for _, mode := range []string{"fresh", "template", "partial"} {
		t.Run(mode, func(t *testing.T) {
			s := plainState(t, "p", config.Profile{Env: map[string]string{"A": "ok"}}, nil, false)
			seed := overrideSeed([]ui.EnvEntry{{Key: "H", Value: "$Z", Secret: true, Encrypted: true, Restriction: r}}, nil, "H")
			fresh := mode == "fresh"
			s.editInherited(seed, func(_ string, defaultYes bool) (bool, error) {
				if defaultYes {
					t.Error("local override must be explicit")
				}
				return fresh, nil
			}, func(card ui.EnvEntry) (ui.EnvEntry, error) {
				if fresh && card.Value != "" {
					t.Error("fresh override must start empty")
				}
				if !fresh && card.Value != seed.Value {
					t.Error("missing template")
				}
				if !card.Secret || !card.Encrypted {
					t.Error("lost secret flags")
				}
				if fresh {
					card.Value = "$LOCAL"
				} else if mode == "partial" {
					card.Value += "-suffix"
				}
				card.Restriction = model.Restriction{}
				return card, nil
			})
			got, ok := s.find("H")
			if !ok || !got.Secret || !got.Encrypted {
				t.Fatal("missing protected override")
			}
			if fresh {
				if got.Restriction.Source != "" || got.Value != "$LOCAL" {
					t.Error("new override not local")
				}
			} else if got.Restriction != r {
				t.Error("copied template lost restriction")
			}
		})
	}
}

func TestEditCommitOutcome(t *testing.T) {
	for _, tc := range []struct {
		name string
		want Outcome
	}{
		{"unchanged", Unchanged},
		{"dirty menu only", Unchanged},
		{"value", Saved},
		{"default", Saved},
		{"delete", Removed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			before := []byte("profiles: {p: {env: {A: one}}}\n")
			if err := config.WriteDocument(path, before); err != nil {
				t.Fatal(err)
			}
			ws := testWS(path)
			opened, err := profiles.Open(ws, "p", profiles.Options{})
			if err != nil {
				t.Fatal(err)
			}
			s := stateOf(opened)
			switch tc.name {
			case "dirty menu only":
				s.origIsDefault = true // The menu's dirty flag is not a write receipt.
			case "value":
				s.upsert(ui.EnvEntry{Key: "A", Value: "two"})
			case "default":
				s.isDefault = true
			case "delete":
				s.deleteProfile = true
			}
			got, err := commitEdit(ws, stageOf(config.Config{}), s, opened.Default, nil)
			if err != nil || got != tc.want {
				t.Fatalf("outcome = %v, want %v, err = %v", got, tc.want, err)
			}
			cfg, err := config.LoadTarget(path, false)
			if err != nil {
				t.Fatal(err)
			}
			prof, exists := cfg.Profiles["p"]
			switch tc.name {
			case "unchanged", "dirty menu only":
				after, err := os.ReadFile(path)
				if err != nil || !bytes.Equal(before, after) {
					t.Fatal("unchanged commit rewrote the file")
				}
			case "value":
				if prof.Env["A"] != "two" {
					t.Fatal("edit not saved")
				}
			case "default":
				if cfg.Default != "p" {
					t.Fatal("default not saved")
				}
			case "delete":
				if exists {
					t.Fatal("profile not removed")
				}
			}
		})
	}
}

func TestCommitEditRefusesMergedDeletion(t *testing.T) {
	for name, doc := range map[string]string{
		"root":              "<<: {profiles: {p: {env: {A: one}}}}\n",
		"profiles":          "profiles: {<<: {p: {env: {A: one}}}}\n",
		"shadowed profile":  "default: p\nprofiles: {<<: {p: {env: {A: one}}}, p: {env: {B: two}}}\n",
		"inherited default": "<<: {default: p}\nprofiles: {p: {env: {A: one}}}\n",
		"shadowed default":  "<<: {default: q}\ndefault: p\nprofiles: {p: {env: {A: one}}, q: {env: {B: two}}}\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			ws := workspace.Describe(workspace.Flags{})
			path := ws.WriteTarget()
			if err := config.WriteDocument(path, []byte(doc)); err != nil {
				t.Fatal(err)
			}
			trust := store.DefaultTrust().Path
			before, err := os.ReadFile(trust)
			if err != nil {
				t.Fatal(err)
			}
			opened, err := profiles.Open(ws, "p", profiles.Options{})
			if err != nil {
				t.Fatal(err)
			}
			s := stateOf(opened)
			s.deleteProfile = true
			got, err := commitEdit(ws, stageOf(config.Config{}), s, opened.Default, nil)
			if err == nil || got != Cancelled {
				t.Errorf("expected refusal, got outcome %v", got)
			}
			if after, err := os.ReadFile(path); err != nil || string(after) != doc {
				t.Error("refused deletion changed config")
			}
			if after, err := os.ReadFile(trust); err != nil || !bytes.Equal(before, after) {
				t.Error("refused deletion changed trust")
			}
		})
	}
}

func TestCommitEditRejectsStaleSession(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	ws := testWS(path)
	if err := config.WriteDocument(path, []byte("profiles: {p: {env: {A: old}}}")); err != nil {
		t.Fatal(err)
	}
	opened, err := profiles.Open(ws, "p", profiles.Options{})
	if err != nil {
		t.Fatal(err)
	}
	s := stateOf(opened)
	s.upsert(ui.EnvEntry{Key: "A", Value: "edited"})
	fresh := []byte("profiles: {p: {env: {A: old, B: new}}}")
	if err = config.WriteDocument(path, fresh); err != nil {
		t.Fatal(err)
	}
	for _, remove := range []bool{false, true} {
		s.deleteProfile = remove
		_, err = commitEdit(ws, stageOf(config.Config{}), s, false, nil)
		got, readErr := os.ReadFile(path)
		if err == nil || !strings.Contains(err.Error(), "changed") || readErr != nil || !bytes.Equal(got, fresh) {
			t.Fatalf("stale session was not rejected (delete: %t)", remove)
		}
	}
}

func TestCommitEditProfileAndDefaultAtomic(t *testing.T) {
	for _, tc := range []struct {
		name string
		fail bool
	}{{"refusal", true}, {"success", false}} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			before := []byte("default: q\nprofiles:\n  p: {env: {A: one}}\n  q: {env: {B: other}}\n")
			if err := config.WriteDocument(path, before); err != nil {
				t.Fatal(err)
			}
			ws := testWS(path)
			opened, err := profiles.Open(ws, "p", profiles.Options{})
			if err != nil {
				t.Fatal(err)
			}
			s := stateOf(opened)
			s.upsert(ui.EnvEntry{Key: "A", Value: "two"})
			s.isDefault = true
			calls := 0
			refused := errors.New("replacement refused")
			replace := func(target string, data []byte, kind store.Kind) error {
				calls++
				if tc.fail && bytes.Contains(data, []byte("default: p")) {
					return refused
				}
				return store.Write(target, data, kind)
			}
			_, err = commitEditWith(ws, stageOf(config.Config{}), s, false, nil, replace)
			after, readErr := os.ReadFile(path)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if tc.fail {
				if !errors.Is(err, refused) || calls != 1 || !bytes.Equal(after, before) {
					t.Errorf("failed save: replacements=%d, original preserved=%t, refusal returned=%t", calls, bytes.Equal(after, before), errors.Is(err, refused))
				}
				return
			}
			if err != nil || calls != 1 {
				t.Errorf("successful save: replacements=%d, error=%t", calls, err != nil)
			}
			cfg, err := config.LoadTarget(path, false)
			if err != nil || cfg.Default != "p" || cfg.Profiles["p"].Env["A"] != "two" {
				t.Fatal("reload did not see both changes")
			}
		})
	}
}

func TestCommitEditDefaultOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	const body = "profiles:\n  p:\n    env:\n      Z: 'last' # keep\n      A: first\n"
	if err := config.WriteDocument(path, []byte("default: p\n"+body)); err != nil {
		t.Fatal(err)
	}
	ws := testWS(path)
	for _, want := range []bool{false, false, true, true} {
		opened, err := profiles.Open(ws, "p", profiles.Options{})
		if err != nil {
			t.Fatal(err)
		}
		before, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		s := stateOf(opened)
		s.isDefault = want
		calls := 0
		_, err = commitEditWith(ws, stageOf(config.Config{}), s, opened.Default, nil, func(target string, data []byte, kind store.Kind) error {
			calls++
			return store.Write(target, data, kind)
		})
		if err != nil {
			t.Fatal(err)
		}
		after, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if opened.Default == want {
			if calls != 0 || !before.ModTime().Equal(after.ModTime()) {
				t.Fatal("unchanged save touched the file")
			}
		} else if calls != 1 {
			t.Fatalf("default-only replacements=%d", calls)
		}
		data, err := os.ReadFile(path)
		if err != nil || !bytes.Contains(data, []byte("Z: 'last' # keep")) || bytes.Contains(data, []byte("default:")) != want || (want && !bytes.Contains(data, []byte("default: p"))) {
			t.Fatal("default toggle rewrote profile or left wrong default")
		}
	}
}

func TestCommitEditRefusesUnsafeDefaultToggle(t *testing.T) {
	for _, tc := range []struct {
		name, header, value string
		wasDefault          bool
	}{
		{"inherited", "<<: {default: p}", "one", true},
		{"masked", "<<: {default: q}\ndefault: p", "one", true},
		{"shared value", "default: &d q", "*d", false},
		{"shadowed value on clear", "<<: {default: &d ''}\ndefault: &d p", "*d", true},
		{"shadowed key on clear", "<<: {default: &d ''}\n&d default: p", "*d", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			before := []byte(tc.header + "\nprofiles: {p: {env: {A: " + tc.value + "}}, q: {env: {B: other}}}\n")
			if err := config.WriteDocument(path, before); err != nil {
				t.Fatal(err)
			}
			ws := testWS(path)
			opened, err := profiles.Open(ws, "p", profiles.Options{})
			if err != nil || opened.Default != tc.wasDefault {
				t.Fatal("unexpected initial default")
			}
			s := stateOf(opened)
			s.isDefault = !opened.Default
			calls := 0
			_, err = commitEditWith(ws, stageOf(config.Config{}), s, opened.Default, nil, func(target string, data []byte, kind store.Kind) error {
				calls++
				return store.Write(target, data, kind)
			})
			after, readErr := os.ReadFile(path)
			if err == nil || calls != 0 || readErr != nil || !bytes.Equal(after, before) {
				t.Fatalf("unsafe toggle: refused=%t, replacements=%d, original preserved=%t", err != nil, calls, bytes.Equal(after, before))
			}
		})
	}
}
