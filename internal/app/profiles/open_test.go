package profiles

import (
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/model/change"
	"github.com/neiromaster/enver/internal/store"
	"github.com/neiromaster/enver/internal/workspace"
)

// Open is how a screen gets hold of a profile: the working copy as the file
// holds it, and the rule of inheritance its operations are judged by — the
// same rule Plan and Apply judge by, so what the screen previews is what the
// save does.

func TestOpenHandsOverTheWorkingCopyOfTheFile(t *testing.T) {
	f := newFixture(t)

	s, err := Open(f.merged(), "dev", Options{})
	if err != nil {
		t.Fatal(err)
	}
	d := s.Draft
	if d.Name != "dev" || len(d.Extends) != 1 || d.Extends[0] != "base" {
		t.Fatalf("the working copy's parents = %v, want [base]", d.Extends)
	}
	v, ok := d.Env.Get("DEV")
	if !ok || v.Value != "d" || v.Marked || v.Sealed {
		t.Fatalf("DEV in the working copy = %+v (found %v)", v, ok)
	}
	if s.Created {
		t.Fatalf("an existing profile answered Created = true; %+v", s)
	}
	if s.Layer != "global" || s.Path != f.global {
		t.Fatalf("the write is placed at %s in %q", s.Path, s.Layer)
	}
}

// A profile the file does not hold opens as a new one: the screen starts from
// an empty working copy and the save creates it. Open writes nothing.
func TestOpenAnswersANewProfile(t *testing.T) {
	f := newFixture(t)

	s, err := Open(f.scoped(true), "fresh", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !s.Created {
		t.Fatalf("a profile the file does not hold: %+v", s)
	}
	if s.Draft.Name != "fresh" || s.Draft.Env.Len() != 0 || len(s.Draft.Extends) != 0 {
		t.Fatalf("the working copy of a new profile is not empty: %+v", s.Draft)
	}
	if strings.Contains(f.file(t, f.global), "fresh") {
		t.Fatal("Open wrote the profile")
	}
}

// The rule of inheritance is the one the save judges by: a key a parent holds
// is inherited with its mark, its comment and the fact that it is sealed.
func TestOpenHandsOverTheRuleTheSaveJudgesBy(t *testing.T) {
	f := newFixture(t)
	withSealed(t, f, "base", "TOKEN", "t")
	f.write(t, f.global, "profiles:\n  base:\n    env:\n      # the plain one\n      PLAIN: p\n      ~TOKEN: \""+f.read(t, f.global, "base").Env["TOKEN"]+"\"\n  dev:\n    extends: [base]\n    env:\n      DEV: d\n")

	opened, err := Open(f.merged(), "dev", Options{})
	if err != nil {
		t.Fatal(err)
	}
	inherited, err := opened.Context.Inherited(&opened.Draft)
	if err != nil || inherited == nil {
		t.Fatalf("Inherited answered %v, %v", inherited, err)
	}
	token, ok := inherited.Vars.Get("TOKEN")
	if !ok || !token.Marked || !token.Sealed || token.Value == "t" {
		t.Fatalf("TOKEN as inherited = %+v (found %v)", token, ok)
	}
	if plain, _ := inherited.Vars.Get("PLAIN"); plain.Comment != "the plain one" {
		t.Fatalf("PLAIN as inherited = %+v", plain)
	}
	parents, err := opened.Context.Parents(&opened.Draft)
	if err != nil || len(parents) != 1 || parents[0] != "base" {
		t.Fatalf("Parents answered %v, %v; want [base]", parents, err)
	}
}

// What the screen takes over through the rule is what the save writes. The
// screen holds no key, so a sealed inherited value stays ciphertext in the
// working copy; taken over as it is, it is written as it is — never opened,
// never lost.
func TestOpenAndSaveAgreeOnATakeover(t *testing.T) {
	f := newFixture(t)
	sealer := withSealed(t, f, "base", "TOKEN", "t")
	cipher := f.read(t, f.global, "base").Env["TOKEN"]
	f.write(t, f.global, "profiles:\n  base:\n    env:\n      ~TOKEN: \""+cipher+"\"\n  dev:\n    extends: [base]\n    env:\n      DEV: d\n")

	opened, err := Open(f.merged(), "dev", Options{})
	if err != nil {
		t.Fatal(err)
	}
	// The mark alone gives the profile an entry of its own with the parent's
	// value, mark and sealed state.
	if _, err := opened.Draft.Apply(&opened.Context, change.Mark{Key: "TOKEN", Marked: true}); err != nil {
		t.Fatal(err)
	}
	v, _ := opened.Draft.Env.Get("TOKEN")
	if !v.Marked || !v.Sealed || v.Value != cipher {
		t.Fatalf("TOKEN in the working copy = %+v", v)
	}
	res, err := Save(f.merged(), "dev", Options{Sealer: sealer}, opened.Draft)
	if err != nil {
		t.Fatal(err)
	}
	if got := f.read(t, f.global, "dev").Env["TOKEN"]; got != cipher {
		t.Fatalf("TOKEN in the file = %q, want the parent's ciphertext as it was", got)
	}
	if len(res.Sealed) != 0 {
		t.Fatalf("a value that stayed ciphertext was counted as sealed: %+v", res.Sealed)
	}
}

// A key taken over from a parent is written sealed again when the screen
// typed a new value for it: the rule hands the sealed state over.
func TestOpenAndSaveSealATypedTakeover(t *testing.T) {
	f := newFixture(t)
	sealer := withSealed(t, f, "base", "TOKEN", "t")
	f.write(t, f.global, "profiles:\n  base:\n    env:\n      ~TOKEN: \""+f.read(t, f.global, "base").Env["TOKEN"]+"\"\n  dev:\n    extends: [base]\n    env:\n      DEV: d\n")

	opened, err := Open(f.merged(), "dev", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := opened.Draft.Apply(&opened.Context, set("TOKEN", "typed")); err != nil {
		t.Fatal(err)
	}
	v, _ := opened.Draft.Env.Get("TOKEN")
	if !v.Marked || !v.Sealed || v.Value != "typed" {
		t.Fatalf("TOKEN in the working copy = %+v; want the typed value under the mark and the sealed state", v)
	}
	res, err := Save(f.merged(), "dev", Options{Sealer: sealer}, opened.Draft)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(res.Sealed, ",") != "TOKEN" {
		t.Fatalf("Sealed = %v, want [TOKEN]", res.Sealed)
	}
	if plain, err := sealer.open("TOKEN", f.read(t, f.global, "dev").Env["TOKEN"]); err != nil || plain != "typed" {
		t.Fatalf("TOKEN in the file does not open to the typed value: %q, %v", plain, err)
	}
}

// The screen has to tell a chain that cannot be walked from one that hands
// over nothing: the inherited rows are empty in both cases, and only the
// save refuses a new key in the second.
func TestOpenSaysWhetherTheChainCanBeWalked(t *testing.T) {
	f := newFixture(t)
	f.write(t, f.global, "profiles:\n  dev:\n    extends: [ghost]\n    env:\n      DEV: d\n")

	s, err := Open(f.merged(), "dev", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if s.ChainWalkable {
		t.Fatal("a chain through a parent the stack does not hold answered walkable")
	}
	if s.ChainErr == nil || !strings.Contains(s.ChainErr.Error(), `profile "ghost" not found`) {
		t.Fatalf("ChainErr = %v, want the missing parent named", s.ChainErr)
	}

	good, err := Open(f.merged(), "base", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !good.ChainWalkable || good.ChainErr != nil {
		t.Fatalf("a profile without parents: walkable %v, error %v", good.ChainWalkable, good.ChainErr)
	}
}

// A loop in the chain is named as such, apart from a missing parent.
func TestOpenNamesALoopApartFromAMissingParent(t *testing.T) {
	f := newFixture(t)
	f.write(t, f.global, "profiles:\n  a:\n    extends: [b]\n    env:\n      A: a\n  b:\n    extends: [a]\n    env:\n      B: b\n")

	s, err := Open(f.merged(), "a", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if s.ChainWalkable {
		t.Fatal("a chain that loops answered walkable")
	}
	if !errors.Is(s.ChainErr, config.ErrExtendsCycle) {
		t.Fatalf("ChainErr = %v, want the cycle error", s.ChainErr)
	}
}

// A file nobody allowed cannot be the base of a screen: the view would hide
// what the profile inherits. The refusal is the one the write gives, and it
// answers nothing that looks like an opened profile.
func TestOpenRefusesAnUntrustedLocalFile(t *testing.T) {
	f := newFixture(t)
	f.write(t, f.local(), "profiles:\n  dev:\n    env:\n      DEV: local\n")

	s, err := Open(f.scoped(false), "dev", Options{})
	if err == nil {
		t.Fatal("Open answered a profile of a local file nobody allowed")
	}
	if apperr.CodeOf(err) != apperr.Config {
		t.Fatalf("the refusal's class = %v, want the config class: %v", apperr.CodeOf(err), err)
	}
	if !reflect.ValueOf(s).IsZero() {
		t.Fatalf("a refused Open answered %+v", s)
	}
}

// A profile only remote content gives opens as a new copy: the remote stays
// the base and the working copy holds nothing of its own yet.
func TestOpenAnswersARemoteOnlyProfileAsNew(t *testing.T) {
	f := newFixture(t)
	rs := store.DefaultRemotes()
	if err := os.MkdirAll(rs.Root(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rs.ContentPath("llm"), []byte("profiles:\n  qwen:\n    env:\n      A: '1'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.write(t, f.global, "remotes:\n  llm:\n    url: https://example.com/llm.yaml\n")

	s, err := Open(f.merged(), "llm/qwen", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !s.Created || s.Draft.Env.Len() != 0 {
		t.Fatalf("a profile only a remote gives: %+v", s)
	}
	if s.Layer != config.LayerGlobal {
		t.Fatalf("Layer = %q, want %q", s.Layer, config.LayerGlobal)
	}
}

// A profile both user layers hold asks which one is meant, as the write does.
func TestOpenRefusesAProfileHeldByBothLayersWhenNoOneChooses(t *testing.T) {
	f := newFixture(t)
	f.write(t, f.local(), "profiles:\n  dev:\n    env:\n      DEV: local\n")

	_, err := Open(f.merged(), "dev", Options{})
	if err == nil {
		t.Fatal("Open chose a layer on its own")
	}
	var both *workspace.BothLayersError
	if !errors.As(err, &both) {
		t.Fatalf("Open answered %v, want the question of the two layers", err)
	}
}

// The screen shows whether the profile is the default, and the save has to
// know what it was to clear it: Open reports it with the rest.
func TestOpenSaysWhetherTheProfileIsTheDefault(t *testing.T) {
	f := newFixture(t)
	f.write(t, f.global, "default: base\nprofiles:\n  base:\n    env:\n      A: a\n  other:\n    env:\n      B: b\n")

	s, err := Open(f.merged(), "base", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !s.Default {
		t.Fatalf("base: %+v, want it opened as the default", s)
	}
	other, err := Open(f.merged(), "other", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if other.Default {
		t.Fatalf("other: %+v, want it opened as not the default", other)
	}
}

// The parents of the working copy are typed as the core types them, so the
// screen hands them back to the operations without a conversion of its own.
// The assignment is the proof: it does not compile if the types differ.
func TestOpenTypesTheParentsAsTheCoreDoes(t *testing.T) {
	f := newFixture(t)

	s, err := Open(f.merged(), "dev", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Draft.Apply(&s.Context, change.SetExtends{Parents: s.Draft.Extends}); err != nil {
		t.Fatalf("the operation on the parents refused what Open handed over: %v", err)
	}
	if parents, err := s.Context.Parents(&s.Draft); err != nil || len(parents) != 1 || parents[0] != model.ProfileName("base") {
		t.Fatalf("the parents after the operation = %v, %v; want [base]", parents, err)
	}
}
