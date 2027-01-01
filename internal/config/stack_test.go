package config

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/resolve"
	"github.com/neiromaster/enver/internal/store"
)

// viewOf stands cfg up as the one layer of a view.
func viewOf(v viewer) StackView {
	return v.view()
}

// viewer is what a test resolves through: a decoded file standing alone as
// the global layer, or a loaded view as it is.
type viewer interface{ view() StackView }

func (c Config) view() StackView {
	return StackView{Stack: resolve.Stack{{Kind: resolve.Global, Doc: c.Model()}}, Store: c.Store}
}

func (v StackView) view() StackView { return v }

func TestLoadStackFileView(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	path := filepath.Join(dir, "team.yaml")
	if err := os.WriteFile(path, []byte(`default: dev
remotes: {llm: {url: "https://example.com/x.yaml"}}
profiles:
  base: {env: {A: b}}
  dev: {extends: base, env: {B: d}}
  loop: {extends: loop2}
  loop2: {extends: loop}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteRemoteContent(store.FileRemotes(path), "llm", []byte("profiles: {tool: {env: {T: r}}}\n")); err != nil {
		t.Fatal(err)
	}
	if err := WriteRemoteState(store.FileRemotes(path), "llm", RemoteState{URL: "https://example.com/x.yaml"}); err != nil {
		t.Fatal(err)
	}
	v, err := LoadStack("", false, path)
	if err != nil {
		t.Fatal(err)
	}
	if v.Default() != "dev" {
		t.Fatalf("Default = %q", v.Default())
	}
	if want := []string{"base", "dev", "llm/tool", "loop", "loop2"}; !slices.Equal(v.ProfileNames(), want) {
		t.Fatalf("ProfileNames = %v", v.ProfileNames())
	}
	if _, ok := v.Records()["llm"]; !ok {
		t.Fatalf("Records = %v", v.Records())
	}
	r, err := v.Resolve([]string{"dev", "llm/tool"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Env["A"] != "b" || r.Env["B"] != "d" || r.Env["T"] != "r" {
		t.Fatalf("env = %v", r.Env)
	}
	if r.Sources["A"] != (Source{Profile: "base", Layer: LayerFile}) || r.Sources["T"] != (Source{Profile: "llm/tool", Layer: "remote:llm"}) {
		t.Fatalf("sources = %v", r.Sources)
	}
	if !slices.Equal(r.Chain, []string{"dev", "base", "llm/tool"}) {
		t.Fatalf("chain = %v", r.Chain)
	}
	if _, err := v.Resolve([]string{"loop"}); !errors.Is(err, ErrExtendsCycle) || !strings.Contains(err.Error(), "loop -> loop2 -> loop") {
		t.Fatalf("cycle = %v", err)
	}
	// The guess at what was meant is the next step, not part of the fact: it
	// is printed on its own line, so the text of the refusal does not carry it.
	_, typo := v.Resolve([]string{"bsae"})
	checkNotFound(t, notFoundCase{name: "typo", fact: `profile "bsae" not found`, hint: apperr.Hint{Text: `did you mean "base"?`}}, typo)
}

// A working copy resolves over the copies below its layer, never under the
// ones above it, and the profiles naming it as a parent are found in any copy.
func TestStackViewProbe(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	path := filepath.Join(dir, "team.yaml")
	if err := os.WriteFile(path, []byte(`profiles:
  base: {env: {A: b}}
  dev: {env: {K: f}}
  kid: {extends: dev}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	v, err := LoadStack("", false, path)
	if err != nil {
		t.Fatal(err)
	}
	p := Profile{Extends: Extends{"base"}, Env: map[string]string{"S": "1"}, Marked: map[string]bool{"S": true}, Comments: map[string]string{"S": "why"}}
	r, err := v.Probe(KindOf(LayerFile), "dev", p).Resolve([]string{"dev"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Env["A"] != "b" || r.Env["S"] != "1" || r.Env["K"] != "" || !r.Marked["S"] || r.Comments["S"] != "why" {
		t.Fatalf("probe resolved %v marked=%v comments=%v", r.Env, r.Marked, r.Comments)
	}
	if v.Under(KindOf(LayerFile), "dev").Stack.Has("dev") {
		t.Fatal("Under left the file's copy in place")
	}
	if got := v.ExtendedBy("dev"); !slices.Equal(got, []string{"kid"}) {
		t.Fatalf("ExtendedBy(dev) = %v", got)
	}
	if r, _ := v.Resolve([]string{"dev"}); r.Env["K"] != "f" {
		t.Fatal("Probe modified the view")
	}
}

// A global working copy previews only over remote copies whose record the
// global file declares: outside this directory it overrides nothing else.
func TestStackViewProbeGlobalSkipsForeignRemoteCopies(t *testing.T) {
	layer := func(kind resolve.LayerKind, record, src string) resolve.Layer {
		doc, err := model.Decode([]byte(src), "test")
		if err != nil {
			t.Fatal(err)
		}
		return resolve.Layer{Kind: kind, Record: record, Doc: doc}
	}
	remote := layer(resolve.Remote, "llm", "profiles: {llm/dev: {env: {R: r}}}")
	local := layer(resolve.Local, "", `remotes: {llm: {url: "https://example.com/x.yaml"}}`)
	for _, c := range []struct {
		global string
		want   string
	}{
		{"", ""},
		{`remotes: {llm: {url: "https://example.com/x.yaml"}}`, "r"},
		{`remotes: {llm: {url: "https://example.com/other.yaml"}}`, ""},
	} {
		v := StackView{Stack: resolve.Stack{remote, layer(resolve.Global, "", c.global), local}}
		r, err := v.Probe(resolve.Global, "llm/dev", Profile{Env: map[string]string{"G": "g"}}).Resolve([]string{"llm/dev"})
		if err != nil {
			t.Fatal(err)
		}
		if r.Env["R"] != c.want || r.Env["G"] != "g" {
			t.Fatalf("global %q: env = %v, want R=%q", c.global, r.Env, c.want)
		}
		if r, _ := v.Probe(resolve.Local, "llm/dev", Profile{}).Resolve([]string{"llm/dev"}); r.Env["R"] != "r" {
			t.Fatalf("global %q: a local copy previews over every remote copy, env = %v", c.global, r.Env)
		}
	}
}

// flat is a view's profiles each folded into the one copy that resolves as all
// its copies do, with the default and the records the user files declare, so a
// test can read what a profile carries without spelling the layers.
func flat(v viewer) Config {
	view := v.view()
	out := Config{Profiles: map[string]Profile{}, Default: view.Default(), Remotes: view.Records(), Store: view.Store}
	for _, n := range view.ProfileNames() {
		out.Profiles[n] = profileFromModel(view.Stack.Flatten(model.ProfileName(n)))
	}
	return out
}
