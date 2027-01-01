package resolve

import (
	"errors"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/envname"
	"github.com/neiromaster/enver/internal/model"
)

func resolve(t *testing.T, s Stack, call ...model.ProfileName) Resolved {
	t.Helper()
	r, err := s.Resolve(call...)
	if err != nil {
		t.Fatalf("Resolve(%v): %v", call, err)
	}
	return r
}

func source(t *testing.T, r Resolved, key string) Source {
	t.Helper()
	src, ok := r.Sources.Get(key)
	if !ok {
		t.Fatalf("no source for %s; env %v", key, r.Env.Keys())
	}
	if _, ok := r.Unsets.Get(key); ok {
		t.Fatalf("%s is both live and unset", key)
	}
	return src
}

func tombstone(t *testing.T, r Resolved, key string) Source {
	t.Helper()
	src, ok := r.Unsets.Get(key)
	if !ok {
		t.Fatalf("no unset recorded for %s; unsets %v", key, r.Unsets.Keys())
	}
	if r.Env.Has(key) || r.Sources.Has(key) {
		t.Fatalf("%s is unset but still live", key)
	}
	return src
}

// Every live key names the copy that gave its value; every key an unset
// removed names the copy with that unset.
func TestProvenance(t *testing.T) {
	t.Parallel()
	cases := []struct {
		id                    string
		remote, global, local string
		call                  []model.ProfileName
		live                  map[string]Source
		unset                 map[string]Source
	}{
		{id: "case 01", global: "profiles: {dev: {env: {K: g}}}", local: "profiles: {dev: {env: {K: l}}}", call: names("dev"),
			live: map[string]Source{"K": {Profile: "dev", Layer: Local}}},
		{id: "case 02", global: "profiles: {dev: {env: {K: g}}}", local: "profiles: {dev: {unset: [K]}}", call: names("dev"),
			unset: map[string]Source{"K": {Profile: "dev", Layer: Local}}},
		{id: "case 05", global: "profiles: {base: {env: {K: b}}, dev: {unset: [K]}}", local: "profiles: {dev: {extends: [base]}}", call: names("dev"),
			unset: map[string]Source{"K": {Profile: "dev", Layer: Global}}},
		{id: "case 06", global: "profiles: {mix: {env: {K: m, M: m}}, dev: {env: {K: g}}}", local: "profiles: {dev: {extends: [mix]}}", call: names("dev"),
			live: map[string]Source{"K": {Profile: "dev", Layer: Global}, "M": {Profile: "mix", Layer: Global}}},
		{id: "case 07", global: "profiles: {a: {env: {K: a}}, b: {unset: [K]}, dev: {extends: [a, b]}}", call: names("dev"),
			live: map[string]Source{"K": {Profile: "a", Layer: Global}}},
		{id: "case 09", global: "profiles: {base: {env: {K: x}}, a: {extends: base, unset: [K]}, dev: {extends: [a]}}", call: names("dev"),
			unset: map[string]Source{"K": {Profile: "a", Layer: Global}}},
		{id: "case 14", global: "profiles: {base: {env: {K: b}}, dev: {extends: base}}", local: "profiles: {base: {env: {K: lb}}}", call: names("dev"),
			live: map[string]Source{"K": {Profile: "base", Layer: Local}}},
		{id: "case 17", remote: "profiles: {base: {env: {K: rb, R: r}}, dev: {extends: base}}", global: "profiles: {llm/dev: {unset: [K]}}", call: names("llm/dev"),
			live:  map[string]Source{"R": {Profile: "llm/base", Layer: Remote, Record: "llm"}},
			unset: map[string]Source{"K": {Profile: "llm/dev", Layer: Global}}},
		{id: "case 22", remote: "profiles: {dev: {unset: [K]}}", global: "profiles: {llm/dev: {env: {K: g}}}", call: names("llm/dev"),
			live: map[string]Source{"K": {Profile: "llm/dev", Layer: Global}}},
		{id: "unset without a victim", global: "profiles: {dev: {unset: [GONE]}}", call: names("dev"),
			unset: map[string]Source{"GONE": {Profile: "dev", Layer: Global}}},
		{id: "later sibling's unset", global: "profiles: {a: {unset: [K]}, b: {unset: [K]}}", call: names("a", "b"),
			unset: map[string]Source{"K": {Profile: "b", Layer: Global}}},
	}
	for _, c := range cases {
		t.Run(c.id, func(t *testing.T) {
			t.Parallel()
			r := resolve(t, layers(t, c.remote, c.global, c.local), c.call...)
			if r.Env.Len() != len(c.live) || r.Unsets.Len() != len(c.unset) {
				t.Fatalf("env %v unsets %v, want %d live and %d unset", r.Env.Keys(), r.Unsets.Keys(), len(c.live), len(c.unset))
			}
			for k, want := range c.live {
				if got := source(t, r, k); got != want {
					t.Errorf("Sources[%s] = %v, want %v", k, got, want)
				}
			}
			for k, want := range c.unset {
				if got := tombstone(t, r, k); got != want {
					t.Errorf("Unsets[%s] = %v, want %v", k, got, want)
				}
			}
		})
	}
}

func TestMarksAndCommentsFollowTheWinner(t *testing.T) {
	t.Parallel()
	s := layers(t, "",
		"profiles:\n  base:\n    env:\n      # base note\n      ~T: b\n      U: b\n  dev:\n    extends: base\n    env:\n      T: own\n",
		"profiles:\n  dev:\n    env:\n      # local note\n      ~U: l\n")
	r := resolve(t, s, "dev")
	if e, _ := r.Env.Get("T"); e.Value != "own" || e.Marked || e.Comment != "base note" {
		t.Fatalf("T = %#v: the plain override clears the mark and keeps the farther comment", e)
	}
	if e, _ := r.Env.Get("U"); e.Value != "l" || !e.Marked || e.Comment != "local note" {
		t.Fatalf("U = %#v", e)
	}
}

func TestChainAndCopies(t *testing.T) {
	t.Parallel()
	s := layers(t, "",
		"profiles: {a: {extends: base}, b: {extends: base}, base: {}, dev: {extends: [a, b]}, x: {}}",
		"profiles: {dev: {extends: [x]}}")
	r := resolve(t, s, "dev")
	if want := names("dev", "a", "base", "b", "x"); !slices.Equal(r.Chain, want) {
		t.Fatalf("Chain = %v, want %v", r.Chain, want)
	}
	if want := []Source{{Profile: "dev", Layer: Local}, {Profile: "dev", Layer: Global}}; !slices.Equal(r.Copies["dev"], want) {
		t.Fatalf("Copies[dev] = %v, want %v", r.Copies["dev"], want)
	}
	if len(r.Copies) != len(r.Chain) {
		t.Fatalf("Copies covers %d profiles, Chain %d", len(r.Copies), len(r.Chain))
	}
	comp := resolve(t, s, "x", "a", "x")
	if want := names("x", "a", "base"); !slices.Equal(comp.Chain, want) {
		t.Fatalf("composition Chain = %v, want %v", comp.Chain, want)
	}
}

func TestComposition(t *testing.T) {
	t.Parallel()
	s := layers(t, "", "profiles: {a: {env: {K: a, A: a}}, b: {env: {K: b}, unset: [A]}}", "")
	r := resolve(t, s, "a", "b")
	if e, _ := r.Env.Get("K"); e.Value != "b" {
		t.Fatalf("K = %q, the later profile wins", e.Value)
	}
	if e, _ := r.Env.Get("A"); e.Value != "a" {
		t.Fatalf("A = %q, one profile's unset never removes another's value", e.Value)
	}
	if source(t, r, "K").Profile != "b" || source(t, r, "A").Profile != "a" {
		t.Fatal("sources must name the winning profile")
	}
	if r2 := resolve(t, s, "b", "a"); r2.Env.Len() != 2 {
		t.Fatalf("reversed composition env = %v", r2.Env.Keys())
	}
}

// The view underneath one copy: what a patch overrides, or what an edit of the
// local copy would fall back to.
func TestWithout(t *testing.T) {
	t.Parallel()
	s := layers(t,
		"profiles: {dev: {env: {K: r, R: r}}}",
		"profiles: {llm/dev: {env: {K: g}, unset: [R]}}",
		"profiles: {llm/dev: {env: {K: l}}}")
	under := s.Without(Global, "llm/dev")
	r := resolve(t, under, "llm/dev")
	if e, _ := r.Env.Get("K"); e.Value != "l" {
		t.Fatalf("K = %q, the local copy still stands", e.Value)
	}
	if e, _ := r.Env.Get("R"); e.Value != "r" {
		t.Fatalf("R = %q, the global unset is gone in the view underneath", e.Value)
	}
	r = resolve(t, s.Without(Global, "llm/dev").Without(Local, "llm/dev"), "llm/dev")
	if src := source(t, r, "K"); src.Layer != Remote || src.Record != "llm" {
		t.Fatalf("K source = %v, want the remote copy", src)
	}
	// The original stack is unchanged.
	if e, _ := resolve(t, s, "llm/dev").Env.Get("K"); e.Value != "l" {
		t.Fatal("Without modified its receiver")
	}
	if _, ok := s[1].Doc.Profiles["llm/dev"]; !ok {
		t.Fatal("Without modified the receiver's documents")
	}
	if got := s.Without(Global, "nope"); len(got) != len(s) {
		t.Fatal("Without of a missing name changed the stack")
	}
	if !s.Has("llm/dev") || s.Without(Remote, "llm/dev").Without(Global, "llm/dev").Without(Local, "llm/dev").Has("llm/dev") {
		t.Fatal("Has does not follow Without")
	}
}

// The view an edit of one copy sits on: that copy and every copy above it
// left out, the copies below still standing.
func TestUnder(t *testing.T) {
	t.Parallel()
	s := layers(t,
		"profiles: {dev: {env: {K: r, R: r}}}",
		"profiles: {llm/dev: {env: {K: g}, unset: [R]}, other: {env: {O: g}}}",
		"profiles: {llm/dev: {env: {K: l}}}")
	r := resolve(t, s.Under(Global, "llm/dev"), "llm/dev")
	if src := source(t, r, "K"); src.Layer != Remote {
		t.Fatalf("K source = %v, the global and local copies are both left out", src)
	}
	if e, _ := r.Env.Get("R"); e.Value != "r" {
		t.Fatalf("R = %q, the global unset is left out with its copy", e.Value)
	}
	if !s.Under(Global, "llm/dev").Has("other") {
		t.Fatal("Under dropped another profile")
	}
	if e, _ := resolve(t, s.Under(Local, "llm/dev"), "llm/dev").Env.Get("K"); e.Value != "g" {
		t.Fatalf("K = %q, under the local copy the global copy stands", e.Value)
	}
	if e, _ := resolve(t, s, "llm/dev").Env.Get("K"); e.Value != "l" {
		t.Fatal("Under modified its receiver")
	}
	if got := s.Under(File, "llm/dev"); !got.Has("llm/dev") || len(got) != len(s) {
		t.Fatal("Under of a kind the stack lacks changed the stack")
	}
}

// A working copy stands in for the copy a layer holds, or lands in a new top
// layer when the stack has none of that kind.
func TestWithCopy(t *testing.T) {
	t.Parallel()
	s := layers(t,
		"profiles: {dev: {env: {K: r}}}",
		"profiles: {llm/dev: {env: {K: g}}}",
		"")
	s = s[:2] // no local layer
	var p model.Profile
	p.Env.Set("L", model.EnvEntry{Value: "l"})
	p.Unset = []string{"K"}
	got := s.WithCopy(Local, "llm/dev", p)
	if len(got) != 3 || got[2].Kind != Local {
		t.Fatalf("WithCopy did not add a local layer: %d layers", len(got))
	}
	r := resolve(t, got, "llm/dev")
	if r.Env.Has("K") || !r.Env.Has("L") {
		t.Fatalf("env = %v, want the working copy over the others", r.Env.Keys())
	}
	r = resolve(t, s.WithCopy(Global, "llm/dev", p), "llm/dev")
	if e, _ := r.Env.Get("K"); r.Env.Has("K") || e.Value != "" {
		t.Fatalf("K = %q, the global working copy replaces the global copy and its unset decides", e.Value)
	}
	if e, _ := resolve(t, s, "llm/dev").Env.Get("K"); e.Value != "g" {
		t.Fatal("WithCopy modified its receiver")
	}
}

// One flattened copy resolves like every copy it stands for.
func TestFlatten(t *testing.T) {
	t.Parallel()
	s := layers(t,
		"profiles: {seed: {env: {A: r, B: r, C: r}}, dev: {extends: seed, env: {D: r}}}",
		"profiles: {llm/dev: {extends: [llm/seed], env: {A: g}, unset: [B]}}",
		"profiles: {llm/dev: {unset: [A]}, llm/x: {env: {X: l}}}")
	flat := map[model.ProfileName]model.Profile{}
	for _, l := range s {
		for n := range l.Doc.Profiles {
			flat[n] = s.Flatten(n)
		}
	}
	single := Stack{{Kind: Global, Doc: model.Document{Profiles: flat}}}
	want, got := resolve(t, s, "llm/dev"), resolve(t, single, "llm/dev")
	if !slices.Equal(want.Env.Keys(), got.Env.Keys()) {
		t.Fatalf("flattened env = %v, want %v", got.Env.Keys(), want.Env.Keys())
	}
	for k, w := range want.Env.All() {
		if g, _ := got.Env.Get(k); g != w {
			t.Fatalf("%s = %+v after flattening, want %+v", k, g, w)
		}
	}
	if u := flat["llm/dev"].Unset; !slices.Equal(u, []string{"A", "B"}) {
		t.Fatalf("unset = %v, want the first mentions A and B", u)
	}
}

// TestFlattenKeepsALowerComment pins that a flattened copy carries what
// resolution shows: a value redefined without a comment keeps the comment of
// the lower copy's value.
func TestFlattenKeepsALowerComment(t *testing.T) {
	t.Parallel()
	s := layers(t,
		"",
		"profiles:\n  dev:\n    env:\n      # global note\n      A: g\n",
		"profiles:\n  dev:\n    env:\n      A: l\n")
	got, _ := s.Flatten("dev").Env.Get("A")
	want, _ := resolve(t, s, "dev").Env.Get("A")
	if got != want || got.Comment != "global note" || got.Value != "l" {
		t.Fatalf("flattened A = %+v, want %+v with the global note", got, want)
	}
}

func TestErrors(t *testing.T) {
	t.Parallel()
	s := layers(t, "", "profiles: {a: {extends: b}, b: {extends: c}, c: {extends: a}, d: {extends: missing}, self: {extends: self}}", "")
	_, err := s.Resolve("a")
	if !errors.Is(err, ErrCycle) || !strings.Contains(err.Error(), "a -> b -> c -> a") {
		t.Fatalf("cycle: %v", err)
	}
	if _, err := s.Resolve("self"); !errors.Is(err, ErrCycle) || !strings.Contains(err.Error(), "self -> self") {
		t.Fatalf("self cycle: %v", err)
	}
	_, err = s.Resolve("d")
	var nf *NotFoundError
	if !errors.As(err, &nf) || nf.Name != "missing" || nf.By != "d" || !strings.Contains(err.Error(), `extended by "d"`) {
		t.Fatalf("dangling parent: %v", err)
	}
	_, err = s.Resolve("zzz")
	if !errors.As(err, &nf) || nf.Name != "zzz" || nf.By != "" || err.Error() != `profile "zzz" not found` {
		t.Fatalf("unknown name: %v", err)
	}
	if _, err := s.Resolve(); err == nil {
		t.Fatal("Resolve() with no names must fail")
	}
}

// A diamond is not a cycle.
func TestDiamond(t *testing.T) {
	t.Parallel()
	s := layers(t, "", "profiles: {base: {env: {K: b}}, a: {extends: base}, b: {extends: base, env: {K: bb}}, dev: {extends: [b, a]}}", "")
	r := resolve(t, s, "dev")
	if e, _ := r.Env.Get("K"); e.Value != "b" || source(t, r, "K").Profile != "base" {
		t.Fatalf("K = %q from %v; the later parent a passes base's value", e.Value, source(t, r, "K"))
	}
}

func TestWindowsCaseRule(t *testing.T) {
	t.Parallel()
	s := layers(t, "", "profiles: {dev: {env: {Path: g, Token: t}}}", "profiles: {dev: {env: {PATH: l}, unset: [TOKEN]}}")
	r := resolve(t, s, "dev")
	if runtime.GOOS == "windows" {
		if r.Env.Len() != 1 || r.Env.Keys()[0] != "PATH" || source(t, r, "path").Layer != Local {
			t.Fatalf("env %v: PATH must replace Path, and the unset must remove Token", r.Env.Keys())
		}
		tombstone(t, r, "Token")
		return
	}
	if r.Env.Len() != 3 || r.Unsets.Len() != 1 {
		t.Fatalf("env %v unsets %v: names are distinct off Windows", r.Env.Keys(), r.Unsets.Keys())
	}
}

func TestStrings(t *testing.T) {
	t.Parallel()
	for k, want := range map[LayerKind]string{Remote: "remote", Global: "global", Local: "local", File: "file", 9: "LayerKind(9)"} {
		if got := k.String(); got != want {
			t.Errorf("%d.String() = %q", int(k), got)
		}
	}
	if got := (Source{Profile: "llm/dev", Layer: Remote, Record: "llm"}).String(); got != "llm/dev (remote:llm)" {
		t.Errorf("remote source = %q", got)
	}
	if got := (Source{Profile: "dev", Layer: Local}).String(); got != "dev (local)" {
		t.Errorf("local source = %q", got)
	}
}

// The marks an edit writes come from the view underneath the copy being
// written: a new profile sees its parents, a patch sees the remote copy it
// covers, and a nearer plain mention clears a remote's mark.
func TestPatchMarks(t *testing.T) {
	t.Parallel()
	marked := func(r Resolved, k string) bool { e, _ := r.Env.Get(k); return e.Marked }
	remote := "profiles: {base: {env: {~GH_TOKEN: remote-secret, PLAIN: remote}}}"
	s := layers(t, remote, "profiles: {}", "")

	parents := resolve(t, s, "llm/base")
	if !marked(parents, "GH_TOKEN") || marked(parents, "PLAIN") {
		t.Fatal("a new profile extending llm/base must inherit the remote's mark, and only it")
	}
	patch := resolve(t, s.Without(Global, "llm/base"), "llm/base")
	if !marked(patch, "GH_TOKEN") {
		t.Fatal("a patch over a marked remote profile must keep the mark")
	}
	s = layers(t, remote, "profiles: {llm/base: {env: {GH_TOKEN: user}}}", "profiles: {}")
	if marked(resolve(t, s.Without(Local, "llm/base"), "llm/base"), "GH_TOKEN") {
		t.Fatal("a nearer plain mention in global must clear the remote's mark for a local write")
	}
}

func TestParentsAndOwn(t *testing.T) {
	t.Parallel()
	s := layers(t, "", "profiles: {a: {}, b: {}, dev: {extends: [a, b], env: {K: g, U: g}}}", "profiles: {dev: {extends: [a], unset: [U], env: {L: l}}}")
	if got := s.Parents("dev"); !slices.Equal(got, names("b", "a")) {
		t.Fatalf("Parents = %v", got)
	}
	if got := s.Own("dev").Keys(); !slices.Equal(got, []string{"K", "L"}) {
		t.Fatalf("Own = %v: U is unset by the higher copy", got)
	}
	if s.Own("missing").Len() != 0 || s.Parents("missing") != nil {
		t.Fatal("a missing profile has no parents and no variables")
	}
}

func TestFlattenKeepsApprovedCiphertextSpelling(t *testing.T) {
	key := make([]byte, crypto.KeySize)
	cipher, err := crypto.EncryptValue("fixture", "PATH", key, make([]byte, crypto.SaltSize), crypto.CurrentParams)
	if err != nil {
		t.Fatal(err)
	}
	lower := "PATH"
	if envname.Equal("Path", "PATH") {
		lower = "Path"
	}
	s := layers(t, "", "profiles:\n  dev:\n    env:\n      # inherited note\n      "+lower+": old\n", "")
	upper, err := model.DecodeFile([]byte("sealed: 1\nprofiles:\n  dev:\n    env: {PATH: '"+cipher+"'}\n    restricted: {team: [PATH]}\n"), "upper")
	if err != nil {
		t.Fatal(err)
	}
	s = append(s, Layer{Kind: File, Doc: upper})
	flat := s.Flatten("dev")
	if flat.Env.Len() != 1 {
		t.Fatal("expected one winning declaration")
	}
	for name, e := range flat.Env.All() {
		if name != "PATH" || e.Restriction.ApprovedKey != name || e.Restriction.ApprovedSource != "team" {
			t.Error("comment inheritance rebound approval")
		}
		if e.Comment != "inherited note" {
			t.Error("lost lower comment")
		}
		if _, err := crypto.DecryptValue(e.Value, name, key); err != nil {
			t.Error("ciphertext no longer opens under flattened name")
		}
	}
}
