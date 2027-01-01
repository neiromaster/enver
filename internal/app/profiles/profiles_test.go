package profiles

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/model/change"
	"github.com/neiromaster/enver/internal/store"
	"github.com/neiromaster/enver/internal/workspace"
)

// The fixture: a user config holding a parent and a profile that extends it,
// a working directory without a local file, and no key. A test changes what
// it needs on top of that.
type fixture struct {
	dir    string
	global string
	// session is the working directory: the local file is looked up there.
	session string
}

const globalConfig = `profiles:
  base:
    env:
      BASE: b
      ~TOKEN: t
  dev:
    extends: [base]
    env:
      DEV: d
`

func newFixture(t *testing.T) fixture {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("ENVER_KEY", "")
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "project"), 0o700); err != nil {
		t.Fatal(err)
	}
	wd, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(wd) })
	if err := os.Chdir(filepath.Join(dir, "project")); err != nil {
		t.Fatal(err)
	}
	// The working directory as the process reports it: the local file is
	// named from it, and a message that spells it has to spell it the same
	// way.
	session, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	global := filepath.Join(filepath.Dir(session), "config.yaml")
	f := fixture{dir: dir, global: global, session: session}
	f.write(t, global, globalConfig)
	return f
}

func (f fixture) write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f fixture) merged() *workspace.Workspace {
	return workspace.Describe(workspace.Flags{ConfigPath: f.global})
}

func (f fixture) scoped(global bool) *workspace.Workspace {
	return workspace.Describe(workspace.Flags{ConfigPath: f.global, Global: global, Local: !global})
}

func (f fixture) local() string {
	return filepath.Join(f.session, store.LocalFilename)
}

func (f fixture) read(t *testing.T, path, name string) config.Profile {
	t.Helper()
	p, isDefault, ok, err := config.ReadProfile(path, name)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatalf("profile %q is not in %s", name, path)
	}
	if isDefault {
		t.Fatalf("profile %q is the file's default; the fixture holds none", name)
	}
	return p
}

func (f fixture) file(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func (f fixture) modTime(t *testing.T, path string) time.Time {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.ModTime()
}

// backdate moves a file's modification time far into the past, so a rewrite
// cannot hide behind the resolution of the clock or of the file system.
func backdate(t *testing.T, path string) time.Time {
	t.Helper()
	old := time.Now().Add(-72 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	return old
}

func set(name, value string) change.SetVar {
	return change.SetVar{Key: name, Value: value}
}

// testSealer seals values under a fixed key and salt, the way a key file
// would.
type testSealer struct {
	key  []byte
	salt []byte
}

func newSealer() testSealer {
	key := make([]byte, crypto.KeySize)
	for i := range key {
		key[i] = byte(i + 1)
	}
	return testSealer{key: key, salt: bytes.Repeat([]byte{7}, crypto.SaltSize)}
}

func (s testSealer) Seal(name, plain string) (string, error) {
	return crypto.EncryptValue(plain, name, s.key, s.salt, crypto.CurrentParams)
}

func (s testSealer) open(name, sealed string) (string, error) {
	return crypto.DecryptValue(sealed, name, s.key)
}

// withSealed rewrites the user config so that profile's key holds a value
// the fixture's sealer sealed, and returns the sealer.
func withSealed(t *testing.T, f fixture, profile, key, plain string) testSealer {
	t.Helper()
	s := newSealer()
	sealed, err := s.Seal(key, plain)
	if err != nil {
		t.Fatal(err)
	}
	p := f.read(t, f.global, profile)
	p.Env[key] = sealed
	if err := config.WriteProfile(f.global, profile, p, false, false); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestDraftListsTheKeysInOneOrderWhateverTheFileAndTheMapSay(t *testing.T) {
	// The reader hands the variables back in a plain map, whose order changes
	// from one run to the next. A working copy built from it has to list them
	// in one order all the same, the way the editor always listed them: by
	// name. A screen that showed them in the map's order would reshuffle a
	// profile from one opening to the next.
	hand := "profiles:\n  dev:\n    env:\n      ZUL: 3\n      # the middle one\n      MID: 2\n      ALFA: 1\n"
	f := newFixture(t)
	f.write(t, f.global, hand)
	var got []string
	for key := range draftOf("dev", f.read(t, f.global, "dev")).Env.All() {
		got = append(got, key)
	}
	if !slices.Equal(got, []string{"ALFA", "MID", "ZUL"}) {
		t.Fatalf("the working copy lists the keys as %v, want [ALFA MID ZUL]", got)
	}
}

func TestPlanWritesNothing(t *testing.T) {
	f := newFixture(t)
	old := backdate(t, f.global)

	res, err := Plan(f.merged(), "dev", Options{}, set("DEV", "changed"))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed {
		t.Fatal("Plan reported no change for an edit that changes a value")
	}
	if got := f.modTime(t, f.global); !got.Equal(old) {
		t.Fatalf("Plan wrote the file: modtime %v, want %v", got, old)
	}
	if f.file(t, f.global) != globalConfig {
		t.Fatal("Plan changed the file's bytes")
	}
}

func TestApplyLeavesTheFileAloneWhenTheEditChangesNothing(t *testing.T) {
	f := newFixture(t)
	old := backdate(t, f.global)

	res, err := Apply(f.merged(), "dev", Options{}, set("DEV", "d"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Changed {
		t.Fatalf("Changed = true for an edit that changes nothing; result %+v", res)
	}
	if got := f.modTime(t, f.global); !got.Equal(old) {
		t.Fatalf("the file was rewritten: modtime %v, want %v", got, old)
	}
	if f.file(t, f.global) != globalConfig {
		t.Fatal("the file's bytes changed under an edit that changes nothing")
	}
}

func TestApplyLeavesAHandLaidOutFileAloneWhenNothingChanged(t *testing.T) {
	f := newFixture(t)
	// A file no writer of enver produced: four-space indentation, keys out
	// of the order the writer sorts them into, a flow list.
	hand := "default: dev\nprofiles:\n    dev:\n        extends: [base]\n        unset: [ZED, ABC]\n        env:\n            ZUL: 1\n            # the one\n            ALFA: a\n    base:\n        env: {BASE: b}\n"
	f.write(t, f.global, hand)
	old := backdate(t, f.global)

	// The edit repeats what the file holds: the values, the parents, and the
	// fences in another order — the order of fences means nothing.
	res, err := Apply(f.merged(), "dev", Options{}, set("ZUL", "1"), set("ALFA", "a"), change.SetExtends{Parents: []model.ProfileName{"base"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Changed {
		t.Fatalf("Changed = true for an edit that repeats the file; result %+v", res)
	}
	if f.file(t, f.global) != hand {
		t.Fatalf("a hand-laid-out file was rewritten:\n%s", f.file(t, f.global))
	}
	if got := f.modTime(t, f.global); !got.Equal(old) {
		t.Fatalf("the file was rewritten: modtime %v, want %v", got, old)
	}
}

func TestApplyStopsRewritingOnceItsOwnLayoutIsOnDisk(t *testing.T) {
	f := newFixture(t)
	if _, err := Apply(f.merged(), "dev", Options{}, set("NEW", "1")); err != nil {
		t.Fatal(err)
	}
	laid := f.file(t, f.global)
	old := backdate(t, f.global)

	// Setting the same value again changes nothing, so the file is left as
	// the first write laid it out.
	res, err := Apply(f.merged(), "dev", Options{}, set("NEW", "1"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Changed {
		t.Fatalf("Changed = true the second time; result %+v", res)
	}
	if f.file(t, f.global) != laid {
		t.Fatal("the second write changed the bytes the first write produced")
	}
	if got := f.modTime(t, f.global); !got.Equal(old) {
		t.Fatalf("the file was rewritten: modtime %v, want %v", got, old)
	}
}

func TestApplyKeepsAMultiLineCommentReadableAsUnchanged(t *testing.T) {
	f := newFixture(t)
	multi := "profiles:\n  dev:\n    env:\n      # first line\n      # second line\n      ALFA: a\n"
	f.write(t, f.global, multi)
	old := backdate(t, f.global)

	// The reader hands a multi-line comment back with the sign on its second
	// line; the edit repeats it in that form, so nothing changes.
	p := f.read(t, f.global, "dev")
	if p.Comments["ALFA"] != "first line\n# second line" {
		t.Fatalf("the comment as read = %q; the fixture no longer shows the case", p.Comments["ALFA"])
	}
	res, err := Apply(f.merged(), "dev", Options{}, change.SetVar{Key: "ALFA", Value: "a", Comment: p.Comments["ALFA"]})
	if err != nil {
		t.Fatal(err)
	}
	if res.Changed {
		t.Fatalf("Changed = true because of a multi-line comment; result %+v", res)
	}
	if f.file(t, f.global) != multi {
		t.Fatalf("the file was rewritten:\n%s", f.file(t, f.global))
	}
	if got := f.modTime(t, f.global); !got.Equal(old) {
		t.Fatalf("the file was rewritten: modtime %v, want %v", got, old)
	}
}

func TestApplyNamesWhatItSetAndWhatItRemoved(t *testing.T) {
	f := newFixture(t)

	// An added key and a changed one are set, and so is an inherited key the
	// copy takes over as its own entry. A key repeated as the file holds it
	// is not. A fence adds to Unset.
	f.write(t, f.global, globalConfig+"  held:\n    env:\n      SAME: s\n      OTHER: o\n")
	res, err := Apply(f.merged(), "held", Options{}, set("NEW", "1"), set("OTHER", "changed"), set("SAME", "s"), change.Fence{Key: "TOKEN"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Set, []string{"NEW", "OTHER"}) {
		t.Fatalf("Set = %v, want [NEW OTHER]", res.Set)
	}
	if len(res.Removed) != 0 {
		t.Fatalf("Removed = %v, want none", res.Removed)
	}
	if !slices.Equal(res.Unset, []string{"TOKEN"}) {
		t.Fatalf("Unset = %v, want [TOKEN]", res.Unset)
	}
}

func TestApplyNamesARemovedVariable(t *testing.T) {
	f := newFixture(t)

	res, err := Apply(f.merged(), "dev", Options{}, change.DeleteVar{Key: "DEV"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Removed, []string{"DEV"}) {
		t.Fatalf("Removed = %v, want [DEV]", res.Removed)
	}
	if len(res.Set) != 0 {
		t.Fatalf("Set = %v, want none", res.Set)
	}
}

func TestApplyCountsAnotherMarkAsAChange(t *testing.T) {
	f := newFixture(t)
	plain := "profiles:\n  dev:\n    env:\n      DEV: d\n"
	f.write(t, f.global, plain)

	res, err := Apply(f.merged(), "dev", Options{}, change.Mark{Key: "DEV", Marked: true})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed {
		t.Fatal("Changed = false: a key that gained its mark reads as unchanged")
	}
	if p := f.read(t, f.global, "dev"); !p.Marked["DEV"] || p.Env["DEV"] != "d" {
		t.Fatalf("the mark was not written: DEV=%q marked=%v", p.Env["DEV"], p.Marked["DEV"])
	}

	// And the other way round: clearing the mark is a change too.
	res, err = Apply(f.merged(), "dev", Options{}, change.Mark{Key: "DEV", Marked: false})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed {
		t.Fatal("Changed = false: a key that lost its mark reads as unchanged")
	}
	if p := f.read(t, f.global, "dev"); p.Marked["DEV"] {
		t.Fatalf("the mark is still there: marked=%v", p.Marked["DEV"])
	}
}

func TestApplyCountsAnotherCommentAsAChange(t *testing.T) {
	f := newFixture(t)
	f.write(t, f.global, "profiles:\n  dev:\n    env:\n      # before\n      DEV: d\n")

	res, err := Apply(f.merged(), "dev", Options{}, change.SetVar{Key: "DEV", Value: "d", Comment: "after"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed {
		t.Fatal("Changed = false: a key that gained another comment reads as unchanged")
	}
	if p := f.read(t, f.global, "dev"); p.Comments["DEV"] != "after" {
		t.Fatalf("the comment was not written: %q", p.Comments["DEV"])
	}
}

func TestApplyLeavesTheFileAloneWhenTheParentsAreRepeated(t *testing.T) {
	f := newFixture(t)
	old := backdate(t, f.global)

	res, err := Apply(f.merged(), "dev", Options{}, change.SetExtends{Parents: []model.ProfileName{"base"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Changed {
		t.Fatalf("Changed = true for parents repeated as the file holds them; result %+v", res)
	}
	if got := f.modTime(t, f.global); !got.Equal(old) {
		t.Fatalf("the file was rewritten: modtime %v, want %v", got, old)
	}
}

func TestApplyCountsOtherParentsAsAChange(t *testing.T) {
	f := newFixture(t)

	res, err := Apply(f.merged(), "dev", Options{}, change.SetExtends{Parents: nil})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed {
		t.Fatal("Changed = false: a profile that lost its parent reads as unchanged")
	}
	if p := f.read(t, f.global, "dev"); len(p.Extends) != 0 {
		t.Fatalf("the parents were not removed: %v", p.Extends)
	}
}

func TestApplyWritesAParentTheStackDoesNotHold(t *testing.T) {
	// A parent that is not there is for the validation of the file to
	// report, not for the edit: the parent may live in another layer, or
	// come back. Only a chain that loops back is refused.
	f := newFixture(t)

	_, err := Apply(f.merged(), "dev", Options{}, change.SetExtends{Parents: []model.ProfileName{"ghost"}})
	if err != nil {
		t.Fatalf("Apply refused a parent that is not there: %v", err)
	}
	if p := f.read(t, f.global, "dev"); !slices.Equal(p.Extends, []string{"ghost"}) {
		t.Fatalf("the parents = %v, want [ghost]", p.Extends)
	}
}

func TestApplyRefusesParentsThatCloseACycle(t *testing.T) {
	f := newFixture(t)
	// dev extends base already; the other way round is a loop.
	before := f.file(t, f.global)

	_, err := Apply(f.merged(), "base", Options{}, change.SetExtends{Parents: []model.ProfileName{"dev"}})
	if err == nil {
		t.Fatal("Apply wrote an extends that loops back")
	}
	if !strings.Contains(err.Error(), "extends cycle") || !strings.Contains(err.Error(), "base -> dev -> base") {
		t.Fatalf("the refusal does not name the loop: %v", err)
	}
	if apperr.CodeOf(err) != apperr.Config {
		t.Fatalf("the refusal's class = %v, want the config class: %v", apperr.CodeOf(err), err)
	}
	if f.file(t, f.global) != before {
		t.Fatal("the file was touched by a refused write")
	}
}

func TestApplyCountsAnotherOrderOfParentsAsAChange(t *testing.T) {
	// A later parent beats an earlier one, so the order of the list is part
	// of what the file says.
	f := newFixture(t)
	f.write(t, f.global, "profiles:\n  a:\n    env: {X: a}\n  b:\n    env: {X: b}\n  dev:\n    extends: [a, b]\n    env: {DEV: d}\n")

	res, err := Apply(f.merged(), "dev", Options{}, change.SetExtends{Parents: []model.ProfileName{"b", "a"}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed {
		t.Fatal("Changed = false: parents in another order read as unchanged")
	}
	if p := f.read(t, f.global, "dev"); !slices.Equal(p.Extends, []string{"b", "a"}) {
		t.Fatalf("the parents were not rewritten: %v", p.Extends)
	}
}

func TestApplyLeavesTheFileAloneWhenAFenceIsRepeatedInAnotherOrder(t *testing.T) {
	f := newFixture(t)
	// The fences come back from the changes in another order than the file
	// holds them: the order of fences means nothing, so nothing changes.
	f.write(t, f.global, "profiles:\n  base:\n    env:\n      A: a\n      B: b\n  dev:\n    extends: [base]\n    unset: [A, B]\n    env: {DEV: d}\n")
	old := backdate(t, f.global)

	res, err := Apply(f.merged(), "dev", Options{}, change.Fence{Key: "B"}, change.Fence{Key: "A"}, change.Unfence{Key: "A"}, change.Fence{Key: "A"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Changed {
		t.Fatalf("Changed = true for the same fences; result %+v", res)
	}
	if got := f.modTime(t, f.global); !got.Equal(old) {
		t.Fatalf("the file was rewritten: modtime %v, want %v", got, old)
	}
}

func TestApplyRefusesAMarkedPlaintextValueWhenSealingIsRequiredEvenIfSealIsNotSet(t *testing.T) {
	f := newFixture(t)
	before := f.file(t, f.global)
	old := backdate(t, f.global)

	// RequireSeal says it all on its own: the caller cannot have a marked
	// value written in plaintext, whatever it said about sealing.
	_, err := Apply(f.merged(), "dev", Options{RequireSeal: true}, set("TOKEN", "typed"))
	if err == nil {
		t.Fatal("Apply wrote a marked value in plaintext under RequireSeal")
	}
	if !strings.Contains(err.Error(), "TOKEN") {
		t.Fatalf("the refusal does not name the key: %v", err)
	}
	if f.file(t, f.global) != before || !f.modTime(t, f.global).Equal(old) {
		t.Fatal("the file was touched by a refused write")
	}
}

func TestApplyCarriesTheNotesOfTheCore(t *testing.T) {
	f := newFixture(t)
	f.write(t, f.global, "profiles:\n  base:\n    env:\n      K: from-base\n  dev:\n    extends: [base]\n    unset: [K]\n")

	// Plan alone carries them too, so a screen can tell before any write.
	res, err := Plan(f.merged(), "dev", Options{}, set("K", "mine"))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Notes) != 1 || res.Notes[0] != (change.Note{Kind: change.FenceLifted, Key: "K"}) {
		t.Fatalf("Notes = %v, want one note about the lifted fence of K", res.Notes)
	}
}

func TestApplyKeepsAnInheritedSealedValueSealedWhenTheCopyTakesItOver(t *testing.T) {
	f := newFixture(t)
	// base holds TOKEN sealed; dev inherits it. The copy takes the key over
	// with a typed value and no sealer: the value must not land in plaintext.
	s := newSealer()
	sealed, err := s.Seal("TOKEN", "t")
	if err != nil {
		t.Fatal(err)
	}
	f.write(t, f.global, "profiles:\n  base:\n    env:\n      ~TOKEN: "+sealed+"\n  dev:\n    extends: [base]\n    env: {DEV: d}\n")
	before := f.file(t, f.global)
	old := backdate(t, f.global)

	_, err = Apply(f.merged(), "dev", Options{}, set("TOKEN", "typed"))
	if err == nil {
		t.Fatal("Apply wrote an inherited sealed value in plaintext")
	}
	if !strings.Contains(err.Error(), "TOKEN") {
		t.Fatalf("the refusal does not name the key: %v", err)
	}
	if f.file(t, f.global) != before || !f.modTime(t, f.global).Equal(old) {
		t.Fatal("the file was touched by a refused write")
	}

	// With a key the value is sealed under the copy.
	res, err := Apply(f.merged(), "dev", Options{Sealer: s}, set("TOKEN", "typed"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Sealed, []string{"TOKEN"}) {
		t.Fatalf("Sealed = %v, want [TOKEN]", res.Sealed)
	}
	if p := f.read(t, f.global, "dev"); !crypto.IsEncrypted(p.Env["TOKEN"]) {
		t.Fatalf("the value was written in plaintext: %q", p.Env["TOKEN"])
	}
}

func TestApplyWritesTheChange(t *testing.T) {
	f := newFixture(t)

	res, err := Apply(f.merged(), "dev", Options{}, set("DEV", "changed"))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed || res.Created {
		t.Fatalf("result = %+v; want Changed and not Created", res)
	}
	if p := f.read(t, f.global, "dev"); p.Env["DEV"] != "changed" {
		t.Fatalf("DEV = %q, want changed", p.Env["DEV"])
	}
}

func TestApplyCreatesTheProfileAndTheFile(t *testing.T) {
	f := newFixture(t)
	path := filepath.Join(f.dir, "fresh", "deeper", "config.yaml")
	ws := workspace.Describe(workspace.Flags{ConfigPath: path, Global: true})

	res, err := Apply(ws, "new", Options{}, set("A", "1"))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Created || !res.Changed {
		t.Fatalf("result = %+v; want Created and Changed", res)
	}
	if res.Layer != config.LayerGlobal || res.Path != path {
		t.Fatalf("result = %+v; want the global layer and the file's path", res)
	}
	if runtime.GOOS == "windows" {
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("new file mode = %o, want 600", perm)
	}
	for _, dir := range []string{filepath.Join(f.dir, "fresh"), filepath.Join(f.dir, "fresh", "deeper")} {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o700 {
			t.Fatalf("new directory %s mode = %o, want 700", dir, perm)
		}
	}
}

func TestApplyRefusesBeforeWritingWhenASealedValueIsPlaintextAndThereIsNoSealer(t *testing.T) {
	f := newFixture(t)
	s := withSealed(t, f, "dev", "DEV", "d")
	if plain, err := s.open("DEV", f.read(t, f.global, "dev").Env["DEV"]); err != nil || plain != "d" {
		t.Fatalf("the fixture does not hold a sealed value: %q, %v", plain, err)
	}
	before := f.file(t, f.global)
	old := backdate(t, f.global)

	_, err := Apply(f.merged(), "dev", Options{}, set("DEV", "opened"))
	if err == nil {
		t.Fatal("Apply wrote a sealed value in plaintext")
	}
	if got, want := err.Error(), "refusing to write DEV in plaintext: no key is available"; got != want {
		t.Fatalf("the refusal = %q, want the fact alone %q", got, want)
	}
	if apperr.CodeOf(err) != apperr.Key {
		t.Fatalf("the refusal's class = %v, want the key class: %v", apperr.CodeOf(err), err)
	}
	var typed *apperr.Error
	if errors.As(err, &typed) && typed.Hint.Text != "enver keygen, or pass --key <file>, or set ENVER_KEY" {
		t.Fatalf("the next step must be carried apart from the fact, got %q", typed.Hint.Text)
	}
	if f.file(t, f.global) != before || !f.modTime(t, f.global).Equal(old) {
		t.Fatal("the file was touched by a refused write")
	}
}

func TestApplySealsASealedValueThatBecamePlaintext(t *testing.T) {
	f := newFixture(t)
	s := withSealed(t, f, "dev", "DEV", "d")

	res, err := Apply(f.merged(), "dev", Options{Sealer: s}, set("DEV", "rotated"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Sealed, []string{"DEV"}) {
		t.Fatalf("Sealed = %v, want [DEV]", res.Sealed)
	}
	p := f.read(t, f.global, "dev")
	if !crypto.IsEncrypted(p.Env["DEV"]) {
		t.Fatalf("the value was written in plaintext: %q", p.Env["DEV"])
	}
	if !strings.HasPrefix(p.Env["DEV"], "enc:v4:") {
		t.Fatalf("the value is not in the current format: %q", p.Env["DEV"])
	}
	if plain, err := s.open("DEV", p.Env["DEV"]); err != nil || plain != "rotated" {
		t.Fatalf("the sealed value does not open under its key name: %q, %v", plain, err)
	}
}

func TestApplyLeavesAMarkedValueInPlaintextWhenSealingWasAskedForAndThereIsNoKey(t *testing.T) {
	f := newFixture(t)

	// Seal is a wish, not a condition: without a key the marked value is
	// written as it stands, and the caller is the one to say so.
	res, err := Apply(f.merged(), "dev", Options{Seal: true}, set("TOKEN", "typed"))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Sealed) != 0 {
		t.Fatalf("Sealed = %v, want none: there was no key", res.Sealed)
	}
	if p := f.read(t, f.global, "dev"); p.Env["TOKEN"] != "typed" || !p.Marked["TOKEN"] {
		t.Fatalf("TOKEN = %q marked %v, want the typed plaintext with its mark", p.Env["TOKEN"], p.Marked["TOKEN"])
	}
}

func TestApplyNamesEveryKeyItRefusesAtOnce(t *testing.T) {
	f := newFixture(t)
	s := newSealer()
	first, err := s.Seal("DEV", "d")
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.Seal("OTHER", "o")
	if err != nil {
		t.Fatal(err)
	}
	f.write(t, f.global, "profiles:\n  dev:\n    env:\n      DEV: "+first+"\n      OTHER: "+second+"\n")
	before := f.file(t, f.global)

	_, err = Apply(f.merged(), "dev", Options{}, set("DEV", "opened"), set("OTHER", "opened"))
	if err == nil {
		t.Fatal("Apply wrote sealed values in plaintext")
	}
	for _, key := range []string{"DEV", "OTHER"} {
		if !strings.Contains(err.Error(), key) {
			t.Fatalf("the refusal names one key at a time and misses %s: %v", key, err)
		}
	}
	if f.file(t, f.global) != before {
		t.Fatal("the file was touched by a refused write")
	}
}

func TestApplySealsOnlyWhatWasSealedAtRest(t *testing.T) {
	f := newFixture(t)
	s := withSealed(t, f, "dev", "DEV", "d")

	// A marked value that sits in the file in plaintext is not the
	// invariant's business: it is written as it stands.
	res, err := Apply(f.merged(), "dev", Options{Sealer: s}, set("DEV", "rotated"), set("TOKEN", "typed"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Sealed, []string{"DEV"}) {
		t.Fatalf("Sealed = %v, want [DEV] only", res.Sealed)
	}
	p := f.read(t, f.global, "dev")
	if !p.Marked["TOKEN"] || p.Env["TOKEN"] != "typed" {
		t.Fatalf("TOKEN = %q marked %v, want the typed plaintext with the inherited mark", p.Env["TOKEN"], p.Marked["TOKEN"])
	}
	if _, err := s.open("DEV", p.Env["DEV"]); err != nil {
		t.Fatalf("DEV does not open: %v", err)
	}
}

func TestApplySealsAMarkedPlaintextValueWhenAsked(t *testing.T) {
	f := newFixture(t)
	s := withSealed(t, f, "dev", "DEV", "d")

	// Seal is the caller's decision: a marked value typed in plaintext is
	// sealed before it is written.
	res, err := Apply(f.merged(), "dev", Options{Seal: true, Sealer: s}, set("TOKEN", "typed"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Sealed, []string{"TOKEN"}) {
		t.Fatalf("Sealed = %v, want [TOKEN]", res.Sealed)
	}
	p := f.read(t, f.global, "dev")
	if plain, err := s.open("TOKEN", p.Env["TOKEN"]); err != nil || plain != "typed" {
		t.Fatalf("TOKEN = %q, want the typed value sealed (opened: %q, %v)", p.Env["TOKEN"], plain, err)
	}
}

func TestApplyRefusesAMarkedPlaintextValueWhenSealingIsRequiredAndThereIsNoSealer(t *testing.T) {
	f := newFixture(t)
	before := f.file(t, f.global)
	old := backdate(t, f.global)

	_, err := Apply(f.merged(), "dev", Options{Seal: true, RequireSeal: true}, set("TOKEN", "typed"))
	if err == nil {
		t.Fatal("Apply wrote a marked value in plaintext under RequireSeal")
	}
	if !strings.Contains(err.Error(), "TOKEN") {
		t.Fatalf("the refusal does not name the key: %v", err)
	}
	if f.file(t, f.global) != before || !f.modTime(t, f.global).Equal(old) {
		t.Fatal("the file was touched by a refused write")
	}
}

func TestApplyRefusesASealedValueWhenTheSealerCannotEncrypt(t *testing.T) {
	f := newFixture(t)
	withSealed(t, f, "dev", "DEV", "d")
	before := f.file(t, f.global)
	old := backdate(t, f.global)

	_, err := Apply(f.merged(), "dev", Options{Sealer: saltless{}}, set("DEV", "opened"))
	if err == nil {
		t.Fatal("Apply wrote although the key cannot encrypt")
	}
	if !strings.Contains(err.Error(), "cannot encrypt") {
		t.Fatalf("the refusal does not say why: %v", err)
	}
	if f.file(t, f.global) != before || !f.modTime(t, f.global).Equal(old) {
		t.Fatal("the file was touched by a refused write")
	}
}

// saltless is a key that opens values but cannot seal them: the key an
// environment variable carries, without a salt.
type saltless struct{}

func (saltless) Seal(name, plain string) (string, error) {
	return "", errors.New("this key cannot encrypt")
}

func TestApplyRefusesAProfileHeldByBothLayersWhenNoOneChooses(t *testing.T) {
	f := newFixture(t)
	f.write(t, f.local(), "profiles:\n  dev:\n    env:\n      DEV: local\n")
	before := f.file(t, f.global)

	_, err := Apply(f.merged(), "dev", Options{}, set("DEV", "changed"))
	if err == nil {
		t.Fatal("Apply wrote a profile both layers hold without a choice")
	}
	want := `profile "dev" exists in both ` + f.global + ` and ` + f.local() + `; pass --local or --global`
	if err.Error() != want {
		t.Fatalf("the refusal = %q\nwant           %q", err.Error(), want)
	}
	if f.file(t, f.global) != before {
		t.Fatal("the global file was touched")
	}
}

func TestApplyWritesTheChosenLayer(t *testing.T) {
	f := newFixture(t)
	// The local file holds dev and was allowed by its user: the trust
	// record carries its bytes.
	local := "profiles:\n  dev:\n    env:\n      DEV: local\n"
	f.write(t, f.local(), local)
	if err := store.DefaultTrust().Allow(f.local(), []byte(local)); err != nil {
		t.Fatal(err)
	}

	choose := func(string, []string) (int, error) { return 1, nil }
	// The chooser is the shell's, so it travels with the options.
	res, err := Apply(f.merged(), "dev", Options{Choose: choose}, set("DEV", "changed"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Layer != config.LayerLocal {
		t.Fatalf("Layer = %q, want local", res.Layer)
	}
	if p := f.read(t, f.local(), "dev"); p.Env["DEV"] != "changed" {
		t.Fatalf("DEV = %q, want changed", p.Env["DEV"])
	}
}

func TestApplyPatchesAProfileOnlyARemoteGives(t *testing.T) {
	f := newFixture(t)
	rs := store.DefaultRemotes()
	data := []byte("profiles:\n  qwen:\n    env:\n      A: '1'\n      B: '2'\n")
	if err := config.WriteRemoteContent(rs, "llm", data); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteRemoteState(rs, "llm", config.RemoteState{URL: "https://example.com/llm.yaml", SHA256: config.RemoteChecksum(data)}); err != nil {
		t.Fatal(err)
	}
	f.write(t, f.global, "remotes:\n  llm:\n    url: https://example.com/llm.yaml\n")

	res, err := Apply(f.merged(), "llm/qwen", Options{}, set("K", "v"))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Created {
		t.Fatalf("result = %+v; want Created", res)
	}
	if res.Layer != config.LayerGlobal {
		t.Fatalf("Layer = %q, want global", res.Layer)
	}
	p := f.read(t, f.global, "llm/qwen")
	if len(p.Env) != 1 || p.Env["K"] != "v" {
		t.Fatalf("the patch copy = %v, want one entry K=v", p.Env)
	}
	view, err := config.LoadStack(f.global, true, "")
	if err != nil {
		t.Fatal(err)
	}
	r, err := view.Resolve([]string{"llm/qwen"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Env["A"] != "1" || r.Env["B"] != "2" || r.Env["K"] != "v" {
		t.Fatalf("resolved = %v, want A and B from the remote and K from the copy", r.Env)
	}
}

func TestApplyRefusesAnUntrustedLocalFile(t *testing.T) {
	f := newFixture(t)
	// A local file nobody allowed. The write is pinned to it, so the
	// question of which layer holds the profile does not come first.
	f.write(t, f.local(), "profiles:\n  dev:\n    env:\n      DEV: local\n")
	before := f.file(t, f.local())

	_, err := Apply(f.scoped(false), "dev", Options{}, set("DEV", "changed"))
	if err == nil {
		t.Fatal("Apply wrote to a local file nobody allowed")
	}
	if apperr.CodeOf(err) != apperr.Config {
		t.Fatalf("the refusal's class = %v, want the config class: %v", apperr.CodeOf(err), err)
	}
	if f.file(t, f.local()) != before {
		t.Fatal("the untrusted file was changed")
	}
}

// TestApplyAnswersAnEmptyResultAndTheCauseWhenTheFilesCannotBeRead pins the
// three ways a plan fails before the rules run: the file of the write cannot
// be read, a file of the stack cannot be loaded, and a change is refused.
// In each the caller gets the cause as it is, an empty result — nothing in it
// may look like a plan — and a file that was not touched.
func TestApplyAnswersAnEmptyResultAndTheCauseWhenTheFilesCannotBeRead(t *testing.T) {
	t.Run("file of the write", func(t *testing.T) {
		f := newFixture(t)
		f.write(t, f.global, "profiles:\n  dev:\n    env: {DEV: [broken\n")
		before := f.file(t, f.global)

		res, err := Apply(f.merged(), "dev", Options{}, set("DEV", "changed"))
		if err == nil {
			t.Fatal("Apply answered no error for a file that cannot be read")
		}
		if !reflect.ValueOf(res).IsZero() {
			t.Fatalf("result = %+v; want empty next to an error", res)
		}
		if f.file(t, f.global) != before {
			t.Fatal("the unreadable file was changed")
		}
	})

	t.Run("file of the stack", func(t *testing.T) {
		f := newFixture(t)
		// The local file is allowed, so the load reads it and fails on it;
		// the file of the write stays well formed.
		const broken = "profiles: {broken\n"
		f.write(t, f.local(), broken)
		if err := store.DefaultTrust().Allow(f.local(), []byte(broken)); err != nil {
			t.Fatal(err)
		}
		before := f.file(t, f.global)

		res, err := Apply(f.merged(), "dev", Options{}, set("DEV", "changed"))
		if err == nil {
			t.Fatal("Apply answered no error for a stack that cannot be loaded")
		}
		if !reflect.ValueOf(res).IsZero() {
			t.Fatalf("result = %+v; want empty next to an error", res)
		}
		if f.file(t, f.global) != before {
			t.Fatal("the file was changed under a stack that cannot be loaded")
		}
	})

	t.Run("change refused", func(t *testing.T) {
		f := newFixture(t)
		before := f.file(t, f.global)

		// dev does not unset K, so the change is refused by the rules.
		res, err := Apply(f.merged(), "dev", Options{}, change.Unfence{Key: "K"})
		if err == nil {
			t.Fatal("Apply answered no error for a change the rules refuse")
		}
		if !reflect.ValueOf(res).IsZero() {
			t.Fatalf("result = %+v; want empty next to an error", res)
		}
		if plan, err := Plan(f.merged(), "dev", Options{}, change.Unfence{Key: "K"}); err == nil || !reflect.ValueOf(plan).IsZero() {
			t.Fatalf("Plan answered err = %v, result = %+v; want an error and an empty result", err, plan)
		}
		if f.file(t, f.global) != before {
			t.Fatal("the file was changed by a refused change")
		}
	})

	t.Run("write", func(t *testing.T) {
		// The plan reads the file and succeeds; the write cannot replace it,
		// because its directory will not take the temporary file. What the
		// caller gets then must not look like a plan that was written.
		if runtime.GOOS == "windows" {
			t.Skip("chmod does not deny writes on Windows")
		}
		f := newFixture(t)
		before := f.file(t, f.global)
		dir := filepath.Dir(f.global)
		if err := os.Chmod(dir, 0o500); err != nil { //nolint:gosec // the case under test is a directory that cannot be written
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) //nolint:gosec // puts the temp directory back
		if err := os.WriteFile(filepath.Join(dir, ".probe"), []byte("x"), 0o600); err == nil {
			_ = os.Remove(filepath.Join(dir, ".probe"))
			t.Skip("the directory took a write despite mode 500 (running as root?)")
		}

		res, err := Apply(f.merged(), "dev", Options{}, set("DEV", "changed"))
		if err == nil {
			t.Fatal("Apply answered no error for a write that cannot happen")
		}
		if !reflect.ValueOf(res).IsZero() {
			t.Fatalf("result = %+v; want empty next to a failed write", res)
		}
		if f.file(t, f.global) != before {
			t.Fatal("the file was changed by a write that failed")
		}
		// The project directory of the fixture lives here too; what must not
		// be left behind is a temporary file of the failed write.
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		if !slices.Equal(names, []string{"config.yaml", "project"}) {
			t.Fatalf("the directory holds %v; want only the config file and the project directory", names)
		}
	})
}

// TestApplyRefusesAKeyTheProfileDoesNotHoldWhileItsChainCannotBeWalked pins
// what an edit may do to a profile whose chain cannot be walked. The profile
// stays editable: its own keys change and its parents can be set, which is
// how the chain gets fixed. What is refused is a key the profile does not
// hold: the rules could not say whether it comes from a parent — a parent
// there is, and it stores TOKEN sealed — so a typed value for it could land
// in the file in plaintext. The refusal is the resolution's own, so it names
// the parent that is not there.
func TestApplyRefusesAKeyTheProfileDoesNotHoldWhileItsChainCannotBeWalked(t *testing.T) {
	f := newFixture(t)
	s := newSealer()
	sealed, err := s.Seal("TOKEN", "t")
	if err != nil {
		t.Fatal(err)
	}
	f.write(t, f.global, "profiles:\n  base:\n    env:\n      ~TOKEN: "+sealed+"\n  dev:\n    extends: [ghost, base]\n    env: {DEV: d}\n")
	before := f.file(t, f.global)
	old := backdate(t, f.global)

	// With a key or without one, a new key is not written.
	for _, opts := range []Options{{}, {Sealer: s}} {
		_, err := Plan(f.scoped(true), "dev", opts, set("TOKEN", "typed"))
		if err == nil {
			t.Fatal("Plan added a key while the chain of the profile could not be walked")
		}
		if !strings.Contains(err.Error(), "TOKEN") || !strings.Contains(err.Error(), "ghost") {
			t.Fatalf("the refusal must name the key and the parent that is not there: %v", err)
		}
		if apperr.CodeOf(err) != apperr.Config {
			t.Fatalf("the refusal's class = %v, want the config class: %v", apperr.CodeOf(err), err)
		}
		_, err = Apply(f.scoped(true), "dev", opts, set("TOKEN", "typed"), set("DEV", "changed"))
		if err == nil {
			t.Fatal("Apply wrote while a change asked for a key the walk of the chain never saw")
		}
	}
	if f.file(t, f.global) != before || !f.modTime(t, f.global).Equal(old) {
		t.Fatal("the file was touched by a refused write")
	}

	// Marking such a key would hand the profile a value nobody saw.
	if _, err := Apply(f.scoped(true), "dev", Options{Sealer: s}, change.Mark{Key: "TOKEN", Marked: true}); err == nil {
		t.Fatal("Mark gave the profile a value the walk of its chain never saw")
	}

	// A key the profile already holds is edited as on any other profile.
	res, err := Apply(f.scoped(true), "dev", Options{}, set("DEV", "changed"))
	if err != nil {
		t.Fatalf("Apply refused a key the profile holds: %v", err)
	}
	if !slices.Equal(res.Set, []string{"DEV"}) {
		t.Fatalf("Set = %v, want [DEV]", res.Set)
	}
	if p := f.read(t, f.global, "dev"); p.Env["DEV"] != "changed" {
		t.Fatalf("DEV = %q, want changed", p.Env["DEV"])
	}

	// A new key is refused too, its own as much as another's: while the chain
	// cannot be walked, nothing can say which of the two it is.
	if _, err := Plan(f.scoped(true), "dev", Options{}, set("OWN", "1")); err == nil {
		t.Fatal("Plan added a key while the chain of the profile could not be walked")
	}

	// Fixing the chain is an edit like any other, and once it is fixed a new
	// key goes in.
	res, err = Apply(f.scoped(true), "dev", Options{}, change.SetExtends{Parents: []model.ProfileName{"base"}}, set("OWN", "1"))
	if err != nil {
		t.Fatalf("Apply refused to fix the chain: %v", err)
	}
	if !slices.Equal(res.Set, []string{"OWN"}) {
		t.Fatalf("Set = %v, want [OWN]", res.Set)
	}
	p := f.read(t, f.global, "dev")
	if p.Env["OWN"] != "1" || !slices.Equal(p.Extends, []string{"base"}) {
		t.Fatalf("the fixed profile was not written: extends %v, env %v", p.Extends, p.Env)
	}
}

// TestPlanStatesTheFixOfAnUnwalkableChainAsItsOwnStep pins the two lines of
// the refusal a command prints when a change asks for a key the profile does
// not hold while its chain cannot be walked. The first line is the fact: the
// keys, the profile and why the chain fails. What to do about it is the
// second line, as for every refusal that has a next step. There is no one
// command to suggest — the parent may be a name to correct, a record to pull
// or one to drop from extends — so the step is a sentence, and it is the
// refusal's own: the step of the walk's failure is about the missing
// profile, not about the chain of this edit.
func TestPlanStatesTheFixOfAnUnwalkableChainAsItsOwnStep(t *testing.T) {
	f := newFixture(t)
	f.write(t, f.global, "profiles:\n  dev:\n    extends: ghost\n    env: {DEV: d}\n")

	_, err := Plan(f.scoped(true), "dev", Options{}, set("OWN", "1"))
	if err == nil {
		t.Fatal("Plan added a key while the chain of the profile could not be walked")
	}
	const fact = `cannot set OWN in dev: its extends chain cannot be walked (profile "ghost" not found)`
	if err.Error() != fact {
		t.Fatalf("the refusal's first line = %q, want the fact alone %q", err.Error(), fact)
	}
	hint, ok := apperr.HintOf(err)
	if !ok || hint.Text == "" || hint.Run != nil {
		t.Fatalf("the refusal's next step = %+v, %v; want a sentence, since no one command repairs every such chain", hint, ok)
	}
	if apperr.CodeOf(err) != apperr.Config {
		t.Fatalf("the refusal's class = %v, want the config class: %v", apperr.CodeOf(err), err)
	}
	// The first line keeps the walk's failure as its cause. That failure has
	// a next step of its own — what to do about the missing profile: a guess,
	// or the record to pull — which is not what repairs the chain of this
	// edit, so it must stay under the step of the refusal.
	cause := errors.Unwrap(err)
	if cause == nil || !strings.Contains(cause.Error(), `profile "ghost" not found`) {
		t.Fatalf("the reason the walk failed is not kept as the refusal's cause: %v", err)
	}
	if _, causeHasStep := apperr.HintOf(cause); !causeHasStep {
		t.Fatalf("the scene no longer has a step under the refusal to cover: the cause has none (%v)", cause)
	}
	if own, _ := apperr.HintOf(err); own.Text != "fix the extends chain of the profile, then set the key" {
		t.Fatalf("the step printed with the refusal = %q; want the repair of the chain, not the step of the missing profile", own.Text)
	}

	// A loop is the other reason a chain cannot be walked; its step is the
	// same repair, and the loop is still told apart through the cause.
	f.write(t, f.global, "profiles:\n  dev:\n    extends: dev\n    env: {DEV: d}\n")
	_, err = Plan(f.scoped(true), "dev", Options{}, set("OWN", "1"))
	if !errors.Is(err, config.ErrExtendsCycle) {
		t.Fatalf("the refusal of a loop does not carry the cycle as its reason: %v", err)
	}
	hint, ok = apperr.HintOf(err)
	if !ok || hint.Text == "" || hint.Run != nil {
		t.Fatalf("the next step of the refusal of a loop = %+v, %v; want the sentence about the chain", hint, ok)
	}
}

func TestApplyRefusesWhenALayerTheLoadSkippedMayHoldASealedParent(t *testing.T) {
	f := newFixture(t)
	s := newSealer()
	sealed, err := s.Seal("TOKEN", "t")
	if err != nil {
		t.Fatal(err)
	}
	// The parent lives in the local file, which nobody allowed, so the load
	// skips it: the plan cannot see that its TOKEN is sealed, and a value
	// taken over from it would be written in plaintext without anyone
	// knowing.
	f.write(t, f.local(), "profiles:\n  base:\n    env:\n      ~TOKEN: "+sealed+"\n")
	f.write(t, f.global, "profiles:\n  dev:\n    extends: [base]\n    env: {DEV: d}\n")
	before := f.file(t, f.global)
	old := backdate(t, f.global)

	_, err = Plan(f.scoped(true), "dev", Options{}, set("TOKEN", "typed"))
	if err == nil {
		t.Fatal("Plan answered as if it saw the whole stack while a layer was skipped")
	}
	if !strings.Contains(err.Error(), "not trusted") {
		t.Fatalf("the refusal does not say what hides the parent: %v", err)
	}
	if apperr.CodeOf(err) != apperr.Config {
		t.Fatalf("the refusal's class = %v, want the config class: %v", apperr.CodeOf(err), err)
	}
	_, err = Apply(f.scoped(true), "dev", Options{Sealer: s}, set("TOKEN", "typed"))
	if err == nil {
		t.Fatal("Apply wrote while a layer was skipped")
	}
	if f.file(t, f.global) != before || !f.modTime(t, f.global).Equal(old) {
		t.Fatal("the file was touched by a refused write")
	}
}

func TestApplyLiftsAFenceAndReportsIt(t *testing.T) {
	f := newFixture(t)
	f.write(t, f.global, "profiles:\n  base:\n    env:\n      K: from-base\n  dev:\n    extends: [base]\n    unset: [K]\n")

	res, err := Apply(f.merged(), "dev", Options{}, set("K", "mine"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Unfenced, []string{"K"}) {
		t.Fatalf("Unfenced = %v, want [K]", res.Unfenced)
	}
	if !slices.Equal(res.Set, []string{"K"}) {
		t.Fatalf("Set = %v, want [K]", res.Set)
	}
	if len(res.Notes) != 1 || res.Notes[0] != (change.Note{Kind: change.FenceLifted, Key: "K"}) {
		t.Fatalf("Notes = %v, want one note about the lifted fence of K", res.Notes)
	}
	p := f.read(t, f.global, "dev")
	if len(p.Unset) != 0 {
		t.Fatalf("unset = %v, want none", p.Unset)
	}
}
