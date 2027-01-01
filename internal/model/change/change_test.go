package change

import (
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/envmap"
	"github.com/neiromaster/enver/internal/envname"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/resolve"
)

// The fixture behind the rules: base holds a plain, a shared and a marked
// variable; dev extends it and holds one of its own.
var fixtureBase = model.Profile{Env: envmap.FromMap(map[string]model.EnvEntry{
	"BASE":   {Value: "b", Comment: "the base"},
	"K":      {Value: "k"},
	"~TOKEN": {Value: "t"},
})}

// context returns the stack the fixture stands for: what a draft inherits
// from the copies below it, and the chain its extends would walk.
func context() *Context {
	return &Context{
		Inherited: func(d *Draft) (*Inherited, error) {
			in := &Inherited{}
			for name, entry := range fixtureBase.Env.All() {
				key, marked := envname.SplitMarked(name)
				if unsetHas(d.Unset, key) {
					continue
				}
				in.Vars.Set(key, Var{Value: entry.Value, Marked: marked, Comment: entry.Comment})
			}
			return in, nil
		},
		Parents: func(d *Draft) ([]model.ProfileName, error) {
			return walkParents(d.Name, d.Extends)
		},
	}
}

// links is the fixture's extends wiring, read as "the profile holds its
// parents".
var links = map[model.ProfileName][]model.ProfileName{
	"base": nil,
	"dev":  {"base"},
	"b":    {"dev"},
}

// walkParents follows extends from the draft and names the loop when the
// chain comes back to a profile it already passed.
func walkParents(self model.ProfileName, extends []model.ProfileName) ([]model.ProfileName, error) {
	path := []model.ProfileName{self}
	for next := range slices.Values(extends) {
		for {
			if i := slices.Index(path, next); i >= 0 {
				return nil, fmt.Errorf("%w: %s", resolve.ErrCycle, joinNames(append(slices.Clone(path[i:]), next)))
			}
			path = append(path, next)
			parents := links[next]
			if len(parents) == 0 {
				break
			}
			next = parents[0]
		}
	}
	return path[1:], nil
}

func joinNames(names []model.ProfileName) string {
	parts := make([]string, len(names))
	for i, n := range names {
		parts[i] = string(n)
	}
	return strings.Join(parts, " -> ")
}

// devDraft is the working copy of dev as the file holds it.
func devDraft() Draft {
	d := Draft{Name: "dev", Extends: []model.ProfileName{"base"}}
	d.Env.Set("DEV", Var{Value: "d"})
	return d
}

func draftVars(d Draft) map[string]Var {
	out := map[string]Var{}
	for k, v := range d.Env.All() {
		out[k] = v
	}
	return out
}

func apply(t *testing.T, d *Draft, changes ...Change) []Note {
	t.Helper()
	notes, err := d.Apply(context(), changes...)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	return notes
}

func TestSetVarAppendsANewVariable(t *testing.T) {
	d := devDraft()
	apply(t, &d, SetVar{Key: "A", Value: "1"})
	if _, ok := d.Env.Get("A"); !ok {
		t.Fatal("A is not set")
	}
	keys := []string{}
	for k := range d.Env.All() {
		keys = append(keys, k)
	}
	if want := []string{"DEV", "A"}; !reflect.DeepEqual(keys, want) {
		t.Fatalf("order %v, want %v", keys, want)
	}
	if v, _ := d.Env.Get("A"); v != (Var{Value: "1"}) {
		t.Fatalf("A = %+v, want a plain entry", v)
	}
}

func TestSetVarOverridesAnInheritedVariable(t *testing.T) {
	d := devDraft()
	apply(t, &d, SetVar{Key: "BASE", Value: "x"})
	v, _ := d.Env.Get("BASE")
	if v.Value != "x" || v.Marked || v.Comment != "the base" {
		t.Fatalf("BASE = %+v, want x, unmarked, with the parent's comment", v)
	}
}

func TestSetVarKeepsTheInheritedMarkAndSealed(t *testing.T) {
	ctx := *context()
	inheritSealed := ctx.Inherited
	ctx.Inherited = func(d *Draft) (*Inherited, error) {
		in, err := inheritSealed(d)
		if err != nil {
			return nil, err
		}
		if v, ok := in.Vars.Get("TOKEN"); ok {
			v.Sealed = true
			in.Vars.Set("TOKEN", v)
		}
		return in, nil
	}
	for _, sealed := range []bool{false, true} {
		d := devDraft()
		if sealed {
			if _, err := d.Apply(&ctx, SetVar{Key: "TOKEN", Value: "x"}); err != nil {
				t.Fatal(err)
			}
		} else {
			apply(t, &d, SetVar{Key: "TOKEN", Value: "x"})
		}
		v, _ := d.Env.Get("TOKEN")
		if v.Value != "x" || !v.Marked || v.Sealed != sealed {
			t.Fatalf("sealed %v: TOKEN = %+v, want the inherited mark and sealed %v", sealed, v, sealed)
		}
	}
}

func TestSettingAFencedKeyLiftsTheFence(t *testing.T) {
	d := devDraft()
	apply(t, &d, Fence{Key: "A"})
	notes := apply(t, &d, SetVar{Key: "A", Value: "1"})
	if _, ok := d.Env.Get("A"); !ok || unsetHas(d.Unset, "A") {
		t.Fatalf("A = %v, unset = %v; want A defined and not fenced", draftVars(d), d.Unset)
	}
	if want := []Note{{Kind: FenceLifted, Key: "A"}}; !reflect.DeepEqual(notes, want) {
		t.Fatalf("notes = %+v, want %+v", notes, want)
	}
}

func TestFencingADefinedKeyIsAConflict(t *testing.T) {
	d := devDraft()
	before := draftVars(d)
	_, err := d.Apply(context(), Fence{Key: "DEV"})
	var conflict *Conflict
	if !errors.As(err, &conflict) || conflict.Key != "DEV" {
		t.Fatalf("err = %v, want a conflict on DEV", err)
	}
	if !reflect.DeepEqual(draftVars(d), before) || len(d.Unset) != 0 {
		t.Fatalf("a refused fence changed the draft: %v %v", draftVars(d), d.Unset)
	}
}

func TestFenceAfterDelete(t *testing.T) {
	d := devDraft()
	apply(t, &d, DeleteVar{Key: "DEV"}, Fence{Key: "DEV"})
	if d.Env.Has("DEV") || !reflect.DeepEqual(d.Unset, []string{"DEV"}) {
		t.Fatalf("DEV defined %v, unset %v", d.Env.Has("DEV"), d.Unset)
	}
}

func TestDeleteReturnsTheInheritedValue(t *testing.T) {
	d := devDraft()
	ctx := context()
	apply(t, &d, SetVar{Key: "BASE", Value: "x"})
	apply(t, &d, DeleteVar{Key: "BASE"})
	in, err := ctx.Inherited(&d)
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := in.Vars.Get("BASE"); !ok || v.Value != "b" {
		t.Fatalf("BASE inherited = %+v %v, want b", v, ok)
	}
}

func TestValidateRejectsAKeyBothSetAndUnset(t *testing.T) {
	d := devDraft()
	d.Env.Set("BASE", Var{Value: "x"})
	d.Unset = []string{"BASE"}
	err := d.Validate(context())
	if err == nil || err.Error() != `profile "dev" both sets and unsets "BASE"; keep one` {
		t.Fatalf("Validate = %v", err)
	}
	apply(t, &d, DeleteVar{Key: "BASE"})
	if err := d.Validate(context()); err != nil {
		t.Fatalf("after the delete: %v; unset = %v", err, d.Unset)
	}
	if !reflect.DeepEqual(d.Unset, []string{"BASE"}) {
		t.Fatalf("the delete removed the fence: %v", d.Unset)
	}
}

func TestMarkMaterializesAnInheritedVariable(t *testing.T) {
	d := devDraft()
	apply(t, &d, Mark{Key: "BASE", Marked: true})
	v, _ := d.Env.Get("BASE")
	if want := (Var{Value: "b", Marked: true, Comment: "the base"}); v != want {
		t.Fatalf("BASE = %+v, want %+v", v, want)
	}
}

func TestUnmarkNeedsAnOwnEntry(t *testing.T) {
	d := devDraft()
	_, err := d.Apply(context(), Mark{Key: "BASE", Marked: false})
	if err == nil || err.Error() != "dev does not define BASE" {
		t.Fatalf("Mark = %v", err)
	}
}

func TestSetVarKeepsTheMarkAlreadyInEffect(t *testing.T) {
	d := devDraft()
	apply(t, &d, SetVar{Key: "TOKEN", Value: "x"})
	if v, _ := d.Env.Get("TOKEN"); !v.Marked {
		t.Fatalf("adding an inherited marked key dropped the mark: %+v", v)
	}
	apply(t, &d, SetVar{Key: "A", Value: "1"})
	apply(t, &d, SetVar{Key: "A", Value: "2"})
	if v, _ := d.Env.Get("A"); v.Marked {
		t.Fatalf("an unmarked key gained a mark: %+v", v)
	}
	apply(t, &d, SetVar{Key: "A", Value: "2", Marked: boolPtr(true)})
	apply(t, &d, SetVar{Key: "A", Value: "3"})
	if v, _ := d.Env.Get("A"); !v.Marked {
		t.Fatalf("a replaced marked key lost the mark: %+v", v)
	}
}

func TestSetVarWithAnExplicitMark(t *testing.T) {
	d := devDraft()
	apply(t, &d, SetVar{Key: "TOKEN", Value: "x", Marked: boolPtr(false)})
	if v, _ := d.Env.Get("TOKEN"); v.Marked {
		t.Fatalf("the explicit unmark was ignored: %+v", v)
	}
}

func TestOneVariableOneEntry(t *testing.T) {
	d := Draft{Name: "p"}
	apply(t, &d, SetVar{Key: "PATH", Value: "/usr/bin"})
	apply(t, &d, SetVar{Key: "path", Value: "1"})
	v, ok := d.Env.Get("PATH")
	if runtime.GOOS == "windows" {
		if d.Env.Len() != 1 || !ok || v.Value != "1" {
			t.Fatalf("windows: %d entries, PATH = %+v %v; want one replaced entry", d.Env.Len(), v, ok)
		}
		return
	}
	if d.Env.Len() != 2 || v.Value != "/usr/bin" {
		t.Fatalf("%s: %d entries, PATH = %+v; want two variables", runtime.GOOS, d.Env.Len(), v)
	}
}

func TestSetExtendsRefusesACycle(t *testing.T) {
	for _, tt := range []struct {
		what    string
		extends []model.ProfileName
	}{
		{"itself", []model.ProfileName{"dev"}},
		{"a profile that extends this one", []model.ProfileName{"b"}},
	} {
		d := Draft{Name: "dev"}
		_, err := d.Apply(context(), SetExtends{Parents: tt.extends})
		if err == nil || !strings.Contains(err.Error(), "extends cycle") {
			t.Fatalf("%s: SetExtends = %v, want a cycle error", tt.what, err)
		}
		if !errors.Is(err, resolve.ErrCycle) {
			t.Fatalf("%s: the cycle is not recognised through errors.Is: %v", tt.what, err)
		}
		if len(d.Extends) != 0 {
			t.Fatalf("%s: a refused extends changed the draft: %v", tt.what, d.Extends)
		}
	}
}

func TestSetExtendsSetsAndClears(t *testing.T) {
	d := devDraft()
	apply(t, &d, SetExtends{Parents: []model.ProfileName{"other"}})
	if !reflect.DeepEqual(d.Extends, []model.ProfileName{"other"}) {
		t.Fatalf("extends = %v", d.Extends)
	}
	apply(t, &d, SetExtends{})
	if len(d.Extends) != 0 {
		t.Fatalf("an empty list must clear extends, got %v", d.Extends)
	}
}

func TestSetExtendsRefusesAnInvalidParent(t *testing.T) {
	d := Draft{Name: "dev"}
	if _, err := d.Apply(context(), SetExtends{Parents: []model.ProfileName{"bad name"}}); err == nil {
		t.Fatal("an invalid parent name was accepted")
	}
}

func TestValidateRefusesAnEmptyProfile(t *testing.T) {
	d := devDraft()
	d.Extends = nil
	apply(t, &d, DeleteVar{Key: "DEV"})
	err := d.Validate(nil)
	if err == nil || err.Error() != "a profile needs at least one env var, an extends, or an unset" {
		t.Fatalf("Validate = %v", err)
	}
	// A profile that only fences a key holds something.
	d = Draft{Name: "dev"}
	apply(t, &d, Fence{Key: "K"})
	if err := d.Validate(nil); err != nil {
		t.Fatalf("a profile with only an unset: %v", err)
	}
}

func TestInvalidKeyNames(t *testing.T) {
	for _, key := range []string{"A B", "~A", "", "1A"} {
		d := devDraft()
		if _, err := d.Apply(context(), SetVar{Key: key, Value: "1"}); err == nil || !strings.Contains(err.Error(), "invalid env key name") {
			t.Fatalf("SetVar{%q} = %v, want an invalid name error", key, err)
		}
		if d.Env.Len() != 1 {
			t.Fatalf("SetVar{%q} changed the draft", key)
		}
	}
}

func TestUnfenceNeedsAFence(t *testing.T) {
	d := devDraft()
	_, err := d.Apply(context(), Unfence{Key: "NOPE"})
	if err == nil || err.Error() != "dev does not unset NOPE" {
		t.Fatalf("Unfence = %v", err)
	}
	apply(t, &d, Fence{Key: "K"}, Unfence{Key: "K"})
	if len(d.Unset) != 0 {
		t.Fatalf("unset = %v, want it empty", d.Unset)
	}
}

func TestDeleteNeedsAnOwnEntry(t *testing.T) {
	d := devDraft()
	_, err := d.Apply(context(), DeleteVar{Key: "NOPE"})
	if err == nil || err.Error() != "dev does not define NOPE" {
		t.Fatalf("DeleteVar = %v", err)
	}
}

func TestOperationsWorkWithoutAStack(t *testing.T) {
	d := Draft{Name: "p"}
	apply(t, &d, SetVar{Key: "A", Value: "1"}, Fence{Key: "B"}, Unfence{Key: "B"}, DeleteVar{Key: "A"}, SetVar{Key: "A", Value: "1"}, SetExtends{})
	if err := d.Validate(nil); err != nil {
		t.Fatalf("Validate without a stack: %v", err)
	}
}

func TestKeyNamesAreTrimmed(t *testing.T) {
	d := devDraft()
	apply(t, &d, SetVar{Key: " A ", Value: "1"})
	if !d.Env.Has("A") {
		t.Fatalf("the key was not trimmed: %v", draftVars(d))
	}
}

func TestFailedChangesLeaveTheDraftUnchanged(t *testing.T) {
	d := devDraft()
	before := draftVars(d)
	_, err := d.Apply(context(), SetVar{Key: "A", Value: "1"}, DeleteVar{Key: "NOPE"})
	if err == nil {
		t.Fatal("the second change should fail")
	}
	if !reflect.DeepEqual(draftVars(d), before) {
		t.Fatalf("a failed change left its mark: %v", draftVars(d))
	}
}

// A stack that cannot answer fails the operation that asked it, and the draft
// keeps its own entry, its comment and its sealed flag.
func TestAFailingStackLeavesTheDraftUnchanged(t *testing.T) {
	ctx := Context{Inherited: func(*Draft) (*Inherited, error) {
		return nil, errors.New("cannot load the config")
	}}
	d := devDraft()
	apply(t, &d, SetVar{Key: "TOKEN", Value: "x", Comment: "mine", Marked: boolPtr(false)})
	d.Env.Set("TOKEN", Var{Value: "x", Comment: "mine", Sealed: true})
	before := draftVars(d)
	for _, c := range []Change{SetVar{Key: "TOKEN", Value: "y"}, Mark{Key: "BASE", Marked: true}} {
		if _, err := d.Apply(&ctx, c); err == nil || err.Error() != "cannot load the config" {
			t.Fatalf("%T: err = %v, want the stack's failure", c, err)
		}
	}
	if !reflect.DeepEqual(draftVars(d), before) {
		t.Fatalf("a failed stack changed the draft: %v", draftVars(d))
	}
}

func TestSetVarKeepsWhatTheOwnEntryHolds(t *testing.T) {
	d := devDraft()
	d.Env.Set("TOKEN", Var{Value: "old", Comment: "mine", Sealed: true})
	apply(t, &d, SetVar{Key: "TOKEN", Value: "new"})
	if v, _ := d.Env.Get("TOKEN"); v != (Var{Value: "new", Comment: "mine", Sealed: true}) {
		t.Fatalf("TOKEN = %+v, want the new value with the old comment and sealed flag", v)
	}
	apply(t, &d, SetVar{Key: "TOKEN", Value: "newer", Comment: "theirs"})
	if v, _ := d.Env.Get("TOKEN"); v.Comment != "theirs" {
		t.Fatalf("an explicit comment was not set: %+v", v)
	}
}

// Replacing an entry that has no comment of its own must not pull in the
// comment of the copy below: the profile's entry stays as bare as it was.
func TestReplacingABareOwnEntryDoesNotInheritAComment(t *testing.T) {
	d := devDraft()
	d.Env.Set("BASE", Var{Value: "mine"})
	apply(t, &d, SetVar{Key: "BASE", Value: "newer"})
	if v, _ := d.Env.Get("BASE"); v != (Var{Value: "newer"}) {
		t.Fatalf("BASE = %+v, want the new value with no comment", v)
	}
}

// A file can hold a key the profile both sets and unsets. Marking that key
// keeps the definition, which is the choice just made, and drops the unset.
func TestMarkingAKeyBothSetAndUnsetLiftsTheFence(t *testing.T) {
	d := devDraft()
	d.Env.Set("BASE", Var{Value: "x"})
	d.Unset = []string{"BASE"}
	notes := apply(t, &d, Mark{Key: "BASE", Marked: true})
	if v, _ := d.Env.Get("BASE"); v != (Var{Value: "x", Marked: true}) || len(d.Unset) != 0 {
		t.Fatalf("BASE = %+v, unset = %v; want the definition kept and the fence gone", v, d.Unset)
	}
	if want := []Note{{Kind: FenceLifted, Key: "BASE"}}; !reflect.DeepEqual(notes, want) {
		t.Fatalf("notes = %+v, want %+v", notes, want)
	}
}

// The key a change names is matched the way the platform matches names, so
// the entry keeps the spelling the profile gave it.
func TestAnOperationKeepsTheSpellingOfTheEntry(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Path and PATH are one variable only on windows")
	}
	d := devDraft()
	d.Env.Set("Path", Var{Value: "/usr/bin"})
	apply(t, &d, SetVar{Key: "PATH", Value: "/bin"})
	if v, _ := d.Env.Get("Path"); v.Value != "/bin" || d.Env.Len() != 2 {
		t.Fatalf("Path = %+v, %d entries; want the one entry replaced", v, d.Env.Len())
	}
}

func TestMarkingAnOwnEntryKeepsItsSealedFlag(t *testing.T) {
	d := devDraft()
	d.Env.Set("DEV", Var{Value: "d", Sealed: true})
	apply(t, &d, Mark{Key: "DEV", Marked: true})
	if v, _ := d.Env.Get("DEV"); v != (Var{Value: "d", Marked: true, Sealed: true}) {
		t.Fatalf("DEV = %+v, want the mark added to the entry as it was", v)
	}
}

func TestMarkingAnUnknownKeyFails(t *testing.T) {
	d := devDraft()
	_, err := d.Apply(nil, Mark{Key: "NOPE", Marked: true})
	if err == nil || err.Error() != "dev does not define NOPE" {
		t.Fatalf("Mark = %v", err)
	}
	if d.Env.Has("NOPE") {
		t.Fatal("a refused mark added the key")
	}
}

func TestFencingTwiceKeepsOneUnset(t *testing.T) {
	// The fence list follows the platform's rule: one entry for a key that
	// matches an earlier one, two for keys the platform tells apart.
	d := devDraft()
	apply(t, &d, Fence{Key: "K"}, Fence{Key: "K"})
	if !reflect.DeepEqual(d.Unset, []string{"K"}) {
		t.Fatalf("unset = %v, want one entry", d.Unset)
	}
	d = devDraft()
	apply(t, &d, Fence{Key: "K"}, Fence{Key: "k"})
	if want := map[bool]int{true: 1, false: 2}[runtime.GOOS == "windows"]; len(d.Unset) != want {
		t.Fatalf("%s: unset = %v, want %d entries", runtime.GOOS, d.Unset, want)
	}
}

func TestInvalidNamesAreRefusedByEveryOperation(t *testing.T) {
	for _, c := range []Change{
		Fence{Key: "A B"},
		Unfence{Key: "A B"},
		Mark{Key: "A B", Marked: true},
	} {
		d := devDraft()
		if _, err := d.Apply(nil, c); err == nil || !strings.Contains(err.Error(), "invalid env key name") {
			t.Fatalf("%T: err = %v, want an invalid name error", c, err)
		}
	}
}

func TestConflictMessage(t *testing.T) {
	err := (&Conflict{Key: "DEV"}).Error()
	if !strings.Contains(err, "DEV") {
		t.Fatalf("Conflict.Error() = %q, want it to name the key", err)
	}
	_ = err
}

func TestSetDescriptionReplacesTheText(t *testing.T) {
	d := devDraft()
	apply(t, &d, SetDescription{Text: "staging"})
	if d.Description != "staging" {
		t.Fatalf("description = %q", d.Description)
	}
}

// A value can be edited without its comment, and a comment cannot be taken
// away by editing the value: an empty comment on SetVar means "leave it". So
// clearing is its own operation, and it leaves the rest of the entry alone.
func TestClearCommentTakesTheCommentAndNothingElse(t *testing.T) {
	d := devDraft()
	d.Env.Set("DEV", Var{Value: "d", Comment: "the dev one", Marked: true, Sealed: true})
	apply(t, &d, ClearComment{Key: "DEV"})
	if v, _ := d.Env.Get("DEV"); v != (Var{Value: "d", Marked: true, Sealed: true}) {
		t.Fatalf("DEV = %+v, want the same entry without its comment", v)
	}
	if d.Env.Len() != 1 {
		t.Fatalf("%d entries, want the one", d.Env.Len())
	}
}

// A key that has no comment is left as it is: there is nothing to clear.
func TestClearCommentOnAKeyWithoutOneChangesNothing(t *testing.T) {
	d := devDraft()
	before := draftVars(d)
	notes := apply(t, &d, ClearComment{Key: "DEV"})
	if !reflect.DeepEqual(draftVars(d), before) || len(notes) != 0 {
		t.Fatalf("the entry or the notes changed: %v, %v", draftVars(d), notes)
	}
}

// An inherited key has a comment of the parent's, not of this profile's: the
// profile has no entry to take it from, and taking the key over is SetVar's
// or Mark's to do. So the copy is left as it was and the refusal says so.
func TestClearCommentRefusesAKeyTheProfileDoesNotDefine(t *testing.T) {
	d := devDraft()
	before := draftVars(d)
	_, err := d.Apply(context(), ClearComment{Key: "BASE"})
	if err == nil || err.Error() != "dev does not define BASE" {
		t.Fatalf("ClearComment = %v, want the refusal of a key the profile does not define", err)
	}
	if !reflect.DeepEqual(draftVars(d), before) {
		t.Fatalf("a refused clear changed the draft: %v", draftVars(d))
	}
}

func TestClearCommentRefusesAnInvalidName(t *testing.T) {
	d := devDraft()
	if _, err := d.Apply(nil, ClearComment{Key: "A B"}); err == nil || !strings.Contains(err.Error(), "invalid env key name") {
		t.Fatalf("ClearComment = %v, want an invalid name error", err)
	}
}

// A screen that renames an encrypted variable hands back plaintext under the
// new name; the entry it creates must still be sealed like the one it
// replaces. So the sealed flag can be given explicitly.
func TestSetVarWithAnExplicitSealed(t *testing.T) {
	d := devDraft()
	apply(t, &d, SetVar{Key: "TOKEN", Value: "plain", Sealed: boolPtr(true)})
	if v, _ := d.Env.Get("TOKEN"); v != (Var{Value: "plain", Marked: true, Sealed: true}) {
		t.Fatalf("TOKEN = %+v, want the value sealed under the inherited mark", v)
	}
}

// An explicit false takes the seal away from a key that inherits one: the
// screen said the value it hands over is not encrypted as the file holds it.
func TestSetVarWithAnExplicitUnseal(t *testing.T) {
	d := devDraft()
	d.Env.Set("TOKEN", Var{Value: "ciphertext", Sealed: true})
	apply(t, &d, SetVar{Key: "TOKEN", Value: "plain", Sealed: boolPtr(false)})
	if v, _ := d.Env.Get("TOKEN"); v != (Var{Value: "plain"}) {
		t.Fatalf("TOKEN = %+v, want the explicit unseal honored", v)
	}
}

// A nil sealed flag keeps the state in effect for the key: the inherited one
// for a key the profile takes over, the own one for a key it already holds.
func TestSetVarWithNoExplicitSealedKeepsTheInheritedOne(t *testing.T) {
	ctx := *context()
	inherit := ctx.Inherited
	ctx.Inherited = func(d *Draft) (*Inherited, error) {
		in, err := inherit(d)
		if err != nil {
			return nil, err
		}
		if v, ok := in.Vars.Get("TOKEN"); ok {
			v.Sealed = true
			in.Vars.Set("TOKEN", v)
		}
		return in, nil
	}
	d := devDraft()
	if _, err := d.Apply(&ctx, SetVar{Key: "TOKEN", Value: "x"}); err != nil {
		t.Fatal(err)
	}
	if v, _ := d.Env.Get("TOKEN"); !v.Sealed {
		t.Fatalf("TOKEN = %+v, want the inherited sealed state kept", v)
	}
}

func boolPtr(b bool) *bool { return &b }

func TestRestrictionSurvivesDraftChanges(t *testing.T) {
	r := model.Restriction{Source: "team"}
	in := &Inherited{}
	in.Vars.Set("H", Var{Value: "$Z", Restriction: r})
	ctx := &Context{Inherited: func(*Draft) (*Inherited, error) { return in, nil }}
	d := devDraft()
	if _, err := d.Apply(ctx, Mark{Key: "H", Marked: true}, SetVar{Key: "H", Value: "$Z!"}); err != nil {
		t.Fatal(err)
	}
	if v, _ := d.Env.Get("H"); v.Restriction != r {
		t.Error("mark and edit lost inherited policy")
	}
	fresh := devDraft()
	if _, err := fresh.Apply(ctx, SetVar{Key: "H", Value: "local"}); err != nil {
		t.Fatal(err)
	}
	if v, _ := fresh.Env.Get("H"); v.Restriction.Source != "" {
		t.Error("independent override inherited restriction")
	}
}
