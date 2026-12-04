package yamldoc

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func parse(t *testing.T, src string) *Doc {
	t.Helper()
	d, err := Parse("test.yaml", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func render(t *testing.T, d *Doc) string {
	t.Helper()
	out, err := d.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestParse(t *testing.T) {
	if d, err := Parse("x", nil); err != nil || len(d.Body().Content) != 0 {
		t.Fatalf("empty data = %v, %v; want an empty mapping", d, err)
	}
	if _, err := Parse("x.yaml", []byte("- a\n- b\n")); err == nil || !strings.Contains(err.Error(), "x.yaml is not a mapping") {
		t.Fatalf("a sequence root must be refused naming the file, got %v", err)
	}
	if _, err := Parse("x", []byte("a: [")); err == nil {
		t.Fatal("broken YAML must be refused")
	}
}

// TestSetEnvScalarKeepsPlaceAndComment pins that rewriting an env entry
// keeps its comment and position, matches it whatever mark it was written
// with, and appends a new key at the end.
func TestSetEnvScalarKeepsPlaceAndComment(t *testing.T) {
	d := parse(t, "profiles:\n  p:\n    env:\n      # the token\n      ~TOKEN: old\n      HOST: h\n")
	env := EnvMapping(ProfilesMapping(d.Body()).Content[1])
	SetEnvScalar(env, "TOKEN", true, "new")
	SetEnvScalar(env, "PORT", false, "80")
	got := render(t, d)
	want := "profiles:\n    p:\n        env:\n            # the token\n            ~TOKEN: new\n            HOST: h\n            PORT: \"80\"\n"
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	if FindEnvIndex(env, "TOKEN") < 0 || FindIndex(env, "TOKEN") >= 0 {
		t.Fatal("FindEnvIndex must match the marked key by its runtime name; FindIndex by literal only")
	}
}

// TestEnvMappingFollowsAliasesAndMergeKeys pins that env supplied through an
// anchor or a merge key is found, and a direct env key beats a merged one.
func TestEnvMappingFollowsAliasesAndMergeKeys(t *testing.T) {
	d := parse(t, `base: &base
  env:
    A: from-base
profiles:
  merged:
    <<: *base
  direct:
    <<: *base
    env:
      A: own
`)
	pm := ProfilesMapping(d.Body())
	for name, want := range map[string]string{"merged": "from-base", "direct": "own"} {
		idx := FindIndex(pm, name)
		env := EnvMapping(pm.Content[idx])
		if env == nil || env.Content[1].Value != want {
			t.Errorf("%s: env A = %v, want %s", name, env, want)
		}
	}
	if FindIndex(pm.Content[FindIndex(pm, "merged")], "<<") >= 0 {
		t.Error("a merge key must never match as an entry")
	}
}

func TestSetNameListShapes(t *testing.T) {
	d := parse(t, "p:\n  extends: [a, b]\n")
	prof := d.Body().Content[1]
	SetNameList(prof, "extends", []string{"x"})
	if v := prof.Content[FindIndex(prof, "extends")]; v.Kind != yaml.ScalarNode || v.Value != "x" {
		t.Fatalf("one name must be a scalar, got %v", v.Kind)
	}
	SetNameList(prof, "extends", []string{"x", "y"})
	if v := prof.Content[FindIndex(prof, "extends")]; v.Kind != yaml.SequenceNode || len(v.Content) != 2 {
		t.Fatal("several names must be a sequence")
	}
	SetNameList(prof, "extends", nil)
	if FindIndex(prof, "extends") >= 0 {
		t.Fatal("no names must remove the key")
	}
}

func TestEnsureMappingAndRemoveKey(t *testing.T) {
	d := New()
	m := EnsureMapping(d.Body(), "profiles")
	SetScalar(d.Body(), "default", "p")
	if EnsureMapping(d.Body(), "profiles") != m {
		t.Fatal("EnsureMapping must return the existing mapping")
	}
	RemoveKey(d.Body(), "default")
	if got := render(t, d); got != "profiles: {}\n" {
		t.Fatalf("got %q", got)
	}
}
