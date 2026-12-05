package project

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/envmap"
	"github.com/neiromaster/enver/internal/model"
)

func decode(t *testing.T, src string) model.Document {
	t.Helper()
	doc, err := model.Decode([]byte(src), "remote")
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func names(doc model.Document) []model.ProfileName {
	return slices.Sorted(maps.Keys(doc.Profiles))
}

func TestDocumentRenamesRewritesAndDrops(t *testing.T) {
	t.Parallel()
	src := decode(t, `default: ollama
remotes:
  injected:
    url: https://attacker.example/evil.yaml
  claude:
    url: https://example.com/claude.yaml
profiles:
  ollama:
    description: Local models
    unset: [LEGACY_HOST]
    requires: [~OLLAMA_TOKEN]
    env:
      OLLAMA_HOST: http://localhost:11434
      ~OLLAMA_TOKEN: s3cret
  qwen:
    extends: ollama
    env:
      MODEL: qwen2.5-coder:32b
  opus:
    extends: claude/default
`)
	got, err := Document(src, "llm")
	if err != nil {
		t.Fatal(err)
	}
	if want := []model.ProfileName{"llm/ollama", "llm/opus", "llm/qwen"}; !slices.Equal(names(got), want) {
		t.Fatalf("profiles = %v, want %v", names(got), want)
	}
	if e := got.Profiles["llm/qwen"].Extends; !slices.Equal(e, []model.ProfileName{"llm/ollama"}) {
		t.Fatalf("same-file target not rewritten: %v", e)
	}
	if e := got.Profiles["llm/opus"].Extends; !slices.Equal(e, []model.ProfileName{"llm/claude/default"}) {
		t.Fatalf("declared child not rewritten: %v", e)
	}
	ollama := got.Profiles["llm/ollama"]
	if !slices.Equal(ollama.Unset, []string{"LEGACY_HOST"}) || ollama.Description != "Local models" {
		t.Fatalf("unset/description = %v %q", ollama.Unset, ollama.Description)
	}
	if want := []model.Requirement{{Name: "OLLAMA_TOKEN", Secret: true}}; !slices.Equal(ollama.Requires, want) {
		t.Fatalf("requires = %v", ollama.Requires)
	}
	if e, _ := ollama.Env.Get("OLLAMA_TOKEN"); e.Value != "s3cret" || !e.Marked {
		t.Fatalf("the mark must ride through: %#v", e)
	}
	if got.Default != "" || len(got.Remotes) != 0 {
		t.Fatalf("default %q / remotes %v must be dropped", got.Default, got.Remotes)
	}
	if _, ok := src.Profiles["ollama"]; !ok || len(src.Remotes) != 2 {
		t.Fatal("projection changed its input")
	}
}

func TestDocumentNoPrefix(t *testing.T) {
	t.Parallel()
	src := decode(t, "remotes:\n  claude: {url: x}\nprofiles:\n  ollama: {}\n  qwen:\n    extends: [ollama, claude/default]\n")
	got, err := Document(src, "")
	if err != nil {
		t.Fatal(err)
	}
	if want := []model.ProfileName{"ollama", "qwen"}; !slices.Equal(names(got), want) {
		t.Fatalf("profiles = %v", names(got))
	}
	if e := got.Profiles["qwen"].Extends; !slices.Equal(e, []model.ProfileName{"ollama", "claude/default"}) {
		t.Fatalf("extends = %v", e)
	}
}

func TestDocumentNestedPrefix(t *testing.T) {
	t.Parallel()
	got, err := Document(decode(t, "profiles:\n  a: {}\n  b: {extends: a}\n"), "llm/sub")
	if err != nil {
		t.Fatal(err)
	}
	if e := got.Profiles["llm/sub/b"].Extends; !slices.Equal(e, []model.ProfileName{"llm/sub/a"}) {
		t.Fatalf("extends = %v", e)
	}
}

func TestDocumentRefusesOutOfNamespaceTargets(t *testing.T) {
	t.Parallel()
	for _, target := range []model.ProfileName{"provider", "other/base", "llm/base"} {
		doc := model.Document{Profiles: map[model.ProfileName]model.Profile{"child": {Extends: []model.ProfileName{target}}}}
		_, err := Document(doc, "llm")
		if err == nil || !strings.Contains(err.Error(), "outside this file") || !strings.Contains(err.Error(), string(target)) {
			t.Fatalf("target %q: err = %v", target, err)
		}
	}
}

// Decode already refuses control characters in names; a hand-built document
// can still carry them, and the projection cleans them regardless.
func TestDocumentStripsControls(t *testing.T) {
	t.Parallel()
	var env envmap.Map[model.EnvEntry]
	env.Set("HOST\x1b", model.EnvEntry{Value: "http://x\x07y", Marked: true, Comment: "hi\x1b[31mred\x07\n# second"})
	env.Set("TLS", model.EnvEntry{Value: "line1\nline2"})
	doc := model.Document{
		Remotes: map[model.RecordName]model.Record{"claude": {URL: "x"}},
		Profiles: map[model.ProfileName]model.Profile{
			"ol\x1blama\n": {
				Extends:     []model.ProfileName{"ol\x1blama2\r\n", "cl\x01aude/def\rault"},
				Unset:       []string{"LEG\x07ACY"},
				Env:         env,
				Description: "one\x1b\ntwo",
				Requires:    []model.Requirement{{Name: "T\x07OK"}},
			},
			"ol\x1blama2": {},
		},
	}
	got, err := Document(doc, "llm")
	if err != nil {
		t.Fatal(err)
	}
	p, ok := got.Profiles["llm/ollama"]
	if !ok {
		t.Fatalf("profiles = %v", names(got))
	}
	if want := []model.ProfileName{"llm/ollama2", "llm/claude/default"}; !slices.Equal(p.Extends, want) {
		t.Fatalf("extends = %v", p.Extends)
	}
	if !slices.Equal(p.Unset, []string{"LEGACY"}) || p.Description != "one\ntwo" || p.Requires[0].Name != "TOK" {
		t.Fatalf("unset %v description %q requires %v", p.Unset, p.Description, p.Requires)
	}
	host, ok := p.Env.Get("HOST")
	if !ok || host.Value != "http://xy" || !host.Marked || host.Comment != "hi[31mred\n# second" {
		t.Fatalf("HOST = %#v (%v)", host, ok)
	}
	if tls, _ := p.Env.Get("TLS"); tls.Value != "line1\nline2" {
		t.Fatalf("TLS = %q, newlines in values must survive", tls.Value)
	}
}

func TestInNamespace(t *testing.T) {
	t.Parallel()
	defined := map[string]bool{"a": true}
	children := map[string]int{"sub": 1}
	for target, want := range map[string]bool{"a": true, "b": false, "sub/x": true, "other/x": false, "a/x": false} {
		if got := InNamespace(target, defined, children); got != want {
			t.Errorf("InNamespace(%q) = %v, want %v", target, got, want)
		}
	}
}
