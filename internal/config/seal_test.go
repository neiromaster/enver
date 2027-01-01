package config

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/envname"
	"github.com/neiromaster/enver/internal/store"
)

const sealExtra = "profiles:\n  tuned:\n    env:\n      NESTED: \"1\"\n"

// llmPlain has base define LOG_LEVEL in its own env: a file patch that takes
// the name over and fences LOG_LEVEL holds both the entry and the fence.
const llmPlain = `profiles:
  common:
    env:
      REGION: eu
  base:
    extends: common
    env:
      LOG_LEVEL: info
      OTHER: keep
remotes:
  extra:
    url: https://example.invalid/extra.yaml
`

// llmFence has base unset REGION, which common defines: a file patch of base
// sits over that unset as a higher copy.
const llmFence = `profiles:
  common:
    env:
      LOG_LEVEL: info
      REGION: eu
  base:
    extends: common
    unset: [REGION]
    env:
      OTHER: keep
remotes:
  extra:
    url: https://example.invalid/extra.yaml
`

// sealRoundTrip loads source beside a store, seals it, and loads the sealed
// file the way every read command would. The sealed file comes back as a view
// and as the decoded file, for the checks that read it alone.
func sealRoundTrip(t *testing.T, source string, storeFiles map[string]string) (StackView, StackView, Config) {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "team.yaml")
	if err := os.WriteFile(src, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	rs := store.FileRemotes(src)
	for name, body := range storeFiles {
		if err := os.MkdirAll(filepath.Dir(rs.ContentPath(name)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(rs.ContentPath(name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		url := cfg.Remotes[name].URL
		if name == "llm/extra" {
			url = "https://example.invalid/extra.yaml"
		}
		if err := WriteRemoteState(rs, name, RemoteState{URL: url, SHA256: RemoteChecksum([]byte(body))}); err != nil {
			t.Fatal(err)
		}
	}
	before, err := LoadStack("", false, src)
	if err != nil {
		t.Fatal(err)
	}
	out, err := Seal(before, nil)
	if err != nil {
		t.Fatal(err)
	}
	sealed := filepath.Join(dir, "sealed.yaml")
	if err := os.WriteFile(sealed, out, 0o600); err != nil {
		t.Fatal(err)
	}
	after, err := LoadStack("", false, sealed)
	if err != nil {
		t.Fatalf("sealed file must load: %v\n%s", err, out)
	}
	file, err := LoadExplicitFile(sealed)
	if err != nil {
		t.Fatal(err)
	}
	return before, after, file
}

// assertSealEquivalent holds the load-bearing invariant: every profile of the
// source view resolves the same from the sealed file. Layers may collapse to
// file, so Sources are not compared; Unsets on key set and declaring profile.
func assertSealEquivalent(t *testing.T, before, after StackView) {
	t.Helper()
	if !slices.Equal(before.ProfileNames(), after.ProfileNames()) {
		t.Fatalf("profile names: source %v, sealed %v", before.ProfileNames(), after.ProfileNames())
	}
	if before.Default() != after.Default() {
		t.Fatalf("default: source %q, sealed %q", before.Default(), after.Default())
	}
	for _, name := range before.ProfileNames() {
		want, err := before.Resolve([]string{name})
		if err != nil {
			t.Fatal(err)
		}
		got, err := after.Resolve([]string{name})
		if err != nil {
			t.Fatalf("sealed %s: %v", name, err)
		}
		if !maps.Equal(want.Env, got.Env) || !maps.Equal(want.Comments, got.Comments) ||
			!maps.Equal(want.Marked, got.Marked) || !maps.Equal(want.Encrypted, got.Encrypted) ||
			!slices.Equal(want.Chain, got.Chain) || !unsetKeysEqual(want.Unsets, got.Unsets) {
			t.Errorf("%s resolves differently:\nsource %+v\nsealed %+v", name, want, got)
		}
	}
}

func unsetKeysEqual(a, b map[string]Source) bool {
	if len(a) != len(b) {
		return false
	}
	for k, s := range a {
		other, ok := b[k]
		if !ok || other.Profile != s.Profile {
			return false
		}
	}
	return true
}

func issueKeys(issues []Issue) []string {
	keys := make([]string, 0, len(issues))
	for _, is := range issues {
		keys = append(keys, is.Profile+"/"+string(is.Kind)+"/"+is.Target)
	}
	slices.Sort(keys)
	return keys
}

var sealCases = []struct {
	name      string
	llm       string
	source    string
	strictOK  bool
	wantUnset map[string][]string
}{
	{
		name: "extends, marks, comments, scalars", llm: llmPlain, strictOK: true,
		wantUnset: map[string][]string{"team/prod": {"REGION"}, "team/alias": {}},
		source: `default: team/base
remotes:
  llm:
    url: https://example.invalid/llm.yaml
profiles:
  team/base:
    env:
      ~TEAM_TOKEN: enc:v4:argon2id:3:65536:1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA
      # the region the team runs in
      TEAM_REGION: eu-west-1
      # first line
      # second line
      MULTI: x
      "NO": "1"
      NOTE: |
        line one
        line # two
  team/prod:
    extends: [team/base, llm/extra/tuned]
    unset: [REGION]
    env:
      PROD_ONLY: yes-please
  team/alias:
    extends: team/prod
`,
	},
	{
		name: "file patch fences a remote-defined key", llm: llmPlain, strictOK: true,
		wantUnset: map[string][]string{"llm/base": {"LOG_LEVEL"}},
		source: `remotes:
  llm:
    url: https://example.invalid/llm.yaml
profiles:
  llm/base:
    unset: [LOG_LEVEL]
`,
	},
	{
		name: "a lower copy's unset that bites", llm: llmFence, strictOK: true,
		wantUnset: map[string][]string{"llm/base": {"REGION"}},
		source: `remotes:
  llm:
    url: https://example.invalid/llm.yaml
profiles:
  llm/base:
    env:
      TEAM_EXTRA: x
`,
	},
	{
		name: "a lower copy's unset under an own value", llm: llmFence, strictOK: true,
		source: `remotes:
  llm:
    url: https://example.invalid/llm.yaml
profiles:
  llm/base:
    env:
      REGION: us
`,
	},
	{
		name: "a lower copy's unset over a parent's value", llm: llmFence, strictOK: true,
		source: `remotes:
  llm:
    url: https://example.invalid/llm.yaml
profiles:
  team/near:
    env:
      REGION: closer
  llm/base:
    extends: [team/near]
`,
	},
	{
		name: "no-prefix record", llm: llmPlain, strictOK: true,
		source: `remotes:
  llm:
    url: https://example.invalid/llm.yaml
    no_prefix: true
profiles:
  base:
    env:
      TEAM_EXTRA: x
`,
	},
	{
		name: "marked plaintext from the file", llm: llmPlain,
		source: `remotes:
  llm:
    url: https://example.invalid/llm.yaml
profiles:
  team/base:
    env:
      ~TEAM_NOTE: not-encrypted
`,
	},
}

func TestSealNamesTheSealedProfileInDanglingExtends(t *testing.T) {
	cfg := Config{Profiles: map[string]Profile{
		"team/prod": {Extends: []string{"missing"}},
	}}
	_, err := Seal(viewOf(cfg), nil)
	if err == nil || !strings.Contains(err.Error(), `sealing profile "team/prod": profile "missing" not found`) {
		t.Fatalf("err = %v, want the dangling extends naming the sealed profile", err)
	}
}

func TestSealResolvesIdentically(t *testing.T) {
	for _, c := range sealCases {
		t.Run(c.name, func(t *testing.T) {
			before, after, sealed := sealRoundTrip(t, c.source, map[string]string{"llm": c.llm, "llm/extra": sealExtra})
			assertSealEquivalent(t, before, after)
			sourceView, err := LoadStack("", false, before.Stack[len(before.Stack)-1].Path)
			if err != nil {
				t.Fatal(err)
			}
			source := flat(sourceView)
			if got, want := issueKeys(ValidateOwn(sealed)), issueKeys(ValidateOwn(source)); !slices.Equal(got, want) {
				t.Fatalf("sealed findings %v differ from the source's %v", got, want)
			}
			if is := SetAndUnset(sealed); len(is) != 0 {
				t.Fatalf("the sealed file contradicts itself: %v", is)
			}
			if c.strictOK && len(ValidateOwn(sealed)) != 0 {
				t.Fatalf("a clean source must seal clean: %v", ValidateOwn(sealed))
			}
			for name, want := range c.wantUnset {
				if got := []string(sealed.Profiles[name].Unset); !slices.Equal(got, want) {
					t.Errorf("%s: sealed unset = %q, want %q", name, got, want)
				}
				for _, k := range want {
					if envname.Has(sealed.Profiles[name].Env, k) {
						t.Errorf("%s: sealed env still defines fenced %s", name, k)
					}
				}
			}
		})
	}
}

func TestSealIsDeterministicAndPlain(t *testing.T) {
	before, _, _ := sealRoundTrip(t, "publish: true\nremotes:\n  llm:\n    url: https://example.invalid/llm.yaml\nprofiles:\n  team/base:\n    env:\n      K: v\n", map[string]string{"llm": "profiles:\n  base:\n    env:\n      OTHER: keep\n"})
	header := []string{
		"sealed from team.yaml",
		"llm: https://example.invalid/llm.yaml (commit abc123)",
		"llm: https://a.example/x\ny",
	}
	first, err := Seal(before, header)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Seal(before, header)
	if err != nil || !strings.Contains(string(first), "# sealed from team.yaml\n# llm: https://example.invalid/llm.yaml (commit abc123)\n# llm: https://a.example/x y\nsealed: 1\nprofiles:\n") {
		t.Fatalf("header or document order wrong:\n%s", first)
	}
	if !strings.Contains(string(first), "# llm: https://a.example/x y\n") {
		t.Fatalf("a source with a line break must stay one comment line:\n%s", first)
	}
	for _, line := range strings.Split(string(first), "\n") {
		if line == "y" {
			t.Fatalf("a header line break leaked into the document as YAML:\n%s", first)
		}
	}
	if !slices.Equal(first, second) {
		t.Fatalf("sealing the same view twice must give the same bytes")
	}
	for _, gone := range []string{"remotes:", "publish:", "pulled-at"} {
		if strings.Contains(string(first), gone) {
			t.Errorf("sealed document carries %q:\n%s", gone, first)
		}
	}
	kind, unknown, err := InspectFile(first)
	if err != nil || kind != FileSealed || len(unknown) != 0 {
		t.Fatalf("InspectFile(sealed) = %v, %v, %v; want a standalone snapshot", kind, unknown, err)
	}
}

func TestSealInheritedRemoteExpansion(t *testing.T) {
	const source = `remotes:
  team:
    url: file:./remote.yaml
    no_prefix: true
`
	const remote = `profiles:
  base:
    env: {Z: one, H: $Z}
  child:
    extends: base
    env: {Z: two}
`
	before, after, _ := sealRoundTrip(t, source, map[string]string{"team": remote})
	expand := func(view StackView, name string) string {
		t.Helper()
		r, err := view.Resolve([]string{name})
		if err != nil {
			t.Fatal(err)
		}
		env, err := ExpandResolved(r, nil)
		if err != nil {
			t.Fatal(err)
		}
		return env["H"]
	}
	for name, want := range map[string]string{"base": "one", "child": "two"} {
		if expand(before, name) != want {
			t.Fatalf("%s: unexpected source expansion of H", name)
		}
		if expand(after, name) != want {
			t.Errorf("%s: seal changed the expansion of H", name)
		}
	}
}

// A standalone snapshot keeps the restricted expression until composition.
func TestSealExpandsRemoteValuesByTheRemoteRules(t *testing.T) {
	t.Setenv("HOME", "/home/me")
	v := remoteView(
		Profile{Env: map[string]string{"A": "a$b", "L": "$$x", "H": "${HOME}/c"}},
		Profile{Env: map[string]string{"b": "1", "U": "${HOME}"}},
		RemoteRecord{URL: "github:team/llm"},
	)
	out, err := Seal(v, nil)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "sealed.yaml")
	if err := os.WriteFile(path, out, 0o600); err != nil {
		t.Fatal(err)
	}
	sealed, err := LoadStack("", false, path)
	if err != nil {
		t.Fatal(err)
	}
	r, err := sealed.Resolve([]string{"llm/p"})
	if err != nil {
		t.Fatal(err)
	}
	// Keep expressions editable; only composition can supply the winning b.
	if !strings.Contains(string(out), "A: a$b") || !strings.Contains(string(out), "L: $$x") || !strings.Contains(string(out), "llm: [A, H, L]") {
		t.Errorf("sealed file does not carry the restricted expressions:\n%s", out)
	}
	got, err := ExpandResolved(r, map[string]string{"HOME": "/home/me"})
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{"A": "a1", "L": "$x", "H": "/c", "U": "/home/me"} {
		if got[k] != want {
			t.Errorf("%s = %q, want %q\n%s", k, got[k], want, out)
		}
	}
}

func TestSealRefusesRemotePolicyViolations(t *testing.T) {
	tests := []struct {
		name   string
		remote Profile
		global Profile
		want   string
		// wantStep is what the refusal tells the user to do, carried apart
		// from the fact and kept through the context seal wraps it in.
		wantStep string
	}{
		{"secret reference", Profile{Env: map[string]string{"H": "k=${API}"}}, Profile{Env: map[string]string{"API": "s"}, Marked: map[string]bool{"API": true}}, "references secret API", "patch H in your layer"},
		{"dangerous key", Profile{Env: map[string]string{"PATH": "/evil"}}, Profile{}, "remote content sets PATH (remote:llm), which can change what runs", "allow_keys"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Seal(remoteView(tt.remote, tt.global, RemoteRecord{URL: "github:team/llm"}), nil)
			var pe *PolicyError
			// The refusal reaches the caller inside the context that names
			// the profile; what to do about it is its next step.
			if !errors.As(err, &pe) || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want a PolicyError naming %q", err, tt.want)
			}
			if step, has := apperr.HintOf(err); !has || !strings.Contains(step.Text, tt.wantStep) {
				t.Fatalf("next step = %+v (found %v), want one naming %q", step, has, tt.wantStep)
			}
		})
	}
}

func TestSealProfileFields(t *testing.T) {
	_, after, file := sealRoundTrip(t, `profiles:
  base:
    description: Shared settings
    requires: [~NEEDED]
  child:
    extends: base
    requires: EXTRA
`, nil)
	if after.Description("base") != "Shared settings" || after.Description("child") != "" {
		t.Error("sealed descriptions must stay with their declaring profiles")
	}
	child := file.Profiles["child"]
	if !slices.Equal(child.Extends, []string{"base"}) || len(child.Requires) != 1 || child.Requires[0].Name != "EXTRA" {
		t.Error("child must extend base and declare only EXTRA")
	}
	got, err := after.Resolve([]string{"child"})
	if err != nil {
		t.Fatal(err)
	}
	want := []Requirement{{Name: "EXTRA", Profile: "child"}, {Name: "NEEDED", Secret: true, Profile: "base"}}
	if !slices.Equal(got.Requires, want) {
		t.Error("sealed requirements lost their names, marks or declaring profiles")
	}
}

func TestSealCompositionRoundTrip(t *testing.T) {
	before, after, _ := sealRoundTrip(t, `remotes: {team: {url: 'file:./team.yml', no_prefix: true}}
profiles:
  base: {env: {Z: one}, unset: [OLD]}
  child: {extends: base, env: {Z: two, OLD: back}}
  other: {env: {Z: three}}
  combo: {extends: [child, other]}
`, map[string]string{"team": `profiles: {base: {env: {Z: zero, H: $Z, OLD: gone}}}`})
	for _, v := range []StackView{before, after} {
		for names, want := range map[string]string{"base": "one", "child": "two", "combo": "three", "base other": "three", "child other": "three", "other child": "two", "other": "three"} {
			r, err := v.Resolve(strings.Fields(names))
			if err != nil {
				t.Fatal(err)
			}
			e, err := ExpandResolved(r, nil)
			if err != nil {
				t.Fatal(err)
			}
			if names == "base" && envname.Has(e, "OLD") || names == "child" && e["OLD"] != "back" {
				t.Errorf("wrong fence for %s", names)
			}
			if e["Z"] != want || names != "other" && e["H"] != want || names == "other" && envname.Has(e, "H") {
				t.Errorf("composition changed for %s", names)
			}
		}
	}
}

const restrictedSample = `sealed: 1
profiles:
  p: {env: {H: $Z, Z: one}, restricted: {team/sub: [H]}}
  other: {env: {~Z: two}}
  local: {extends: p, env: {H: $Z}}
`

func TestSealedLoadBoundaries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(restrictedSample), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFile(path); err == nil {
		t.Error("ordinary load accepted snapshot")
	}
	if _, err := LoadStack(path, false, ""); err == nil {
		t.Error("global accepted snapshot")
	}
	if _, err := LoadStack("", false, path); err != nil {
		t.Fatal(err)
	}
}
func TestSealedWinnerPolicy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(restrictedSample), 0600); err != nil {
		t.Fatal(err)
	}
	v, err := LoadStack("", false, path)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"p", "local"} {
		r, err := v.Resolve([]string{name, "other"})
		if err != nil {
			t.Fatal(err)
		}
		_, err = ExpandResolved(r, nil)
		if name == "p" && (err == nil || !strings.Contains(err.Error(), "remote:team/sub")) || name == "local" && err != nil {
			t.Errorf("wrong policy for %s", name)
		}
	}
}

func TestSealedCacheIsolation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snapshot.yaml")
	if err := os.WriteFile(path, []byte(restrictedSample), 0600); err != nil {
		t.Fatal(err)
	}
	rs := store.FileRemotes(path)
	cache := []byte("profiles: {p: {env: {H: stale}}}")
	if err := WriteRemoteContent(rs, "team", cache); err != nil {
		t.Fatal(err)
	}
	v, err := LoadStack("", false, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Warnings) != 0 || len(v.Stack) != 1 {
		t.Error("snapshot consulted unrelated cache")
	}
	if _, err = Seal(v, nil); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(rs.ContentPath("team")); err != nil || !slices.Equal(b, cache) {
		t.Error("cache changed")
	}
}

func TestSealedExpressionOrigins(t *testing.T) {
	_, view, _ := sealRoundTrip(t, `remotes: {team: {url: 'file:./r.yaml', no_prefix: true}}
profiles:
  p: {env: {MID: $PROCESS, b: '1'}}
  override: {env: {b: '2'}}
  secret: {env: {~b: private}}
`, map[string]string{"team": `profiles: {p: {env: {H: '${b:-fallback}', A: 'a$b', L: '$$x', SELF: '$SELF', M: '$MID', DIRECT: '$PROCESS'}}}`})
	for _, name := range []string{"override", "secret"} {
		r, err := view.Resolve([]string{"p", name})
		if err != nil {
			t.Fatal(err)
		}
		e, err := ExpandResolved(r, map[string]string{"PROCESS": "ok", "SELF": "bad"})
		if name == "secret" {
			if err == nil {
				t.Error("secret condition allowed")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		for k, want := range map[string]string{"H": "2", "A": "a2", "L": "$x", "SELF": "", "DIRECT": "", "M": "ok"} {
			if got, ok := e[k]; !ok || got != want {
				t.Errorf("wrong expansion for %s", k)
			}
		}
	}
}
