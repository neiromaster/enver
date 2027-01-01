package profiles

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/envmap"
	"github.com/neiromaster/enver/internal/model/change"
	"github.com/neiromaster/enver/internal/store"
	"github.com/neiromaster/enver/internal/workspace"
)

// Save takes a working copy a screen changed and writes it. Plan and Apply
// build their own working copy from the file and apply a list of changes; a
// screen holds one copy and changes it as the user goes, so at the end it has
// the copy and nothing else to hand over.

// copyOf is the working copy of a profile as the file holds it.
func copyOf(t *testing.T, f fixture, name string) change.Draft {
	t.Helper()
	return draftOf(name, f.read(t, f.global, name))
}

// vars builds the variables of a working copy from key-value pairs.
func vars(pairs ...string) (m envmap.Map[change.Var]) {
	for i := 0; i+1 < len(pairs); i += 2 {
		m.Set(pairs[i], change.Var{Value: pairs[i+1]})
	}
	return m
}

func TestSaveWritesTheWorkingCopy(t *testing.T) {
	f := newFixture(t)

	d := copyOf(t, f, "dev")
	if _, err := d.Apply(nil, set("NEW", "1")); err != nil {
		t.Fatal(err)
	}
	res, err := Save(f.merged(), "dev", Options{}, d)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed {
		t.Fatalf("Changed = false for a working copy that differs from the file; result %+v", res)
	}
	if res.Set == nil || strings.Join(res.Set, ",") != "NEW" {
		t.Fatalf("Set = %v, want [NEW]", res.Set)
	}
	if got := f.read(t, f.global, "dev").Env["NEW"]; got != "1" {
		t.Fatalf("NEW = %q in the file, want \"1\"", got)
	}
}

func TestSaveLeavesTheFileAloneWhenTheWorkingCopyIsTheFile(t *testing.T) {
	f := newFixture(t)
	old := backdate(t, f.global)

	res, err := Save(f.merged(), "dev", Options{}, copyOf(t, f, "dev"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Changed {
		t.Fatalf("Changed = true for the working copy as the file holds it; result %+v", res)
	}
	if got := f.modTime(t, f.global); !got.Equal(old) {
		t.Fatalf("the file was rewritten: modtime %v, want %v", got, old)
	}
	if f.file(t, f.global) != globalConfig {
		t.Fatal("the file's bytes changed under a working copy that repeats the file")
	}
}

// A working copy that added and removed the same key is the file again: the
// save says so and writes nothing.
func TestSaveCountsWhatTheCopyHoldsNotWhatWasDoneToIt(t *testing.T) {
	f := newFixture(t)
	old := backdate(t, f.global)

	d := copyOf(t, f, "dev")
	if _, err := d.Apply(nil, set("NEW", "1"), change.DeleteVar{Key: "NEW"}, set("DEV", "d")); err != nil {
		t.Fatal(err)
	}
	res, err := Save(f.merged(), "dev", Options{}, d)
	if err != nil {
		t.Fatal(err)
	}
	if res.Changed {
		t.Fatalf("Changed = true for a working copy that is the file; result %+v", res)
	}
	if got := f.modTime(t, f.global); !got.Equal(old) {
		t.Fatalf("the file was rewritten: modtime %v, want %v", got, old)
	}
}

// The operations never leave a copy setting and unsetting one key, so Apply
// does not have to ask. A copy from outside may be anything: the save asks.
func TestSaveRefusesACopyThatSetsAndUnsetsAKey(t *testing.T) {
	f := newFixture(t)
	before := f.file(t, f.global)

	d := copyOf(t, f, "dev")
	d.Unset = append(d.Unset, "DEV")
	res, err := Save(f.merged(), "dev", Options{}, d)
	if err == nil {
		t.Fatal("Save wrote a copy that both sets and unsets a key")
	}
	if !strings.Contains(err.Error(), `profile "dev" both sets and unsets "DEV"; keep one`) {
		t.Fatalf("the refusal says %q", err)
	}
	if !reflect.ValueOf(res).IsZero() {
		t.Fatalf("a refused save answered a result: %+v", res)
	}
	if f.file(t, f.global) != before {
		t.Fatal("the refused save touched the file")
	}
}

func TestSaveRefusesAnEmptyCopy(t *testing.T) {
	f := newFixture(t)
	before := f.file(t, f.global)

	res, err := Save(f.merged(), "dev", Options{}, change.Draft{Name: "dev"})
	if err == nil {
		t.Fatal("Save wrote a profile without a variable, a parent or a fence")
	}
	if !strings.Contains(err.Error(), "a profile needs at least one env var, an extends, or an unset") {
		t.Fatalf("the refusal says %q", err)
	}
	if !reflect.ValueOf(res).IsZero() {
		t.Fatalf("a refused save answered a result: %+v", res)
	}
	if f.file(t, f.global) != before {
		t.Fatal("the refused save touched the file")
	}
}

// The check of a new key on a chain that cannot be walked is the save's as
// much as the plan's: the copy does not say where a key came from.
func TestSaveRefusesANewKeyWhileTheChainCannotBeWalked(t *testing.T) {
	f := newFixture(t)
	f.write(t, f.global, "profiles:\n  dev:\n    extends: [ghost]\n    env:\n      DEV: d\n")
	before := f.file(t, f.global)

	d := copyOf(t, f, "dev")
	d.Env.Set("NEW", change.Var{Value: "1"})
	res, err := Save(f.merged(), "dev", Options{}, d)
	if err == nil {
		t.Fatal("Save wrote a new key into a profile whose chain cannot be walked")
	}
	if !strings.Contains(err.Error(), "cannot set NEW in dev: its extends chain cannot be walked") {
		t.Fatalf("the refusal says %q", err)
	}
	if !reflect.ValueOf(res).IsZero() {
		t.Fatalf("a refused save answered a result: %+v", res)
	}
	if apperr.CodeOf(err) != apperr.Config {
		t.Fatalf("the refusal's class = %v, want the config class: %v", apperr.CodeOf(err), err)
	}
	if f.file(t, f.global) != before {
		t.Fatal("the refused save touched the file")
	}
}

// A key the file already held is not new: on the same chain the save takes it.
func TestSaveTakesAKeyTheFileHeldWhileTheChainCannotBeWalked(t *testing.T) {
	f := newFixture(t)
	f.write(t, f.global, "profiles:\n  dev:\n    extends: [ghost]\n    env:\n      DEV: d\n")

	d := copyOf(t, f, "dev")
	d.Env.Set("DEV", change.Var{Value: "changed"})
	res, err := Save(f.merged(), "dev", Options{}, d)
	if err != nil {
		t.Fatalf("a key the file held was refused: %v", err)
	}
	if strings.Join(res.Set, ",") != "DEV" {
		t.Fatalf("Set = %v, want [DEV]", res.Set)
	}
	if got := f.read(t, f.global, "dev").Env["DEV"]; got != "changed" {
		t.Fatalf("DEV = %q in the file, want \"changed\"", got)
	}
}

// The invariant of encryption is the save's as well: a value the file stores
// sealed, handed over in plaintext, is sealed under a sealer and refused
// without one.
func TestSaveSealsASealedValueHandedOverInPlaintext(t *testing.T) {
	f := newFixture(t)
	f.write(t, f.global, "profiles:\n  dev:\n    env:\n      ~TOKEN: plain\n")
	s := withSealed(t, f, "dev", "TOKEN", "plain")

	d := copyOf(t, f, "dev")
	v, _ := d.Env.Get("TOKEN")
	v.Value = "edited"
	d.Env.Set("TOKEN", v)

	res, err := Save(f.merged(), "dev", Options{Sealer: s}, d)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(res.Sealed, ",") != "TOKEN" {
		t.Fatalf("Sealed = %v, want [TOKEN]", res.Sealed)
	}
	sealed := f.read(t, f.global, "dev").Env["TOKEN"]
	if plain, err := s.open("TOKEN", sealed); err != nil || plain != "edited" {
		t.Fatalf("TOKEN in the file does not read back as \"edited\": %q, %v", sealed, err)
	}
	if strings.Contains(f.file(t, f.global), "edited") {
		t.Fatal("the edited plaintext reached the file")
	}
}

func TestSaveRefusesASealedValueInPlaintextWithoutASealer(t *testing.T) {
	f := newFixture(t)
	f.write(t, f.global, "profiles:\n  dev:\n    env:\n      ~TOKEN: plain\n")
	withSealed(t, f, "dev", "TOKEN", "plain")
	before := f.file(t, f.global)

	d := copyOf(t, f, "dev")
	v, _ := d.Env.Get("TOKEN")
	v.Value = "edited"
	d.Env.Set("TOKEN", v)

	_, err := Save(f.merged(), "dev", Options{}, d)
	if err == nil {
		t.Fatal("Save wrote a sealed value in plaintext")
	}
	if !strings.Contains(err.Error(), "refusing to write TOKEN in plaintext: no key is available") {
		t.Fatalf("the refusal says %q", err)
	}
	if apperr.CodeOf(err) != apperr.Key {
		t.Fatalf("the refusal's class = %v, want the key class: %v", apperr.CodeOf(err), err)
	}
	if f.file(t, f.global) != before {
		t.Fatal("the refused save touched the file")
	}
}

// Seal is the caller's decision: with a sealer and Seal set, a marked value in
// plaintext is sealed, and that alone is a change the file has to receive.
func TestSaveSealsAMarkedValueWhenAsked(t *testing.T) {
	f := newFixture(t)
	f.write(t, f.global, "profiles:\n  dev:\n    env:\n      ~TOKEN: t\n")
	s := newSealer()

	res, err := Save(f.merged(), "dev", Options{Seal: true, Sealer: s}, copyOf(t, f, "dev"))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed || strings.Join(res.Sealed, ",") != "TOKEN" {
		t.Fatalf("a marked value was not sealed when asked; result %+v", res)
	}
	if strings.Contains(f.file(t, f.global), "~TOKEN: t\n") {
		t.Fatal("the marked value is still in plaintext in the file")
	}
}

// Without a key there is nothing to seal with: a marked value typed in
// plaintext is written as it stands and the save does not fail.
func TestSaveLeavesAMarkedValueInPlaintextWithoutAKey(t *testing.T) {
	f := newFixture(t)
	f.write(t, f.global, "profiles:\n  dev:\n    env:\n      DEV: d\n")

	d := copyOf(t, f, "dev")
	if _, err := d.Apply(nil, set("TOKEN", "typed"), change.Mark{Key: "TOKEN", Marked: true}); err != nil {
		t.Fatal(err)
	}
	res, err := Save(f.merged(), "dev", Options{Seal: true}, d)
	if err != nil {
		t.Fatalf("a marked value without a key failed the save: %v", err)
	}
	if !res.Changed || len(res.Sealed) != 0 {
		t.Fatalf("the save without a key: result %+v", res)
	}
	if !strings.Contains(f.file(t, f.global), "~TOKEN: typed\n") {
		t.Fatalf("the marked value is not in the file in plaintext:\n%s", f.file(t, f.global))
	}
}

// A value sealed on the way to the file is a change of the file, even when
// the edit repeats what the file says: otherwise the plaintext would stay on
// disk while the result names the key as sealed. Plan answers the same.
func TestApplyCountsASealedValueAsAChange(t *testing.T) {
	f := newFixture(t)
	f.write(t, f.global, "profiles:\n  dev:\n    env:\n      ~TOKEN: t\n")
	s := newSealer()

	plan, err := Plan(f.merged(), "dev", Options{Seal: true, Sealer: s}, set("TOKEN", "t"))
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Changed || !slices.Equal(plan.Sealed, []string{"TOKEN"}) {
		t.Fatalf("Plan: result %+v; want Changed with TOKEN sealed", plan)
	}
	res, err := Apply(f.merged(), "dev", Options{Seal: true, Sealer: s}, set("TOKEN", "t"))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed || !slices.Equal(res.Sealed, []string{"TOKEN"}) {
		t.Fatalf("Apply: result %+v; want Changed with TOKEN sealed", res)
	}
	if plain, err := s.open("TOKEN", f.read(t, f.global, "dev").Env["TOKEN"]); err != nil || plain != "t" {
		t.Fatalf("TOKEN in the file is not the sealed value; opened %q, %v", plain, err)
	}
}

// The save answers where it wrote and whether the profile is new, as Apply
// does.
func TestSaveNamesTheLayerAndACreatedProfile(t *testing.T) {
	f := newFixture(t)

	created, err := Save(f.scoped(true), "fresh", Options{}, change.Draft{Name: "fresh", Env: vars("A", "1")})
	if err != nil {
		t.Fatal(err)
	}
	if !created.Created || created.Layer != "global" {
		t.Fatalf("a new profile: result %+v", created)
	}
	if f.read(t, f.global, "fresh").Env["A"] != "1" {
		t.Fatal("the new profile is not in the file")
	}

	kept, err := Save(f.merged(), "dev", Options{}, copyOf(t, f, "dev"))
	if err != nil {
		t.Fatal(err)
	}
	if kept.Created {
		t.Fatalf("an existing profile answered Created = true; result %+v", kept)
	}
	if kept.Layer != "global" {
		t.Fatalf("Layer = %q, want global", kept.Layer)
	}
}

// A copy of a name other than the one asked for is not written under the name
// asked for.
func TestSaveRefusesACopyOfAnotherProfile(t *testing.T) {
	f := newFixture(t)
	before := f.file(t, f.global)

	_, err := Save(f.merged(), "dev", Options{}, copyOf(t, f, "base"))
	if err == nil {
		t.Fatal("Save wrote the working copy of base under the name dev")
	}
	if f.file(t, f.global) != before {
		t.Fatal("the refused save touched the file")
	}
}

// A comment the screen cleared is a change of the file like another one: the
// value, the mark and the fences stay as they were, and the comment is gone.
func TestSaveWritesAClearedComment(t *testing.T) {
	f := newFixture(t)
	f.write(t, f.global, "profiles:\n  dev:\n    extends: [base]\n    env:\n      # the dev one\n      DEV: d\n")

	d := copyOf(t, f, "dev")
	if _, err := d.Apply(nil, change.ClearComment{Key: "DEV"}); err != nil {
		t.Fatal(err)
	}
	res, err := Save(f.merged(), "dev", Options{}, d)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed {
		t.Fatalf("Changed = false for a copy whose comment the file still holds; result %+v", res)
	}
	p := f.read(t, f.global, "dev")
	if p.Env["DEV"] != "d" || len(p.Extends) != 1 {
		t.Fatalf("the cleared comment took more than the comment: %+v", p)
	}
	if _, has := p.Comments["DEV"]; has || strings.Contains(f.file(t, f.global), "the dev one") {
		t.Fatalf("the comment is still in the file:\n%s", f.file(t, f.global))
	}
}

// A copy that cleared the comment of a key that had none says what the file
// says: nothing is written.
func TestSaveLeavesTheFileAloneWhenAClearedCommentWasNotThere(t *testing.T) {
	f := newFixture(t)
	old := backdate(t, f.global)

	d := copyOf(t, f, "dev")
	if _, err := d.Apply(nil, change.ClearComment{Key: "DEV"}); err != nil {
		t.Fatal(err)
	}
	res, err := Save(f.merged(), "dev", Options{}, d)
	if err != nil {
		t.Fatal(err)
	}
	if res.Changed {
		t.Fatalf("Changed = true for the working copy as the file holds it; result %+v", res)
	}
	if got := f.modTime(t, f.global); !got.Equal(old) {
		t.Fatalf("the file was rewritten: modtime %v, want %v", got, old)
	}
}

func TestSaveRestrictedDraft(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snapshot.yaml")
	if err := os.WriteFile(path, []byte("sealed: 1\nprofiles: {p: {env: {H: $Z}, restricted: {team: [H]}}, other: {env: {~Z: dummy}}}"), 0600); err != nil {
		t.Fatal(err)
	}
	ws := workspace.Describe(workspace.Flags{File: path})
	o, err := Open(ws, "p", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = o.Draft.Apply(&o.Context, set("H", "x$Z")); err != nil {
		t.Fatal(err)
	}
	if _, err = Save(ws, "p", Options{Version: o.Version}, o.Draft); err != nil {
		t.Fatal(err)
	}
	v, err := config.LoadStack("", false, path)
	if err != nil {
		t.Fatal(err)
	}
	r, err := v.Resolve([]string{"p", "other"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = config.ExpandResolved(r, nil); err == nil {
		t.Fatal("saved expression lost restriction")
	}
}

func TestSaveRejectsStaleDraft(t *testing.T) {
	f := newFixture(t)
	f.write(t, f.global, "profiles: {dev: {env: {A: old}}}\n")
	ws := f.scoped(true)
	first, err := Open(ws, "dev", Options{})
	if err != nil {
		t.Fatal(err)
	}
	second, err := Open(ws, "dev", Options{})
	if err != nil {
		t.Fatal(err)
	}
	first.Draft.Env.Set("B", change.Var{Value: "added"})
	second.Draft.Env.Set("A", change.Var{Value: "edited"})
	saved := make(chan error, 1)
	go func() {
		_, e := Save(ws, "dev", Options{Version: first.Version}, first.Draft)
		saved <- e
	}()
	if err = <-saved; err != nil {
		t.Fatal(err)
	}
	fresh, err := os.ReadFile(f.global)
	if err != nil {
		t.Fatal(err)
	}
	if f.read(t, f.global, "dev").Env["B"] != "added" {
		t.Fatal("first write missing")
	}
	_, err = Save(ws, "dev", Options{Version: second.Version}, second.Draft)
	got, readErr := os.ReadFile(f.global)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if err == nil || !bytes.Equal(got, fresh) {
		t.Fatal("stale write was not refused")
	}
}

func TestSaveRejectsPresenceChange(t *testing.T) {
	for _, absent := range []bool{false, true} {
		f := newFixture(t)
		ws := f.scoped(true)
		if absent {
			if err := os.Remove(f.global); err != nil {
				t.Fatal(err)
			}
		}
		o, err := Open(ws, "fresh", Options{})
		if err != nil {
			t.Fatal(err)
		}
		o.Draft.Env = vars("A", "edited")
		if absent {
			f.write(t, f.global, "")
		} else if err := os.Remove(f.global); err != nil {
			t.Fatal(err)
		}
		_, err = Save(ws, "fresh", Options{Version: o.Version}, o.Draft)
		got, readErr := os.ReadFile(f.global)
		if err == nil || len(got) != 0 || (absent && readErr != nil) || (!absent && !os.IsNotExist(readErr)) {
			t.Errorf("stale add after presence change (initially absent: %t)", absent)
		}
	}
}

func TestSaveRejectsTrustedReplacement(t *testing.T) {
	f := newFixture(t)
	ws := f.scoped(false)
	if err := config.WriteDocument(f.local(), []byte("profiles: {dev: {env: {A: old}}}")); err != nil {
		t.Fatal(err)
	}
	o, err := Open(ws, "dev", Options{})
	if err != nil {
		t.Fatal(err)
	}
	o.Draft.Env = vars("A", "edited")
	fresh := []byte("profiles: {dev: {env: {A: new}}}")
	if err = config.WriteDocument(f.local(), fresh); err != nil {
		t.Fatal(err)
	}
	trust := store.DefaultTrust().Path
	before, err := os.ReadFile(trust)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Save(ws, "dev", Options{Version: o.Version}, o.Draft)
	got, e := os.ReadFile(f.local())
	after, e2 := os.ReadFile(trust)
	if err == nil || e != nil || e2 != nil || !bytes.Equal(got, fresh) || !bytes.Equal(before, after) {
		t.Fatal("stale save changed trusted replacement or trust")
	}
}

func TestSaveReportsTrustFailureAfterWrite(t *testing.T) {
	f := newFixture(t)
	if err := os.MkdirAll(store.DefaultTrust().Path, 0700); err != nil {
		t.Fatal(err)
	}
	data := []byte("profiles: {dev: {env: {A: new}}}")
	err := config.WriteDocument(f.local(), data)
	got, e := os.ReadFile(f.local())
	if err == nil || !strings.Contains(err.Error(), "saved") || !strings.Contains(err.Error(), "trust") || e != nil || !bytes.Equal(data, got) {
		t.Fatal("missing partial success report after trust failure")
	}
}

func TestSaveChecksVersionAtReplacement(t *testing.T) {
	f := newFixture(t)
	o, err := Open(f.scoped(true), "dev", Options{})
	if err != nil {
		t.Fatal(err)
	}
	fresh := []byte("profiles: {dev: {env: {B: added}}}")
	if err = config.WriteDocument(f.global, fresh); err != nil {
		t.Fatal(err)
	}
	err = config.WriteProfileAt(f.global, "dev", config.Profile{Env: map[string]string{"A": "edited"}}, false, false, o.Version)
	got, readErr := os.ReadFile(f.global)
	if err == nil || !strings.Contains(err.Error(), "changed") || readErr != nil || !bytes.Equal(got, fresh) {
		t.Fatal("write boundary missed the newer document")
	}
}

func TestSaveConcurrentFirstWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "config.yaml")
	alias := path
	if runtime.GOOS != "windows" {
		alias = filepath.Join(dir, "alias.yaml")
		if err := os.Symlink(filepath.Join("nested", "config.yaml"), alias); err != nil {
			t.Fatal(err)
		}
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, target := range []string{alias, path} {
		_, version, err := config.ReadDocument(target)
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			<-start
			results <- config.WriteDocumentAt(target, []byte("profiles: {p: {env: {A: new}}}"), version)
		}()
	}
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatal("opening created the directory")
	}
	close(start)
	first, second := <-results, <-results
	if first == nil {
		first, second = second, first
	}
	if first == nil || !strings.Contains(first.Error(), "changed") || second != nil {
		t.Fatal("expected one successful creation and one conflict")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	if alias != path {
		if _, err := os.Readlink(alias); err != nil {
			t.Fatal("write replaced the link")
		}
	}
}

func TestSaveRejectsDifferentTargetWithSameBytes(t *testing.T) {
	f := newFixture(t)
	o, err := Open(f.scoped(true), "dev", Options{})
	if err != nil {
		t.Fatal(err)
	}
	o.Draft.Env = vars("A", "edited")
	other := filepath.Join(f.dir, "other.yaml")
	f.write(t, other, globalConfig)
	ws := workspace.Describe(workspace.Flags{File: other})
	_, err = Save(ws, "dev", Options{Version: o.Version}, o.Draft)
	if err == nil || f.file(t, other) != globalConfig {
		t.Fatal("working copy was applied to a different file")
	}
}

func TestSaveChecksVersionBeforeParsingTree(t *testing.T) {
	for _, op := range []string{"write", "delete"} {
		t.Run(op, func(t *testing.T) {
			f := newFixture(t)
			o, err := Open(f.scoped(true), "dev", Options{})
			if err != nil {
				t.Fatal(err)
			}
			// A parse error would show that unchecked bytes reached the tree builder.
			const transient = "profiles: ["
			f.write(t, f.global, transient)
			if op == "write" {
				err = config.WriteProfileAt(f.global, "dev", config.Profile{}, false, false, o.Version)
			} else {
				err = config.DeleteProfileAt(f.global, "dev", o.Version)
			}
			if err == nil || !strings.Contains(err.Error(), "changed since it was opened") || f.file(t, f.global) != transient {
				t.Fatal("expected conflict before parsing the changed tree")
			}
		})
	}
}
