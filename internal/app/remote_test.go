package app

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/neiromaster/enver/internal/app/remotes"
	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/remote/plan"
	"github.com/neiromaster/enver/internal/remote/source"
	"github.com/neiromaster/enver/internal/resolve"
	"github.com/neiromaster/enver/internal/store"
)

func TestUnmetRequirementsUsesCanonicalRemoteOrder(t *testing.T) {
	t.Setenv("K", "")
	if err := os.Unsetenv("K"); err != nil {
		t.Fatal(err)
	}
	const unset = "profiles: {p: {unset: [K]}}"
	const set = "profiles: {p: {env: {K: supplied}, requires: [K]}}"
	layer := func(kind resolve.LayerKind, record, body string) resolve.Layer {
		doc, err := model.DecodeRemote([]byte(body), record)
		if err != nil {
			t.Fatal(err)
		}
		return resolve.Layer{Kind: kind, Record: record, Doc: doc}
	}
	p := plan.Plan{Root: "a", Steps: []plan.Step{{Path: "a", Kind: plan.Fetch, Record: model.Record{NoPrefix: true}, Content: []byte(set)}}}
	for _, tc := range []struct {
		name    string
		stack   resolve.Stack
		missing bool
	}{
		{"later root", resolve.Stack{layer(resolve.Remote, "z", unset)}, true},
		{"child above parent", resolve.Stack{layer(resolve.Remote, "z", set), layer(resolve.Remote, "z/b", unset)}, true},
		{"subtree before sibling root", resolve.Stack{
			layer(resolve.Remote, "z", unset),
			layer(resolve.Remote, "z/b", set),
			layer(resolve.Remote, "z-other", unset),
		}, true},
		{"local above global", resolve.Stack{layer(resolve.Remote, "z", unset), layer(resolve.Global, "", unset), layer(resolve.Local, "", set)}, false},
		{"user above plan", resolve.Stack{layer(resolve.Global, "", unset)}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := unmetRequirements(p, PullOptions{View: config.StackView{Stack: tc.stack}})
			if err != nil {
				t.Fatal(err)
			}
			if tc.missing {
				if len(got) != 1 || got[0] != (need{name: "K", profile: "p"}) {
					t.Fatal("expected K (p) as the only unmet requirement")
				}
			} else if len(got) != 0 {
				t.Fatal("unexpected unmet requirement")
			}
		})
	}
}

// screenContent declares a tree that exercises every line of the trust
// screen: a dangerous key, two unmet requirements and a child record on a new
// host.
const screenContent = `profiles:
  base:
    env:
      BASE: "1"
  glm:
    extends: base
    requires: [API_TOKEN, DATABASE_URL]
    env:
      MODEL: glm-4
      PATH: /opt/x
remotes:
  extra:
    url: https://cdn.example.net/base.yaml
`

const screenChild = `profiles:
  base:
    env:
      CHILD: "1"
`

func wantsCode(t *testing.T, err error, code apperr.Code) {
	t.Helper()
	if err == nil {
		t.Fatal("want an error, got nil")
	}
	if got := apperr.CodeOf(err); got != code {
		t.Fatalf("code = %d, want %d (err: %v)", got, code, err)
	}
}

// The name a source registers under: derived from the source when the user
// named none, explicit when named, refused with a usage error when the source
// has none or the derived one is unusable or already taken.
func TestAddName(t *testing.T) {
	existing := map[string]config.RemoteRecord{
		"presets": {URL: "https://example.com/presets.yaml"},
	}
	for _, tc := range []struct {
		name     string
		raw      string
		as       string
		want     string
		wantErr  string
		wantHint string
	}{
		{name: "github derives the repo name", raw: "github:team/presets2", want: "presets2"},
		{name: "gist derives gist- and its id", raw: "gist:someone/abc123", want: "gist-abc123"},
		{name: "explicit name wins", raw: "https://example.com/x.yaml", as: "llm", want: "llm"},
		{name: "file needs a name", raw: "file:./enver.yaml", wantErr: "a name is required for a file: source; pass --as <name>"},
		{name: "https needs a name", raw: "https://example.com/x.yaml", wantErr: "a name is required for an https: source; pass --as <name>"},
		{name: "occupied derived name", raw: "github:team/presets", wantErr: `remote "presets" already exists; pass --as <name> to register it under another name`},
		{name: "explicit name may re-register", raw: "github:team/presets", as: "presets", want: "presets"},
		{name: "invalid derived name", raw: "github:team/my.repo", wantErr: "not a valid record name", wantHint: "pass --as <name>"},
		{name: "unparseable source", raw: "not a source", wantErr: "no scheme"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := AddName(tc.raw, tc.as, existing)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("AddName: %v", err)
				}
				if got != tc.want {
					t.Fatalf("name = %q, want %q", got, tc.want)
				}
				return
			}
			wantsCode(t, err, apperr.Usage)
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.wantErr)
			}
			if tc.wantHint != "" {
				step, has := apperr.HintOf(err)
				if !has || !strings.Contains(step.Text, tc.wantHint) {
					t.Fatalf("hint = %+v (found %v), want %q", step, has, tc.wantHint)
				}
			}
		})
	}
}

func TestAddNameDerivedGitHubDoesNotCollide(t *testing.T) {
	name, err := AddName("github:other/presets", "", map[string]config.RemoteRecord{"presets2": {URL: "x"}})
	if err != nil || name != "presets" {
		t.Fatalf("AddName = (%q, %v), want presets", name, err)
	}
}

// The screen says what the remote connects, what it runs and what it needs,
// and its lines that carry nothing are left out.
func TestPullTrustScreen(t *testing.T) {
	f := newPullFixture(t)
	opts := f.options(t, true, func(url string, exact bool) ([]byte, error) {
		switch url {
		case "https://raw.githubusercontent.com/team/presets/" + pinSHA + "/enver.yaml":
			return []byte(screenContent), nil
		case "https://cdn.example.net/base.yaml":
			return []byte(screenChild), nil
		}
		t.Errorf("unexpected fetch of %s", url)
		return nil, nil
	})
	opts.Guard = &AddGuard{Yes: true}

	summary, err := Pull("github:team/presets@v1.2.0", "presets", opts)
	if err != nil {
		t.Fatalf("Pull: %v", err)
	}
	lines := []string{
		`✓ presets ← github:team/presets @ v1.2.0 (commit ` + pinSHA + `)`,
		"  profiles: presets/base, presets/glm",
		"  new hosts: cdn.example.net",
		"  keys that can change what runs: presets/glm/PATH",
		"  needs from you: API_TOKEN (presets/glm), DATABASE_URL (presets/glm)",
		"  hint: enver edit presets/glm, or enver import <file> presets/glm",
		"  next: enver x presets/glm -- <command>",
		`  ✓ presets/extra ← https://cdn.example.net/base.yaml` + "\n",
		"    profiles: presets/extra/base",
	}
	for _, want := range lines {
		if !strings.Contains(summary, want) {
			t.Errorf("screen misses %q:\n%s", want, summary)
		}
	}
	if !strings.Contains(summary, `remote "presets": sets keys that can change what runs`) {
		t.Errorf("screen misses the gate warning:\n%s", summary)
	}
}

func TestPullTrustScreenOmitsEmptyLines(t *testing.T) {
	f := newPullFixture(t)
	opts := f.options(t, true, func(string, bool) ([]byte, error) {
		return []byte(goodRemoteContent), nil
	})
	opts.Guard = &AddGuard{}

	summary, err := Pull("github:someone/llm-profiles@v2", "llm", opts)
	if err != nil {
		t.Fatalf("Pull: %v", err)
	}
	for _, want := range []string{
		`✓ llm ← github:someone/llm-profiles @ v2 (commit ` + pinSHA + `)`,
		"  profiles: llm/ollama, llm/qwen",
		"  next: enver x llm/ollama -- <command>",
	} {
		if !strings.Contains(summary, want) {
			t.Errorf("screen misses %q:\n%s", want, summary)
		}
	}
	for _, absent := range []string{"new hosts:", "keys that can change what runs:", "needs from you:", "  hint:"} {
		if strings.Contains(summary, absent) {
			t.Errorf("screen prints %q with nothing to show:\n%s", absent, summary)
		}
	}
}

// A host no saved record knows is a question: refused outside a terminal
// unless --yes, asked in a terminal, allowed once --yes is given.
func TestPullNewHostGuard(t *testing.T) {
	setup := func(t *testing.T, fetch func(string, bool) ([]byte, error)) (*pullFixture, PullOptions) {
		t.Helper()
		f := newPullFixture(t)
		opts := f.options(t, true, fetch)
		return f, opts
	}
	serve := func(t *testing.T) func(string, bool) ([]byte, error) {
		return func(url string, exact bool) ([]byte, error) {
			switch url {
			case "https://raw.githubusercontent.com/team/presets/" + pinSHA + "/enver.yaml":
				return []byte(screenContent), nil
			case "https://cdn.example.net/base.yaml":
				return []byte(screenChild), nil
			}
			t.Errorf("unexpected fetch of %s", url)
			return nil, nil
		}
	}

	t.Run("non-interactive refuses naming the host and --yes", func(t *testing.T) {
		childFetched := false
		f, opts := setup(t, func(url string, exact bool) ([]byte, error) {
			if strings.Contains(url, "cdn.example.net") {
				childFetched = true
			}
			return serve(t)(url, exact)
		})
		opts.Guard = &AddGuard{}
		_, err := Pull("github:team/presets@v1.2.0", "presets", opts)
		wantsCode(t, err, apperr.Usage)
		if want := `remote "presets" declares a new host cdn.example.net`; err.Error() != want {
			t.Fatalf("err = %v, want %q", err, want)
		}
		step, has := apperr.HintOf(err)
		if !has || !strings.Contains(step.Text, "--yes") {
			t.Fatalf("hint = %+v (found %v), want --yes", step, has)
		}
		if childFetched {
			t.Fatal("a refused new host must not be fetched")
		}
		if _, ok := f.remotes(t, f.globalPath)["presets"]; ok {
			t.Fatal("a refused add must not write the record")
		}
		if _, ok := readOrMissing(t, store.DefaultRemotes().ContentPath("presets")); ok {
			t.Fatal("a refused add must not store content")
		}
	})

	t.Run("--yes accepts and prints the host line", func(t *testing.T) {
		f, opts := setup(t, serve(t))
		opts.Guard = &AddGuard{Yes: true}
		summary, err := Pull("github:team/presets@v1.2.0", "presets", opts)
		if err != nil {
			t.Fatalf("Pull: %v", err)
		}
		if !strings.Contains(summary, "  new hosts: cdn.example.net") {
			t.Errorf("screen misses the new host:\n%s", summary)
		}
		if _, ok := f.remotes(t, f.globalPath)["presets"]; !ok {
			t.Fatal("an accepted add must write the record")
		}
	})

	t.Run("interactive asks once and proceeds", func(t *testing.T) {
		_, opts := setup(t, serve(t))
		var titles []string
		opts.Guard = &AddGuard{Ask: func(title string, defaultYes bool) (bool, error) {
			titles = append(titles, title+" "+map[bool]string{true: "yes", false: "no"}[defaultYes])
			return true, nil
		}}
		if _, err := Pull("github:team/presets@v1.2.0", "presets", opts); err != nil {
			t.Fatalf("Pull: %v", err)
		}
		if len(titles) != 1 || titles[0] != `Add remote "presets"? yes` {
			t.Fatalf("questions = %q, want one Add remote \"presets\"? defaulting yes", titles)
		}
	})

	t.Run("interactive decline writes nothing", func(t *testing.T) {
		f, opts := setup(t, serve(t))
		opts.Guard = &AddGuard{Ask: func(string, bool) (bool, error) { return false, nil }}
		summary, err := Pull("github:team/presets@v1.2.0", "presets", opts)
		if err != nil {
			t.Fatalf("declined add must not error: %v", err)
		}
		if summary != "" {
			t.Errorf("declined add prints nothing, got %q", summary)
		}
		if _, ok := f.remotes(t, f.globalPath)["presets"]; ok {
			t.Fatal("a declined add must not write the record")
		}
	})

	t.Run("a saved host is not new", func(t *testing.T) {
		f, opts := setup(t, func(url string, exact bool) ([]byte, error) {
			switch url {
			case "https://raw.githubusercontent.com/team/presets/" + pinSHA + "/enver.yaml":
				return []byte("profiles:\n  a:\n    env:\n      K: v\nremotes:\n  child:\n    url: https://cdn.example.net/child.yaml\n"), nil
			case "https://cdn.example.net/child.yaml":
				return []byte("profiles:\n  b:\n    env:\n      J: w\n"), nil
			}
			t.Errorf("unexpected fetch of %s", url)
			return nil, nil
		})
		if err := config.WriteRemoteState(store.DefaultRemotes(), "older", config.RemoteState{URL: "https://cdn.example.net/older.yaml"}); err != nil {
			t.Fatal(err)
		}
		opts.Guard = &AddGuard{}
		if _, err := Pull("github:team/presets@v1.2.0", "presets", opts); err != nil {
			t.Fatalf("a host a saved sidecar knows must not be refused: %v", err)
		}
		if _, ok := f.remotes(t, f.globalPath)["presets"]; !ok {
			t.Fatal("the record was not written")
		}
	})

	t.Run("the root host is never new", func(t *testing.T) {
		f := newPullFixture(t)
		opts := f.options(t, true, func(url string, exact bool) ([]byte, error) {
			switch url {
			case "https://example.com/top.yaml":
				return []byte("profiles:\n  a:\n    env:\n      K: v\nremotes:\n  child:\n    url: https://example.com/child.yaml\n"), nil
			case "https://example.com/child.yaml":
				return []byte("profiles:\n  b:\n    env:\n      J: w\n"), nil
			}
			t.Errorf("unexpected fetch of %s", url)
			return nil, nil
		})
		opts.Guard = &AddGuard{}
		if _, err := Pull("https://example.com/top.yaml", "top", opts); err != nil {
			t.Fatalf("a child on the root host must not be refused: %v", err)
		}
	})
}

// A key that can steer what runs is a question like a new host, and an
// allow_keys grant already in the record answers it.
func TestPullDangerousKeyGuard(t *testing.T) {
	keyContent := "profiles:\n  base:\n    env:\n      PATH: /opt/x\n"
	t.Run("non-interactive refuses naming the key", func(t *testing.T) {
		f := newPullFixture(t)
		opts := f.options(t, true, func(string, bool) ([]byte, error) {
			return []byte(keyContent), nil
		})
		opts.Guard = &AddGuard{}
		_, err := Pull("https://example.com/k.yaml", "team", opts)
		wantsCode(t, err, apperr.Usage)
		if want := `remote "team" sets keys that can change what runs: team/base/PATH`; err.Error() != want {
			t.Fatalf("err = %v, want %q", err, want)
		}
		step, has := apperr.HintOf(err)
		if !has || !strings.Contains(step.Text, "--yes") {
			t.Fatalf("hint = %+v (found %v), want --yes", step, has)
		}
		if _, ok := f.remotes(t, f.globalPath)["team"]; ok {
			t.Fatal("a refused add must not write the record")
		}
		if _, ok := readOrMissing(t, store.DefaultRemotes().ContentPath("team")); ok {
			t.Fatal("a refused add must not store content")
		}
	})

	t.Run("--yes accepts and prints the key line", func(t *testing.T) {
		f := newPullFixture(t)
		opts := f.options(t, true, func(string, bool) ([]byte, error) {
			return []byte(keyContent), nil
		})
		opts.Guard = &AddGuard{Yes: true}
		summary, err := Pull("https://example.com/k.yaml", "team", opts)
		if err != nil {
			t.Fatalf("Pull: %v", err)
		}
		if !strings.Contains(summary, "  keys that can change what runs: team/base/PATH") {
			t.Errorf("screen misses the key line:\n%s", summary)
		}
		if _, ok := f.remotes(t, f.globalPath)["team"]; !ok {
			t.Fatal("an accepted add must write the record")
		}
	})

	t.Run("ask declining writes nothing", func(t *testing.T) {
		f := newPullFixture(t)
		opts := f.options(t, true, func(string, bool) ([]byte, error) {
			return []byte(keyContent), nil
		})
		opts.Guard = &AddGuard{Ask: func(string, bool) (bool, error) { return false, nil }}
		summary, err := Pull("https://example.com/k.yaml", "team", opts)
		if err != nil {
			t.Fatalf("declined add must not error: %v", err)
		}
		if summary != "" {
			t.Errorf("declined add prints nothing, got %q", summary)
		}
		if _, ok := f.remotes(t, f.globalPath)["team"]; ok {
			t.Fatal("a declined add must not write the record")
		}
	})

	t.Run("an allow_keys grant answers the key", func(t *testing.T) {
		f := newPullFixture(t)
		f.write(t, f.globalPath, "remotes:\n  team:\n    url: https://example.com/k.yaml\n    allow_keys: [PATH]\n")
		opts := f.options(t, true, func(string, bool) ([]byte, error) {
			return []byte(keyContent), nil
		})
		opts.Guard = &AddGuard{}
		summary, err := Pull("https://example.com/k.yaml", "team", opts)
		if err != nil {
			t.Fatalf("a granted key must not be refused: %v", err)
		}
		if strings.Contains(summary, "keys that can change what runs:") {
			t.Errorf("a granted key must not be listed:\n%s", summary)
		}
	})

	t.Run("one question covers host and key", func(t *testing.T) {
		f := newPullFixture(t)
		opts := f.options(t, true, func(url string, exact bool) ([]byte, error) {
			switch url {
			case "https://example.com/top.yaml":
				return []byte("profiles:\n  a:\n    env:\n      PATH: /opt/x\nremotes:\n  child:\n    url: https://cdn.example.net/child.yaml\n"), nil
			case "https://cdn.example.net/child.yaml":
				return []byte("profiles:\n  b:\n    env:\n      J: w\n"), nil
			}
			t.Errorf("unexpected fetch of %s", url)
			return nil, nil
		})
		var asked int
		opts.Guard = &AddGuard{Ask: func(string, bool) (bool, error) {
			asked++
			return true, nil
		}}
		if _, err := Pull("https://example.com/top.yaml", "top", opts); err != nil {
			t.Fatalf("Pull: %v", err)
		}
		if asked != 1 {
			t.Fatalf("questions = %d, want one for host and key together", asked)
		}
	})
}

// --dry-run prints the plan and touches neither the config nor the store.
func TestPullDryRunWritesNothing(t *testing.T) {
	f := newPullFixture(t)
	opts := f.options(t, true, func(url string, exact bool) ([]byte, error) {
		switch url {
		case "https://raw.githubusercontent.com/team/presets/" + pinSHA + "/enver.yaml":
			return []byte(screenContent), nil
		case "https://cdn.example.net/base.yaml":
			return []byte(screenChild), nil
		}
		t.Errorf("unexpected fetch of %s", url)
		return nil, nil
	})
	opts.Guard = &AddGuard{}
	opts.DryRun = true

	summary, err := Pull("github:team/presets@v1.2.0", "presets", opts)
	if err != nil {
		t.Fatalf("Pull --dry-run must not ask about a new host: %v", err)
	}
	for _, want := range []string{
		`plan for remote "presets":`,
		"  fetch presets ← github:team/presets @ v1.2.0 (commit " + pinSHA + ")",
		"    profiles: presets/base, presets/glm",
		`  fetch presets/extra ← https://cdn.example.net/base.yaml` + "\n",
		"    profiles: presets/extra/base",
		"  new hosts: cdn.example.net",
	} {
		if !strings.Contains(summary, want) {
			t.Errorf("plan misses %q:\n%s", want, summary)
		}
	}
	if _, ok := f.remotes(t, f.globalPath)["presets"]; ok {
		t.Fatal("dry run must not write the record")
	}
	if files := remoteFiles(t, f.remotesDir); len(files) != 0 {
		t.Fatalf("dry run stored %q", files)
	}
}

// remote diff shows the plan for a registered record and writes nothing.
func TestDiff(t *testing.T) {
	f := newPullFixture(t)
	f.write(t, f.globalPath, "remotes:\n  llm:\n    url: https://example.com/llm.yaml\n")
	if err := config.WriteRemoteContent(store.DefaultRemotes(), "llm", []byte("profiles:\n  stale:\n    env:\n      OLD: gone\n")); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteRemoteContent(store.DefaultRemotes(), "llm/stale", []byte("profiles:\n  old:\n    env:\n      OLD: gone\n")); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteRemoteState(store.DefaultRemotes(), "llm", config.RemoteState{URL: "https://example.com/llm.yaml", Ref: "", Commit: "c0", PulledAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	opts := f.options(t, true, func(url string, exact bool) ([]byte, error) {
		if url != "https://example.com/llm.yaml" {
			t.Errorf("unexpected fetch of %s", url)
		}
		return []byte(goodRemoteContent), nil
	})
	summary, err := Diff("llm", opts)
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	for _, want := range []string{
		`plan for remote "llm":`,
		"  fetch llm ← https://example.com/llm.yaml\n",
		"    profiles: llm/ollama, llm/qwen",
		"  sweep llm/stale",
	} {
		if !strings.Contains(summary, want) {
			t.Errorf("plan misses %q:\n%s", want, summary)
		}
	}
	if content, _ := readOrMissing(t, store.DefaultRemotes().ContentPath("llm")); !strings.Contains(content, "stale") {
		t.Fatal("diff must not replace stored content")
	}
	if st, _ := f.state(t, "llm"); st.Commit != "c0" {
		t.Fatalf("state = %+v, want the old sidecar untouched", st)
	}

	if _, err := Diff("nope", opts); err == nil || !strings.Contains(err.Error(), `remote "nope" is not registered`) {
		t.Fatalf("err = %v, want the not-registered refusal", err)
	}
}

// remote update --dry-run shows the plan the update would apply.
func TestPullUpdateDryRun(t *testing.T) {
	f := newPullFixture(t)
	f.write(t, f.globalPath, "remotes:\n  llm:\n    url: https://example.com/llm.yaml\n")
	if err := config.WriteRemoteContent(store.DefaultRemotes(), "llm", []byte(goodRemoteContent)); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteRemoteState(store.DefaultRemotes(), "llm", config.RemoteState{URL: "https://example.com/llm.yaml", Commit: "c0"}); err != nil {
		t.Fatal(err)
	}
	opts := f.options(t, true, func(string, bool) ([]byte, error) {
		return []byte("profiles:\n  other:\n    env:\n      K: v\n"), nil
	})
	opts.DryRun = true
	summary, err := PullUpdate("llm", opts)
	if err != nil {
		t.Fatalf("PullUpdate --dry-run: %v", err)
	}
	if !strings.Contains(summary, `plan for remote "llm":`) || !strings.Contains(summary, "fetch llm ← https://example.com/llm.yaml\n") {
		t.Fatalf("plan = %q", summary)
	}
	if content, _ := readOrMissing(t, store.DefaultRemotes().ContentPath("llm")); content != goodRemoteContent {
		t.Fatal("dry run must not replace stored content")
	}
	if st, _ := f.state(t, "llm"); st.Commit != "c0" {
		t.Fatalf("state = %+v, want the old sidecar untouched", st)
	}
}

// PullUpdateMany updates the named records, or every record when none is
// named, and keeps going past a failing one.
func TestPullUpdateMany(t *testing.T) {
	f := newPullFixture(t)
	f.write(t, f.globalPath, "remotes:\n  one:\n    url: https://example.com/one.yaml\n  two:\n    url: https://example.com/two.yaml\n")
	fetch := func(url string, exact bool) ([]byte, error) {
		if strings.Contains(url, "one") {
			return nil, errors.New("boom")
		}
		return []byte(goodRemoteContent), nil
	}
	opts := f.options(t, true, fetch)
	summary, err := PullUpdateMany([]string{"one", "two", "nope"}, opts)
	if err == nil {
		t.Fatal("a failing record must fail the run")
	}
	for _, want := range []string{`✓ remote "two" ←`, "\n✗ ", "boom", `remote "nope" is not registered`} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary misses %q:\n%s", want, summary)
		}
	}
	if _, ok := f.state(t, "two"); !ok {
		t.Fatal("the record after the failing one must still be updated")
	}

	one := f.options(t, true, func(string, bool) ([]byte, error) {
		return []byte(goodRemoteContent), nil
	})
	summary, err = PullUpdateMany([]string{"two"}, one)
	if err != nil || !strings.Contains(summary, `✓ remote "two" ←`) {
		t.Fatalf("PullUpdateMany(one name) = %q, %v", summary, err)
	}
	all := f.options(t, true, func(string, bool) ([]byte, error) {
		return []byte(goodRemoteContent), nil
	})
	summary, err = PullUpdateMany(nil, all)
	if err != nil || !strings.Contains(summary, `remote "one"`) || !strings.Contains(summary, `remote "two"`) {
		t.Fatalf("PullUpdateMany(all) = %q, %v", summary, err)
	}
}

// remote pin without a ref pins the record to the commit the sidecar already
// records, and rewrites the sidecar to the pinned source so the next update
// finds nothing to fetch.
func TestPinToSidecarCommit(t *testing.T) {
	const sha = "1f0c9ab000000000000000000000000000000001"
	f := newPullFixture(t)
	f.write(t, f.globalPath, "remotes:\n  presets:\n    url: github:team/presets\n    ref: HEAD\n")
	if err := config.WriteRemoteContent(store.DefaultRemotes(), "presets", []byte(goodRemoteContent)); err != nil {
		t.Fatal(err)
	}
	pulledAt := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	if err := config.WriteRemoteState(store.DefaultRemotes(), "presets", config.RemoteState{
		URL:              "https://raw.githubusercontent.com/team/presets/HEAD/enver.yaml",
		Ref:              "HEAD",
		RefKind:          source.RefHead,
		RevisionVerified: true,
		Commit:           sha,
		SHA256:           config.RemoteChecksum([]byte(goodRemoteContent)),
		PulledAt:         pulledAt,
	}); err != nil {
		t.Fatal(err)
	}
	opts := f.options(t, true, nil)
	summary, err := Pin("presets", "", opts)
	if err != nil {
		t.Fatalf("Pin: %v", err)
	}
	if want := `✓ pinned remote "presets" to ` + sha; !strings.Contains(summary, want) {
		t.Errorf("summary = %q, want %q", summary, want)
	}
	if rec := f.remotes(t, f.globalPath)["presets"]; rec.Ref != sha || rec.URL != "github:team/presets" {
		t.Fatalf("record = %+v, want ref %s", rec, sha)
	}
	st, ok := f.state(t, "presets")
	if !ok || st.Commit != sha || st.Ref != sha || st.URL != "https://raw.githubusercontent.com/team/presets/"+sha+"/enver.yaml" || !st.PulledAt.Equal(pulledAt) {
		t.Fatalf("state = %+v ok=%v, want the pinned source with the old commit and time", st, ok)
	}

	next := f.options(t, true, func(url string, exact bool) ([]byte, error) {
		t.Errorf("a pinned commit matches the sidecar and must not fetch %s", url)
		return nil, nil
	})
	summary, err = PullUpdate("presets", next)
	if err != nil {
		t.Fatalf("PullUpdate after pin: %v", err)
	}
	if !strings.Contains(summary, `remote "presets"`) || strings.Contains(summary, "warning:") {
		t.Fatalf("update after pin = %q, want an unchanged keep", summary)
	}
}

func TestPinChecksLayerAndOriginalSource(t *testing.T) {
	const a = "remotes:\n  presets:\n    url: github:team/presets\n"
	const b = "remotes:\n  presets:\n    url: github:other/presets\n"
	for _, tc := range []string{"repointed", "shadowed global", "different ref", "legacy", "missing", "pending", "corrupt", "changed declaration", "explicit", "matching"} {
		t.Run(tc, func(t *testing.T) {
			f := newPullFixture(t)
			f.write(t, f.globalPath, a)
			st := config.RemoteState{URL: "https://raw.githubusercontent.com/team/presets/HEAD/enver.yaml", Ref: "HEAD", Commit: pinSHA, RevisionVerified: true, SHA256: config.RemoteChecksum([]byte(goodRemoteContent))}
			switch tc {
			case "repointed", "explicit":
				f.write(t, f.globalPath, b)
			case "shadowed global":
				f.write(t, f.localPath, b)
				st.URL = "https://raw.githubusercontent.com/other/presets/HEAD/enver.yaml"
			case "different ref":
				st.Ref = "main"
			case "legacy":
				st.SHA256 = ""
			}
			opts := f.options(t, true, nil)
			opts.LayerPinned = true
			if tc == "changed declaration" {
				f.write(t, f.globalPath, b)
			}
			rs := opts.View.Store
			if err := config.WriteRemoteState(rs, "presets", st); err != nil {
				t.Fatal(err)
			}
			if tc != "missing" {
				body := goodRemoteContent
				if tc == "corrupt" {
					body += "# changed\n"
				}
				if err := config.WriteRemoteContent(rs, "presets", []byte(body)); err != nil {
					t.Fatal(err)
				}
			}
			if tc == "pending" {
				if err := config.BeginRemoteWrite(rs, "presets"); err != nil {
					t.Fatal(err)
				}
			}
			if tc == "matching" {
				for range 2 {
					if _, err := Pin("presets", "", f.options(t, true, nil)); err != nil || f.remotes(t, f.globalPath)["presets"].Ref != pinSHA {
						t.Fatal("normalized default HEAD should pin repeatedly")
					}
				}
				return
			}
			state := func() []byte {
				data, err := os.ReadFile(rs.StatePath("presets"))
				if err != nil {
					t.Fatal(err)
				}
				return data
			}
			beforeState := state()
			cache := rs.ContentPath("presets")
			before, present := readOrMissing(t, cache)
			global, _ := readOrMissing(t, f.globalPath)
			local, exists := readOrMissing(t, f.localPath)
			if tc == "explicit" {
				const sha = "2222222222222222222222222222222222222222"
				if _, err := Pin("presets", sha, opts); err != nil || !bytes.Equal(state(), beforeState) || f.remotes(t, f.globalPath)["presets"].Ref != sha {
					t.Fatal("explicit pin must change only the declaration")
				}
			} else {
				_, err := Pin("presets", "", opts)
				afterState := state()
				if err == nil || !bytes.Equal(afterState, beforeState) {
					t.Fatal("invalid pin changed state")
				}
				if got, ok := readOrMissing(t, f.globalPath); !ok || got != global {
					t.Fatal("invalid pin changed global config")
				}
			}
			if got, ok := readOrMissing(t, f.localPath); ok != exists || got != local {
				t.Fatal("pin changed local config")
			}
			if got, ok := readOrMissing(t, cache); ok != present || got != before || config.RemotePending(rs, "presets") != (tc == "pending") {
				t.Fatal("pin changed cached content or publication marker")
			}
		})
	}
}

func TestPinRechecksAfterTagLookup(t *testing.T) {
	f := newPullFixture(t)
	f.write(t, f.globalPath, "remotes:\n  presets:\n    url: github:team/presets\n")
	opts := f.options(t, true, nil)
	const changed = "remotes:\n  presets:\n    url: github:other/presets\n"
	opts.ResolveGitHubRef = func(string, string, string) (source.RefKind, string, error) {
		f.write(t, f.globalPath, changed)
		return source.RefTag, pinSHA, nil
	}
	if _, err := Pin("presets", "v1", opts); err == nil {
		t.Fatal("tag pin overwrote a changed declaration")
	}
	if got, _ := readOrMissing(t, f.globalPath); got != changed {
		t.Fatal("changed declaration not preserved")
	}
	if _, err := os.Stat(f.remotesDir); !os.IsNotExist(err) {
		t.Fatal("tag pin touched the store before checking the declaration")
	}
}

func TestPinToRef(t *testing.T) {
	f := newPullFixture(t)
	f.write(t, f.globalPath, "remotes:\n  presets:\n    url: github:team/presets\n    ref: v1.2.0\n")
	if err := config.WriteRemoteContent(store.DefaultRemotes(), "presets", []byte(goodRemoteContent)); err != nil {
		t.Fatal(err)
	}
	oldState := config.RemoteState{
		URL:              "https://raw.githubusercontent.com/team/presets/v1.2.0/enver.yaml",
		Ref:              "v1.2.0",
		Commit:           "c000000000000000000000000000000000000000",
		RevisionVerified: true,
		PulledAt:         time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
	}
	if err := config.WriteRemoteState(store.DefaultRemotes(), "presets", oldState); err != nil {
		t.Fatal(err)
	}
	opts := f.options(t, true, nil)
	summary, err := Pin("presets", "v1.3.0", opts)
	if err != nil {
		t.Fatalf("Pin: %v", err)
	}
	if !strings.Contains(summary, `✓ pinned remote "presets" to v1.3.0`) {
		t.Errorf("summary = %q", summary)
	}
	if rec := f.remotes(t, f.globalPath)["presets"]; rec.Ref != "v1.3.0" {
		t.Fatalf("record = %+v, want ref v1.3.0", rec)
	}
	if st, _ := f.state(t, "presets"); st != oldState {
		t.Fatalf("state = %+v, want the sidecar untouched until the next update", st)
	}

	next := f.options(t, true, func(url string, exact bool) ([]byte, error) {
		// The declaration keeps its ref but the fetch must use its exact commit.
		if want := "https://raw.githubusercontent.com/team/presets/" + pinSHA + "/enver.yaml"; url != want || !exact {
			t.Fatal("unexpected download URL or redirect policy")
		}
		return []byte(goodRemoteContent), nil
	})
	if _, err := PullUpdate("presets", next); err != nil {
		t.Fatalf("PullUpdate after pin: %v", err)
	}
	if st, _ := f.state(t, "presets"); st.Ref != "v1.3.0" {
		t.Fatalf("state = %+v, want the update recorded at v1.3.0", st)
	}
}

func TestPinShortTagIntent(t *testing.T) {
	for _, cached := range []bool{false, true} {
		name := "not downloaded"
		if cached {
			name = "same name branch"
		}
		t.Run(name, func(t *testing.T) {
			f := newPullFixture(t)
			f.write(t, f.globalPath, "remotes:\n  presets:\n    url: github:team/presets\n    ref: v1.3.0\n")
			const tag = "v1.3.0"
			rs := store.DefaultRemotes()
			if cached {
				if err := config.WriteRemoteContent(rs, "presets", []byte(goodRemoteContent)); err != nil {
					t.Fatal(err)
				}
				st := config.RemoteState{URL: "https://raw.githubusercontent.com/team/presets/v1.3.0/enver.yaml", Ref: tag, RefKind: source.RefBranch, Commit: pinSHA, RevisionVerified: true, SHA256: config.RemoteChecksum([]byte(goodRemoteContent))}
				if err := config.WriteRemoteState(rs, "presets", st); err != nil {
					t.Fatal(err)
				}
			}
			old, ok := f.state(t, "presets")
			if _, err := Pin("presets", tag, f.options(t, true, nil)); err != nil {
				t.Fatal(err)
			}
			rec := f.remotes(t, f.globalPath)["presets"]
			row := remoteStatus(rs, "presets", rec, 0)
			if rec.Ref != tag || row.RefKind != source.RefTag || !row.Pinned || row.Stale != cached || row.Pulled != cached {
				t.Error("offline list lost the tag or attributed old content to it")
			}
			rec.URL = "github:other/presets"
			if remoteStatus(rs, "presets", rec, 0).RefKind != "" {
				t.Error("pin escaped its source")
			}
			if _, err := Pin("presets", "", f.options(t, true, nil)); err == nil {
				t.Fatal("pinned an undownloaded tag by commit")
			}
			next := f.options(t, true, func(string, bool) ([]byte, error) {
				t.Error("downloaded replacement branch")
				return []byte(goodRemoteContent), nil
			})
			if cached && (len(next.View.Warnings) == 0 || !strings.Contains(next.View.Warnings[0].Text, "predates the tag pin")) {
				t.Error("same-name branch content was accepted without a divergence warning")
			}
			missing := errors.New("tag disappeared")
			next.ResolveGitHubRef = func(_, _, ref string) (source.RefKind, string, error) {
				if ref == "refs/tags/"+tag {
					return "", "", missing
				}
				return source.RefBranch, pinSHA, nil
			}
			if _, err := PullUpdate("presets", next); err == nil || !strings.Contains(err.Error(), missing.Error()) {
				t.Errorf("update did not require the missing tag: %v", err)
			}
			if st, found := f.state(t, "presets"); found != ok || st != old {
				t.Fatal("pin or failed update changed downloaded provenance")
			}
			gets := 0
			fetch := func(string, bool) ([]byte, error) { gets++; return []byte(goodRemoteContent), nil }
			for range 2 {
				if _, err := PullUpdate("presets", f.options(t, true, fetch)); err != nil {
					t.Fatal(err)
				}
			}
			row = remoteStatus(rs, "presets", f.remotes(t, f.globalPath)["presets"], 0)
			if gets != 1 || !row.Pulled || row.Stale || row.RefKind != source.RefTag {
				t.Error("successful update did not replace pin intent with tag provenance")
			}
			if _, err := Pin("presets", tag, f.options(t, true, nil)); err != nil {
				t.Fatal(err)
			}
			if remoteStatus(rs, "presets", f.remotes(t, f.globalPath)["presets"], 0).Stale {
				t.Error("repeated tag pin invalidated verified content")
			}
			if _, err := PullUpdate("presets", f.options(t, true, fetch)); err != nil || gets != 1 {
				t.Errorf("repeated pin did not keep verified tag: %v", err)
			}
			if _, err := Pin("presets", "", f.options(t, true, nil)); err != nil {
				t.Errorf("repeated pin blocked commit pin: %v", err)
			}

		})
	}
}

func TestPinRefusalsAndLayer(t *testing.T) {
	t.Run("no downloaded commit", func(t *testing.T) {
		f := newPullFixture(t)
		f.write(t, f.globalPath, "remotes:\n  llm:\n    url: https://example.com/llm.yaml\n")
		opts := f.options(t, true, nil)
		_, err := Pin("llm", "", opts)
		wantsCode(t, err, apperr.Config)
		if !strings.Contains(err.Error(), `remote "llm" has no downloaded commit to pin`) {
			t.Fatalf("err = %v, want the missing-commit refusal", err)
		}
		step, has := apperr.HintOf(err)
		if !has || step.Run == nil || step.Run.Verb != "remote pin" || len(step.Run.Args) != 2 || step.Run.Args[0] != "llm" || step.Run.Args[1] != "<ref>" {
			t.Fatalf("hint = %+v (found %v), want remote pin llm <ref>", step, has)
		}
	})

	t.Run("invalid ref is usage", func(t *testing.T) {
		f := newPullFixture(t)
		f.write(t, f.globalPath, "remotes:\n  presets:\n    url: github:team/presets\n")
		opts := f.options(t, true, nil)
		// GitHub refs may contain slashes, but not empty segments.
		_, err := Pin("presets", "a//b", opts)
		wantsCode(t, err, apperr.Usage)
	})

	t.Run("nested record has no declaration", func(t *testing.T) {
		f := newPullFixture(t)
		opts := f.options(t, true, nil)
		_, err := Pin("ollama/claude", "v1", opts)
		if err == nil || !strings.Contains(err.Error(), "not a top-level record") {
			t.Fatalf("err = %v, want the top-level refusal", err)
		}
		step, has := apperr.HintOf(err)
		if !has || step.Run == nil || step.Run.Verb != "remote pin" || strings.Join(step.Run.Args, " ") != "ollama" {
			t.Fatalf("hint = %+v (found %v), want remote pin ollama", step, has)
		}
	})

	t.Run("closest declaration is pinned without a layer flag", func(t *testing.T) {
		f := newPullFixture(t)
		f.write(t, f.globalPath, "remotes:\n  presets:\n    url: github:team/presets\n    ref: v1.0.0\n")
		f.write(t, f.localPath, "remotes:\n  presets:\n    url: github:team/presets\n    ref: v1.1.0\n")
		opts := f.options(t, true, nil)
		if _, err := Pin("presets", "v2.0.0", opts); err != nil {
			t.Fatalf("Pin: %v", err)
		}
		if rec := f.remotes(t, f.localPath)["presets"]; rec.Ref != "v2.0.0" {
			t.Fatalf("local record = %+v, want ref v2.0.0", rec)
		}
		if rec := f.remotes(t, f.globalPath)["presets"]; rec.Ref != "v1.0.0" {
			t.Fatalf("global record = %+v, want it untouched", rec)
		}
	})
}

// A refresh compares each record with its source; a plain listing never calls
// the lookups.
func TestRefreshRemoteStatuses(t *testing.T) {
	const (
		sha1 = "1111111111111111111111111111111111111111"
		sha2 = "2222222222222222222222222222222222222222"
	)
	t.Run("pinned tag offers a newer tag", func(t *testing.T) {
		rows := []RemoteStatus{{Name: "presets", URL: "github:team/presets", Ref: "v1.2.0", RefKind: source.RefTag, Pinned: true}}
		got := RefreshRemoteStatuses(rows, RemoteLookups{
			Tags: func(owner, repo string) ([]string, bool) {
				if owner != "team" || repo != "presets" {
					t.Errorf("Tags(%q, %q)", owner, repo)
				}
				return []string{"v1.2.0", "v1.3.0"}, true
			},
			HeadCommit: func(string, string) string {
				t.Error("a tag pin is compared with the tag list, not the head commit")
				return ""
			},
		})
		if got[0].Update != "v1.3.0" {
			t.Fatalf("update = %q, want v1.3.0", got[0].Update)
		}
	})
	t.Run("up-to-date tag has no update", func(t *testing.T) {
		rows := []RemoteStatus{{Name: "presets", URL: "github:team/presets", Ref: "v1.3.0", RefKind: source.RefTag, Pinned: true}}
		got := RefreshRemoteStatuses(rows, RemoteLookups{
			Tags:       func(string, string) ([]string, bool) { return []string{"v1.2.0", "v1.3.0"}, true },
			HeadCommit: func(string, string) string { return "" },
		})
		if got[0].Update != "" {
			t.Fatalf("update = %q, want none", got[0].Update)
		}
	})
	t.Run("unpinned HEAD compares the recorded commit with the branch", func(t *testing.T) {
		rows := []RemoteStatus{{Name: "presets", URL: "github:team/presets", Ref: "HEAD", Commit: sha1}}
		got := RefreshRemoteStatuses(rows, RemoteLookups{
			Tags:       func(string, string) ([]string, bool) { t.Error("HEAD is not compared with tags"); return nil, false },
			HeadCommit: func(string, string) string { return sha2 },
		})
		if got[0].Update != sha2 {
			t.Fatalf("update = %q, want %s", got[0].Update, sha2)
		}
		rows = []RemoteStatus{{Name: "presets", URL: "github:team/presets", Ref: "HEAD", Commit: sha2}}
		got = RefreshRemoteStatuses(rows, RemoteLookups{HeadCommit: func(string, string) string { return sha2 }})
		if got[0].Update != "" {
			t.Fatalf("update = %q, want none when the commit matches", got[0].Update)
		}
	})
	t.Run("a pinned commit offers a newer head commit", func(t *testing.T) {
		rows := []RemoteStatus{{Name: "presets", URL: "github:team/presets", Ref: sha1, Pinned: true}}
		got := RefreshRemoteStatuses(rows, RemoteLookups{HeadCommit: func(string, string) string { return sha2 }})
		if got[0].Update != sha2 {
			t.Fatalf("update = %q, want %s", got[0].Update, sha2)
		}
	})
	t.Run("a branch pin and a non-github source are not checked", func(t *testing.T) {
		lookups := RemoteLookups{
			Tags:       func(string, string) ([]string, bool) { t.Error("must not ask"); return nil, false },
			HeadCommit: func(string, string) string { t.Error("must not ask"); return "" },
		}
		rows := []RemoteStatus{
			{Name: "a", URL: "github:team/presets", Ref: "main", Pinned: true},
			{Name: "b", URL: "https://example.com/x.yaml"},
		}
		got := RefreshRemoteStatuses(rows, lookups)
		for _, row := range got {
			if row.Update != "" {
				t.Fatalf("row %s update = %q, want none", row.Name, row.Update)
			}
		}
	})
	t.Run("no lookup functions is a no-op", func(t *testing.T) {
		rows := []RemoteStatus{{Name: "a", URL: "github:team/presets", Ref: "v1.0.0", Pinned: true}}
		if got := RefreshRemoteStatuses(rows, RemoteLookups{}); got[0].Update != "" {
			t.Fatalf("update = %q, want none", got[0].Update)
		}
	})
}

func TestRemoteStatusesCarriesRecordURL(t *testing.T) {
	f := newPullFixture(t)
	f.write(t, f.globalPath, "remotes:\n  presets:\n    url: github:team/presets\n    ref: v1.2.0\n")
	view, err := config.LoadStack("", true, "")
	if err != nil {
		t.Fatalf("LoadStack: %v", err)
	}
	rows := RemoteStatuses(view)
	if len(rows) != 1 || rows[0].URL != "github:team/presets" {
		t.Fatalf("rows = %+v, want the record's spelling in URL", rows)
	}
	if _, _, ok := source.GitHubRepo(rows[0].URL); !ok {
		t.Fatalf("URL %q cannot seed a refresh lookup", rows[0].URL)
	}
}

func seedPinDownload(t *testing.T, raw, ref string) {
	t.Helper()
	url, resolved, err := source.ResolveRecord(raw, ref)
	if err != nil {
		t.Fatal(err)
	}
	rs := store.DefaultRemotes()
	data := []byte(goodRemoteContent)
	if err := config.WriteRemoteContent(rs, "presets", data); err != nil {
		t.Fatal(err)
	}
	st := config.RemoteState{URL: url, Ref: resolved, Commit: pinSHA, SHA256: config.RemoteChecksum(data)}
	if source.IsGitHub(raw) {
		st.RefKind, st.RevisionVerified = source.RefHead, true
	}
	if err := config.WriteRemoteState(rs, "presets", st); err != nil {
		t.Fatal(err)
	}
}

func TestPinCommitSource(t *testing.T) {
	const gist = "gist:someone/abc123/preset.yaml"
	for _, tc := range []struct {
		name, raw, ref  string
		literal, accept bool
	}{
		{"literal github", "github:team/presets", "HEAD", true, false},
		{"literal gist", gist, "", true, false},
		{"different gist revision", gist, strings.Repeat("a", 40), false, false},
		{"gist head", gist, "", false, true},
		{"gist revision", gist, pinSHA, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPullFixture(t)
			seedPinDownload(t, tc.raw, tc.ref)
			rs := store.DefaultRemotes()
			st, ok := config.ReadRemoteState(rs, "presets")
			if !ok {
				t.Fatal("missing state")
			}
			raw := tc.raw
			if tc.literal {
				raw = st.URL
			}
			body := "remotes:\n  presets:\n    url: " + raw + "\n    ref: \"" + tc.ref + "\"\n"
			f.write(t, f.globalPath, body)
			before, _ := readOrMissing(t, rs.StatePath("presets"))
			_, err := Pin("presets", "", f.options(t, true, nil))
			if tc.accept {
				if err != nil || f.remotes(t, f.globalPath)["presets"].Ref != pinSHA {
					t.Fatal("valid gist pin failed")
				}
				return
			}
			after, _ := readOrMissing(t, rs.StatePath("presets"))
			cfg, _ := readOrMissing(t, f.globalPath)
			if err == nil || before != after || cfg != body {
				t.Fatal("incompatible source or revision accepted or changed files")
			}
		})
	}
}

const pinDeclaration = "remotes:\n  presets:\n    url: github:team/presets\n"

func TestPinKeepsOtherLayerTag(t *testing.T) {
	f := newPullFixture(t)
	f.write(t, f.globalPath, pinDeclaration)
	f.write(t, f.localPath, strings.Replace(pinDeclaration, "team/", "other/", 1))
	seedPinDownload(t, "github:team/presets", "")
	if _, err := Pin("presets", "stable", f.options(t, false, nil)); err != nil {
		t.Fatal(err)
	}
	opts := f.options(t, true, nil)
	opts.LayerPinned = true
	if _, err := Pin("presets", "", opts); err != nil {
		t.Fatal(err)
	}
	meta, err := config.ReadRemoteMetadata(store.DefaultRemotes(), "presets")
	if err != nil || !meta.TagSelected("https://raw.githubusercontent.com/other/presets/stable/enver.yaml", "stable") || meta.Ref != pinSHA || meta.RefKind != source.RefCommit {
		t.Fatal("global pin lost local tag intent or global provenance")
	}
}

func TestPinConfigInCache(t *testing.T) {
	for _, name := range []string{"sibling", "alias"} {
		t.Run(name, func(t *testing.T) {
			f := newPullFixture(t)
			seedPinDownload(t, "github:team/presets", "")
			cfg := filepath.Join(f.remotesDir, "custom.yaml")
			f.write(t, cfg, pinDeclaration)
			if name == "alias" {
				if err := os.Symlink(cfg, f.globalPath); err != nil {
					t.Skip(err)
				}
			} else {
				f.globalPath = cfg
			}
			for _, ref := range []string{"", "stable"} {
				if _, err := Pin("presets", ref, f.options(t, true, nil)); err != nil {
					t.Fatal(err)
				}
				if ref == "" {
					ref = pinSHA
				}
				if f.remotes(t, cfg)["presets"].Ref != ref {
					t.Fatal("config target not updated")
				}
			}
		})
	}
}

func TestPinRetargetDuringLookup(t *testing.T) {
	f := newPullFixture(t)
	a, b := f.globalPath+".a", f.globalPath+".b"
	const other = pinDeclaration + "profiles:\n  other:\n    env: {}\n"
	f.write(t, a, pinDeclaration)
	f.write(t, b, other)
	if err := os.Symlink(a, f.globalPath); err != nil {
		t.Skip(err)
	}
	opts := f.options(t, true, nil)
	called := false
	opts.ResolveGitHubRef = func(string, string, string) (source.RefKind, string, error) {
		called = true
		if err := os.Remove(f.globalPath); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(b, f.globalPath); err != nil {
			t.Fatal(err)
		}
		return source.RefTag, pinSHA, nil
	}
	_, err := Pin("presets", "stable", opts)
	first, _ := readOrMissing(t, a)
	second, _ := readOrMissing(t, b)
	if !called || err == nil || first != pinDeclaration || second != other {
		t.Fatal("pin did not reject a retargeted config")
	}
	if _, err := os.Stat(f.remotesDir); !os.IsNotExist(err) {
		t.Fatal("retargeted pin touched cache")
	}
}

func TestPinRejectsConfigAliasingContent(t *testing.T) {
	f := newPullFixture(t)
	rs := store.DefaultRemotes()
	f.globalPath = rs.ContentPath("presets")
	f.write(t, f.globalPath, pinDeclaration)
	st := config.RemoteState{URL: "https://raw.githubusercontent.com/team/presets/HEAD/enver.yaml", Ref: "HEAD", Commit: pinSHA, RevisionVerified: true, SHA256: config.RemoteChecksum([]byte(pinDeclaration))}
	if err := config.WriteRemoteState(rs, "presets", st); err != nil {
		t.Fatal(err)
	}
	_, err := Pin("presets", "", f.options(t, true, nil))
	got, _ := readOrMissing(t, f.globalPath)
	if err == nil || got != pinDeclaration {
		t.Fatal("config write overwrote cached content")
	}
}

func TestPinIndependentTags(t *testing.T) {
	for _, name := range []string{"second pin", "other publication", "alternating publications"} {
		t.Run(name, func(t *testing.T) {
			f := newPullFixture(t)
			f.write(t, f.globalPath, pinDeclaration)
			f.write(t, f.localPath, strings.Replace(pinDeclaration, "team/", "other/", 1))
			if _, err := Pin("presets", "stable", f.options(t, false, nil)); err != nil {
				t.Fatal(err)
			}
			if name == "alternating publications" {
				local := f.options(t, false, func(string, bool) ([]byte, error) { return []byte(goodRemoteContent), nil })
				if _, err := PullUpdate("presets", local); err != nil {
					t.Fatal(err)
				}
			}
			opts := f.options(t, true, nil)
			opts.LayerPinned = true
			if _, err := Pin("presets", "v1.3.0", opts); err != nil {
				t.Fatal(err)
			}
			if name != "second pin" {
				if err := os.Remove(f.localPath); err != nil {
					t.Fatal(err)
				}
				opts = f.options(t, true, func(string, bool) ([]byte, error) { return []byte(goodRemoteContent), nil })
				p, err := buildPlan("presets", opts.Target.Remotes["presets"], opts)
				if err != nil {
					t.Fatal(err)
				}
				for range 2 {
					if err := remotes.Apply(p, opts.applyOptions(nil)); err != nil {
						t.Fatal(err)
					}
				}
				row := remoteStatus(opts.View.Store, "presets", opts.Target.Remotes["presets"], 0)
				if row.Stale || !row.Pulled || row.RefKind != source.RefTag {
					t.Fatal("published tag selection not consumed")
				}
				f.write(t, f.localPath, "remotes:\n  presets:\n    url: github:other/presets\n    ref: stable\n")
			}
			next := f.options(t, false, func(string, bool) ([]byte, error) {
				t.Error("downloaded replacement branch")
				return []byte(goodRemoteContent), nil
			})
			next.ResolveGitHubRef = func(_, _, ref string) (source.RefKind, string, error) {
				if ref == "refs/tags/stable" {
					return "", "", errors.New("tag disappeared")
				}
				return source.RefBranch, pinSHA, nil
			}
			if _, err := PullUpdate("presets", next); err == nil || !strings.Contains(err.Error(), "tag disappeared") {
				t.Fatal("lost local tag selection")
			}
		})
	}
}

func TestPinIndependentTagsCommitDisplacement(t *testing.T) {
	f := newPullFixture(t)
	f.write(t, f.globalPath, pinDeclaration+"    ref: stable\n")
	f.write(t, f.localPath, pinDeclaration+"    ref: stable\n")
	opts := f.options(t, false, func(string, bool) ([]byte, error) { return []byte(goodRemoteContent), nil })
	if _, err := PullUpdate("presets", opts); err != nil {
		t.Fatal(err)
	}
	if _, err := Pin("presets", "", f.options(t, false, nil)); err != nil {
		t.Fatal(err)
	}
	row := remoteStatus(opts.View.Store, "presets", f.remotes(t, f.globalPath)["presets"], 0)
	if row.RefKind != source.RefTag || !row.Stale || !row.Pinned {
		t.Fatal("commit pin discarded the other layer's tag namespace")
	}
}

func TestPinIndependentTagsStalePlan(t *testing.T) {
	f := newPullFixture(t)
	f.write(t, f.globalPath, pinDeclaration)
	if _, err := Pin("presets", "v1.3.0", f.options(t, true, nil)); err != nil {
		t.Fatal(err)
	}
	opts := f.options(t, true, func(string, bool) ([]byte, error) { return []byte(goodRemoteContent), nil })
	p, err := buildPlan("presets", opts.Target.Remotes["presets"], opts)
	if err != nil {
		t.Fatal(err)
	}
	f.write(t, f.localPath, strings.Replace(pinDeclaration, "team/", "zteam/", 1))
	if _, err := Pin("presets", "stable", f.options(t, false, nil)); err != nil {
		t.Fatal(err)
	}
	rs := opts.View.Store
	before, _ := readOrMissing(t, rs.StatePath("presets"))
	if err := remotes.Apply(p, opts.applyOptions(nil)); err == nil || !strings.Contains(err.Error(), "changed during download") {
		t.Fatal("stale plan did not reject another source's pin")
	}
	if after, _ := readOrMissing(t, rs.StatePath("presets")); after != before {
		t.Fatal("rejected publication modified selections")
	}
	if _, ok := readOrMissing(t, rs.ContentPath("presets")); ok {
		t.Fatal("rejected publication changed cached content")
	}
}

func TestPinHistoricalCommit(t *testing.T) {
	f := newPullFixture(t)
	f.write(t, f.globalPath, pinDeclaration+"    ref: stable\n")
	rs := store.DefaultRemotes()
	if err := config.WriteRemoteContent(rs, "presets", []byte(goodRemoteContent)); err != nil {
		t.Fatal(err)
	}
	st := config.RemoteState{URL: "https://raw.githubusercontent.com/team/presets/stable/enver.yaml", Ref: "stable", Commit: pinSHA, SHA256: config.RemoteChecksum([]byte(goodRemoteContent))}
	if err := config.WriteRemoteState(rs, "presets", st); err != nil {
		t.Fatal(err)
	}
	if _, err := Pin("presets", "v1.3.0", f.options(t, true, nil)); err != nil {
		t.Fatal(err)
	}
	if raw, _ := readOrMissing(t, rs.StatePath("presets")); !strings.Contains(raw, pinSHA) {
		t.Error("lost historical commit")
	}
	f.write(t, f.globalPath, pinDeclaration+"    ref: stable\n")
	if _, err := Pin("presets", "", f.options(t, true, nil)); err == nil {
		t.Error("trusted historical commit")
	}
}
