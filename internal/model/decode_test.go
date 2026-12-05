package model

import (
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func decode(t *testing.T, src string) Document {
	t.Helper()
	doc, err := Decode([]byte(src), "test.yaml")
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	return doc
}

func decodeErr(t *testing.T, src, want string) {
	t.Helper()
	_, err := Decode([]byte(src), "test.yaml")
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("Decode error = %v, want one containing %q", err, want)
	}
	if !strings.Contains(err.Error(), "test.yaml") {
		t.Fatalf("Decode error %q does not name the document", err)
	}
}

func entry(t *testing.T, p Profile, name string) EnvEntry {
	t.Helper()
	e, ok := p.Env.Get(name)
	if !ok {
		t.Fatalf("env %q missing; have %v", name, p.Env.Keys())
	}
	return e
}

func TestDecodeDocument(t *testing.T) {
	t.Parallel()
	doc := decode(t, `default: dev
publish: true
remotes:
  team:
    url: github:org/repo
    ref: main
    no_prefix: true
    allow_keys: [PATH, https_proxy]
profiles:
  dev:
    description: Local development
    extends: base
    unset: OLD
    requires: [~API_TOKEN, DATABASE_URL]
    env:
      A: "1"
  base:
    extends: [x, y]
    unset: [P, Q]
`)
	if doc.Default != "dev" || !doc.Publish {
		t.Fatalf("default=%q publish=%v", doc.Default, doc.Publish)
	}
	if got := doc.Remotes["team"]; !reflect.DeepEqual(got, Record{URL: "github:org/repo", Ref: "main", NoPrefix: true, AllowKeys: []string{"PATH", "https_proxy"}}) {
		t.Fatalf("remote = %#v", got)
	}
	dev := doc.Profiles["dev"]
	if dev.Description != "Local development" {
		t.Fatalf("description = %q", dev.Description)
	}
	if !slices.Equal(dev.Extends, []ProfileName{"base"}) || !slices.Equal(dev.Unset, []string{"OLD"}) {
		t.Fatalf("scalar extends/unset: %v %v", dev.Extends, dev.Unset)
	}
	if want := []Requirement{{Name: "API_TOKEN", Secret: true}, {Name: "DATABASE_URL"}}; !slices.Equal(dev.Requires, want) {
		t.Fatalf("requires = %#v", dev.Requires)
	}
	if e := entry(t, dev, "A"); e.Value != "1" || e.Marked {
		t.Fatalf("A = %#v", e)
	}
	base := doc.Profiles["base"]
	if !slices.Equal(base.Extends, []ProfileName{"x", "y"}) || !slices.Equal(base.Unset, []string{"P", "Q"}) {
		t.Fatalf("list extends/unset: %v %v", base.Extends, base.Unset)
	}
}

func TestDecodeEmpty(t *testing.T) {
	t.Parallel()
	for _, src := range []string{"", "# only a comment\n", "profiles:\n"} {
		doc := decode(t, src)
		if doc.Default != "" || len(doc.Profiles) != 0 || len(doc.Remotes) != 0 || doc.Publish {
			t.Fatalf("Decode(%q) = %#v, want empty", src, doc)
		}
	}
}

func TestDecodeStripsMarkAndKeepsComment(t *testing.T) {
	t.Parallel()
	p := decode(t, `profiles:
  work:
    env:
      # note
      ~PROJECT_PATH: /home/anna
      API: https://api.example.com
`).Profiles["work"]
	if e := entry(t, p, "PROJECT_PATH"); e.Value != "/home/anna" || !e.Marked || e.Comment != "note" {
		t.Fatalf("PROJECT_PATH = %#v", e)
	}
	if e := entry(t, p, "API"); e.Marked || e.Comment != "" {
		t.Fatalf("API = %#v", e)
	}
	if p.Env.Has("~PROJECT_PATH") {
		t.Fatal("the mark stayed in the key")
	}
}

func TestDecodeAnchorsAndMerges(t *testing.T) {
	t.Parallel()
	doc := decode(t, `common: &common
  ~TOKEN: a
  C: old
a: &a
  X: "1"
b: &b
  Y: "2"
  X: "9"
base: &base
  env:
    ~P: p
profiles:
  aliased:
    env: *common
  merged:
    env:
      <<: *common
      C: "3"
  order:
    env:
      <<: [*a, *b]
  level:
    <<: *base
  plain:
    env:
      <<: *common
      TOKEN: z
`)
	if e := entry(t, doc.Profiles["aliased"], "TOKEN"); e.Value != "a" || !e.Marked {
		t.Fatalf("aliased TOKEN = %#v", e)
	}
	merged := doc.Profiles["merged"]
	if e := entry(t, merged, "C"); e.Value != "3" || e.Marked {
		t.Fatalf("explicit key must override the merged copy: %#v", e)
	}
	if e := entry(t, merged, "TOKEN"); !e.Marked {
		t.Fatalf("mark inside the anchor lost: %#v", e)
	}
	order := doc.Profiles["order"]
	if entry(t, order, "X").Value != "1" || entry(t, order, "Y").Value != "2" {
		t.Fatal("an earlier merge source must win")
	}
	if e := entry(t, doc.Profiles["level"], "P"); e.Value != "p" || !e.Marked {
		t.Fatalf("profile-level merge = %#v", e)
	}
	if e := entry(t, doc.Profiles["plain"], "TOKEN"); e.Value != "z" || e.Marked {
		t.Fatalf("a plain override must clear the merged mark: %#v", e)
	}
}

func TestDecodeUnsetNormalized(t *testing.T) {
	t.Parallel()
	p := decode(t, "profiles:\n  work:\n    unset: [~TOKEN, TOKEN, B, B]\n").Profiles["work"]
	if !slices.Equal(p.Unset, []string{"TOKEN", "B"}) {
		t.Fatalf("unset = %v, want marks stripped and repeats collapsed", p.Unset)
	}
}

func TestDecodeCaseVariants(t *testing.T) {
	t.Parallel()
	src := "profiles:\n  work:\n    env:\n      ~Path: a\n      PATH: b\n"
	if runtime.GOOS == "windows" {
		decodeErr(t, src, "same variable")
		return
	}
	p := decode(t, src).Profiles["work"]
	if p.Env.Len() != 2 {
		t.Fatalf("Path and PATH are distinct off Windows: %v", p.Env.Keys())
	}
}

func TestDecodeErrors(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, src, want string
	}{
		{"not yaml", "profiles: [", "test.yaml"},
		{"colliding spellings", "profiles:\n  w:\n    env:\n      ~TOKEN: a\n      TOKEN: b\n", "same variable"},
		{"bare mark", "profiles:\n  w:\n    env:\n      ~: x\n", "no name"},
		{"doubled mark", "profiles:\n  w:\n    env:\n      ~~KEY: x\n", "doubled"},
		{"doubled mark without name", "profiles:\n  w:\n    env:\n      ~~: x\n", "doubled"},
		{"env it cannot walk", "e: &e env\nprofiles:\n  w:\n    *e:\n      A: 1\n", "enver can read"},
		{"unset mapping", "profiles:\n  w:\n    unset: {A: why}\n", "unset must be a single name or a list"},
		{"extends mapping", "profiles:\n  w:\n    extends: {a: 1}\n", "extends must be a single name or a list"},
		{"invalid env name", "profiles:\n  w:\n    env:\n      A-B: x\n", `invalid env key name "A-B"`},
		{"invalid unset name", "profiles:\n  w:\n    unset: [\"a b\"]\n", `unsets invalid env key name "a b"`},
		{"invalid requires name", "profiles:\n  w:\n    requires: [1X]\n", `requires invalid env key name "1X"`},
		{"invalid record name", "remotes:\n  a/b:\n    url: x\n", `invalid record name "a/b"`},
		{"profile name with space", "profiles:\n  \"my dev\":\n    env: {A: x}\n", `invalid profile name "my dev"`},
		{"profile name with an empty segment", "profiles:\n  a//c:\n    env: {A: x}\n", `invalid profile name "a//c"`},
		{"published profile name with two slashes", "publish: true\nprofiles:\n  a/b/c:\n    env: {A: x}\n", `invalid profile name "a/b/c"`},
		{"profile name starting with dash", "profiles:\n  -x:\n    env: {A: x}\n", `invalid profile name "-x"`},
		{"set and unset in one copy", "profiles:\n  dev:\n    env: {K: v}\n    unset: [K]\n", `profile "dev" both sets and unsets "K"`},
		{"set and unset across a mark", "profiles:\n  dev:\n    env: {~K: v}\n    unset: [K]\n", `both sets and unsets "K"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			decodeErr(t, c.src, c.want)
		})
	}
}

// A malformed publish mark does not make the file unloadable; only the
// boolean true marks it.
func TestDecodePublishMark(t *testing.T) {
	t.Parallel()
	for src, want := range map[string]bool{"publish: true\n": true, "publish: false\n": false, "publish: \"true\"\n": false, "publish: 1\n": false, "publish: maybe\n": false, "publish: [x]\n": false} {
		if got := decode(t, src).Publish; got != want {
			t.Errorf("Decode(%q).Publish = %v, want %v", src, got, want)
		}
	}
}

func TestDecodeValidProfileNames(t *testing.T) {
	t.Parallel()
	doc := decode(t, "profiles:\n  dev: {}\n  a_b-1: {}\n  9x: {}\n  team/dev: {}\n  team/llm/own: {}\n  empty:\n")
	if len(doc.Profiles) != 6 {
		t.Fatalf("profiles = %v", doc.Profiles)
	}
}

// An unset that names a variable only an ancestor sets is the point of unset;
// only the copy that both sets and unsets a key contradicts itself.
func TestDecodeUnsetOfInheritedKey(t *testing.T) {
	t.Parallel()
	doc := decode(t, "profiles:\n  base:\n    env: {K: v}\n  dev:\n    extends: base\n    unset: [K]\n")
	if !slices.Equal(doc.Profiles["dev"].Unset, []string{"K"}) {
		t.Fatalf("unset = %v", doc.Profiles["dev"].Unset)
	}
}

func TestDecodeSetAndUnsetCaseVariant(t *testing.T) {
	t.Parallel()
	src := "profiles:\n  dev:\n    env: {Path: v}\n    unset: [PATH]\n"
	if runtime.GOOS == "windows" {
		decodeErr(t, src, "both sets and unsets")
		return
	}
	decode(t, src)
}

func TestValidProfileName(t *testing.T) {
	t.Parallel()
	for _, n := range []string{"a", "A9", "dev-1", "x_y", "team/dev", "a/b/c"} {
		if !ValidProfileName(n) {
			t.Errorf("ValidProfileName(%q) = false", n)
		}
	}
	for _, n := range []string{"", "-a", "_a", "a/", "/a", "a//b", "a b", "a.b", "a/-b"} {
		if ValidProfileName(n) {
			t.Errorf("ValidProfileName(%q) = true", n)
		}
	}
	for n, want := range map[string]bool{"a": true, "team/dev": true, "a/b/c": false, "a/": false} {
		if got := ValidPublishedProfileName(n); got != want {
			t.Errorf("ValidPublishedProfileName(%q) = %v", n, got)
		}
	}
}

// Content others pull keeps the one-'/' rule whether or not it carries the
// publishing mark; the user's own files may nest.
func TestDecodeRemoteNameRule(t *testing.T) {
	t.Parallel()
	src := []byte("profiles:\n  team/llm/own: {}\n")
	if _, err := Decode(src, "global"); err != nil {
		t.Fatalf("a user file may nest: %v", err)
	}
	if _, err := DecodeRemote(src, "remote"); err == nil || !strings.Contains(err.Error(), "at most one '/'") {
		t.Fatalf("DecodeRemote = %v, want the published rule", err)
	}
	if _, err := DecodeRemote([]byte("profiles:\n  sub/x: {}\n"), "remote"); err != nil {
		t.Fatalf("one '/' is fine in remote content: %v", err)
	}
}
