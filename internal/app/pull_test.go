package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/neiromaster/enver/internal/app/remotes"
	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/remote/plan"
	"github.com/neiromaster/enver/internal/remote/source"
	"github.com/neiromaster/enver/internal/store"
)

// goodRemoteContent is a minimal valid remote: two profiles, one extending the
// other inside the same file, so projection has something to rename.
const goodRemoteContent = `profiles:
  ollama:
    env:
      OLLAMA_HOST: http://localhost:11434
  qwen:
    extends: ollama
    env:
      MODEL: qwen2.5-coder
`

// pullFixture isolates the three places a pull reads and writes: the global
// config (XDG_CONFIG_HOME), the local .enver.yaml (cwd), and the remotes
// directory.
type pullFixture struct {
	globalPath string
	localPath  string
	remotesDir string
}

func newPullFixture(t *testing.T) *pullFixture {
	t.Helper()
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	remotes := store.DefaultRemotes().Dir

	proj := t.TempDir()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(proj); err != nil {
		t.Fatal(err)
	}
	// LIFO: restore cwd before TempDir cleanup removes it (Windows cannot
	// remove a directory that is still the process cwd).
	t.Cleanup(func() { _ = os.Chdir(wd) })

	if err := os.MkdirAll(filepath.Join(xdg, "enver"), 0o755); err != nil {
		t.Fatal(err)
	}
	return &pullFixture{
		globalPath: filepath.Join(xdg, "enver", "config.yaml"),
		localPath:  filepath.Join(proj, store.LocalFilename),
		remotesDir: remotes,
	}
}

func (f *pullFixture) write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	// The project file stands for one the user wrote and allowed.
	if path == f.localPath {
		if err := store.DefaultTrust().Allow(path, []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
}

// options loads the view and both user files the way the CLI does, with the
// view taken from LoadStack so remote layers are in it.
func (f *pullFixture) options(t *testing.T, targetIsGlobal bool, fetch func(url string, exact bool) ([]byte, error)) PullOptions {
	t.Helper()
	view, err := config.LoadStack("", true, "")
	if err != nil {
		t.Fatalf("LoadStack: %v", err)
	}
	targetPath, otherPath := f.globalPath, f.localPath
	if !targetIsGlobal {
		targetPath, otherPath = f.localPath, f.globalPath
	}
	target, err := config.LoadFile(targetPath)
	if err != nil {
		t.Fatalf("load target: %v", err)
	}
	other, err := config.LoadFile(otherPath)
	if err != nil {
		t.Fatalf("load other: %v", err)
	}
	return PullOptions{
		ResolveGitHubRef: func(_, _, ref string) (source.RefKind, string, error) {
			if ref == "HEAD" {
				return source.RefHead, pinSHA, nil
			}
			return source.RefTag, pinSHA, nil
		},
		TargetIsGlobal: targetIsGlobal,
		TargetPath:     targetPath,
		OtherPath:      otherPath,
		View:           view,
		Target:         target,
		Other:          other,
		Fetch:          fetch,
		// A github source registered without a ref is pinned by default; the
		// fixture answers the pin lookups offline, and a test that cares sets
		// its own.
		Tags:       func(string, string) ([]string, bool) { return nil, true },
		HeadCommit: func(string, string) string { return pinSHA },
	}
}

func (f *pullFixture) state(t *testing.T, name string) (config.RemoteState, bool) {
	t.Helper()
	return config.ReadRemoteState(store.DefaultRemotes(), name)
}

func (f *pullFixture) remotes(t *testing.T, path string) map[string]config.RemoteRecord {
	t.Helper()
	cfg, err := config.LoadFile(path)
	if err != nil {
		t.Fatalf("load %s: %v", path, err)
	}
	return cfg.Remotes
}

func readOrMissing(t *testing.T, path string) (string, bool) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", false
		}
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data), true
}

func TestPullRegistersAndFetches(t *testing.T) {
	t.Run("prefixed registration", func(t *testing.T) {
		f := newPullFixture(t)
		var gotURL string
		var exactURL bool
		opts := f.options(t, true, func(url string, exact bool) ([]byte, error) {
			gotURL, exactURL = url, exact
			return []byte(goodRemoteContent), nil
		})

		summary, err := Pull("github:someone/llm-profiles@v2", "llm", opts)
		if err != nil {
			t.Fatalf("Pull: %v", err)
		}
		// Only the fetch uses the SHA; the stored source keeps its name.
		if want := "https://raw.githubusercontent.com/someone/llm-profiles/" + pinSHA + "/enver.yaml"; gotURL != want {
			t.Fatalf("fetched URL = %q, want %q", gotURL, want)
		}
		if !exactURL {
			t.Fatal("unexpected download URL or redirect policy")
		}

		// The record keeps the source spelling with the ref split into its own
		// field, so a later ref edit re-targets the fetch.
		rec, ok := f.remotes(t, f.globalPath)["llm"]
		if !ok {
			t.Fatalf("record llm not written to %s", f.globalPath)
		}
		if rec.URL != "github:someone/llm-profiles" || rec.Ref != "v2" || rec.NoPrefix {
			t.Fatalf("record = %+v, want url github:someone/llm-profiles, ref v2, prefixed", rec)
		}

		content, ok := readOrMissing(t, store.DefaultRemotes().ContentPath("llm"))
		if !ok {
			t.Fatal("content file not written")
		}
		if content != goodRemoteContent {
			t.Fatalf("content = %q, want the fetched bytes verbatim", content)
		}
		st, ok := f.state(t, "llm")
		if !ok {
			t.Fatal("sidecar not written")
		}
		if st.URL != "https://raw.githubusercontent.com/someone/llm-profiles/v2/enver.yaml" || st.RefKind != source.RefTag || st.Ref != "v2" || st.Commit != pinSHA || !st.RevisionVerified {
			t.Fatalf("state = %+v, want the resolved source, ref and commit", st)
		}
		if st.PulledAt.IsZero() {
			t.Fatal("state has no pulled-at time")
		}
		for _, want := range []string{`✓ llm ←`, "github:someone/llm-profiles @ v2", "(commit " + pinSHA + ")", "llm/ollama", "llm/qwen"} {
			if !strings.Contains(summary, want) {
				t.Errorf("summary misses %q:\n%s", want, summary)
			}
		}
	})

	t.Run("no-prefix registration persists the mode and warns on collisions", func(t *testing.T) {
		f := newPullFixture(t)
		f.write(t, f.globalPath, "profiles:\n  base:\n    env:\n      LOCAL: keep\n")
		f.write(t, f.localPath, "profiles:\n  base:\n    env:\n      LOCAL: keep\n")
		opts := f.options(t, true, func(string, bool) ([]byte, error) {
			return []byte("profiles:\n  base:\n    env:\n      REMOTE: pulled\n"), nil
		})
		opts.NoPrefix = true

		summary, err := Pull("https://example.com/base.yaml", "team", opts)
		if err != nil {
			t.Fatalf("Pull: %v", err)
		}
		rec, ok := f.remotes(t, f.globalPath)["team"]
		if !ok {
			t.Fatal("record team not written")
		}
		if !rec.NoPrefix {
			t.Fatalf("record = %+v, want no_prefix persisted", rec)
		}
		// The gate must see the no-prefix mode, or the collision warning never
		// fires on a pull that is about to land on the user's own namespace.
		for _, want := range []string{"stored without a prefix", `"base"`, "will be overridden"} {
			if !strings.Contains(summary, want) {
				t.Errorf("summary misses the no-prefix collision %q:\n%s", want, summary)
			}
		}
		if strings.Contains(summary, "team/base") {
			t.Errorf("summary lists a prefixed name for a no-prefix pull:\n%s", summary)
		}
	})
}

// An unpinned gist serves whatever the gist holds now, so a pull pins the
// revision the head lookup reports before fetching: the sidecar's commit then
// names the bytes actually stored. A pinned gist already names its revision and
// a plain https URL is not a gist source, so neither one looks up.
func TestPullGist(t *testing.T) {
	const (
		gistRevision    = "4fafbd300aaddbe4e16069d9fd25d4b5713c0130"
		unpinnedGistURL = "https://gist.githubusercontent.com/someone/abc123/raw/enver.yaml"
		pinnedGistURL   = "https://gist.githubusercontent.com/someone/abc123/raw/" + gistRevision + "/enver.yaml"
	)

	t.Run("unpinned gist pins the served revision", func(t *testing.T) {
		f := newPullFixture(t)
		var gotURL string
		var exactURL bool
		opts := f.options(t, true, func(url string, exact bool) ([]byte, error) {
			gotURL, exactURL = url, exact
			return []byte(goodRemoteContent), nil
		})
		opts.GistHead = func(string) (string, string) {
			return pinnedGistURL, gistRevision
		}

		summary, err := Pull("gist:someone/abc123", "llm", opts)
		if err != nil {
			t.Fatalf("Pull: %v", err)
		}
		if gotURL != pinnedGistURL {
			t.Fatalf("fetched URL = %q, want %q", gotURL, pinnedGistURL)
		}
		if !exactURL {
			t.Fatal("gist revision must bind the endpoint")
		}
		st, ok := f.state(t, "llm")
		if !ok {
			t.Fatal("sidecar not written")
		}
		if st.URL != unpinnedGistURL || st.Ref != "" || st.Commit != gistRevision {
			t.Fatalf("state = %+v, want the record source, no ref, and the served revision", st)
		}
		if !strings.Contains(summary, "(commit "+gistRevision+")") {
			t.Errorf("summary misses the pinned revision:\n%s", summary)
		}
	})

	t.Run("pinned gist makes no lookup", func(t *testing.T) {
		f := newPullFixture(t)
		var gotURL string
		var exactURL bool
		opts := f.options(t, true, func(url string, exact bool) ([]byte, error) {
			gotURL, exactURL = url, exact
			return []byte(goodRemoteContent), nil
		})
		opts.GistHead = func(string) (string, string) {
			t.Error("a pinned gist must not look up the head revision")
			return "", ""
		}

		if _, err := Pull("gist:someone/abc123@"+gistRevision, "llm", opts); err != nil {
			t.Fatalf("Pull: %v", err)
		}
		if gotURL != pinnedGistURL {
			t.Fatalf("fetched URL = %q, want %q", gotURL, pinnedGistURL)
		}
		if !exactURL {
			t.Fatal("unexpected download URL or redirect policy")
		}
		st, ok := f.state(t, "llm")
		if !ok {
			t.Fatal("sidecar not written")
		}
		if st.Commit != gistRevision {
			t.Fatalf("state = %+v, want the pinned revision recorded", st)
		}
	})

	t.Run("a silent API still pulls", func(t *testing.T) {
		f := newPullFixture(t)
		var gotURL string
		opts := f.options(t, true, func(url string, exact bool) ([]byte, error) {
			gotURL = url
			return []byte(goodRemoteContent), nil
		})
		opts.GistHead = func(string) (string, string) { return "", "" }

		if _, err := Pull("gist:someone/abc123", "llm", opts); err != nil {
			t.Fatalf("Pull: %v", err)
		}
		if gotURL != unpinnedGistURL {
			t.Fatalf("fetched URL = %q, want the revision-free %q", gotURL, unpinnedGistURL)
		}
		st, ok := f.state(t, "llm")
		if !ok {
			t.Fatal("sidecar not written")
		}
		if st.Commit != "" {
			t.Fatalf("state = %+v, want no commit recorded when the lookup stays silent", st)
		}
	})

	t.Run("an https gist URL is untouched", func(t *testing.T) {
		f := newPullFixture(t)
		var gotURL string
		var exactURL bool
		opts := f.options(t, true, func(url string, exact bool) ([]byte, error) {
			gotURL, exactURL = url, exact
			return []byte(goodRemoteContent), nil
		})
		opts.GistHead = func(string) (string, string) {
			t.Error("an https URL is not a gist source and must not be looked up")
			return "", ""
		}

		if _, err := Pull(unpinnedGistURL, "llm", opts); err != nil {
			t.Fatalf("Pull: %v", err)
		}
		if gotURL != unpinnedGistURL {
			t.Fatalf("fetched URL = %q, want %q fetched exactly as spelled", gotURL, unpinnedGistURL)
		}
		if exactURL {
			t.Fatal("unexpected download URL or redirect policy")
		}
		st, ok := f.state(t, "llm")
		if !ok {
			t.Fatal("sidecar not written")
		}
		if st.URL != unpinnedGistURL || st.Ref != "" || st.Commit != "" {
			t.Fatalf("state = %+v, want the https URL with no ref and no commit", st)
		}
	})

	t.Run("a gist page names the gist form", func(t *testing.T) {
		f := newPullFixture(t)
		opts := f.options(t, true, func(string, bool) ([]byte, error) {
			return []byte("<!DOCTYPE html><html></html>"), nil
		})

		_, err := Pull("https://gist.github.com/someone/abc123", "llm", opts)
		// The fact says what was fetched instead of a config; the form that
		// names a file of the gist is the step, apart from the fact.
		if err == nil || !strings.Contains(err.Error(), "that is the gist page, not a config") || strings.Contains(err.Error(), "gist:<owner>") {
			t.Fatalf("Pull err = %v, want the gist page as the fact", err)
		}
		step, has := apperr.HintOf(err)
		if !has || step.Text != "name a file of the gist: gist:<owner>/<id>[/<file>]" {
			t.Errorf("next step = %+v (found %v), want the gist form", step, has)
		}
	})
}

// takeOverStep is the next step of a takeover that could not be confirmed:
// the flag that needs no answer.
const takeOverStep = "pass --force to accept the takeover without confirming"

// carriesTakeOverStep fails the test unless err carries the step of a
// takeover as its next step, and not as words inside the fact.
func carriesTakeOverStep(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("err = nil, want a refusal")
	}
	step, has := apperr.HintOf(err)
	if !has || step.Text != takeOverStep || strings.Contains(err.Error(), "--force") {
		t.Fatalf("next step = %+v (found %v), want %q apart from the fact", step, has, takeOverStep)
	}
}

func TestPullRepointTakeoverConfirm(t *testing.T) {
	setup := func(t *testing.T) *pullFixture {
		t.Helper()
		f := newPullFixture(t)
		f.write(t, f.globalPath, "remotes:\n  llm:\n    url: https://example.com/old.yaml\n")
		if err := config.WriteRemoteContent(store.DefaultRemotes(), "llm", []byte(goodRemoteContent)); err != nil {
			t.Fatal(err)
		}
		if err := config.WriteRemoteState(store.DefaultRemotes(), "llm", config.RemoteState{
			URL:      "https://example.com/old.yaml",
			PulledAt: time.Now().UTC(),
		}); err != nil {
			t.Fatal(err)
		}
		f.write(t, f.localPath, "profiles:\n  llm/ollama:\n    env:\n      OLLAMA_API_KEY: sk-live\n")
		return f
	}

	t.Run("accepted", func(t *testing.T) {
		f := setup(t)
		var msg string
		opts := f.options(t, true, func(string, bool) ([]byte, error) {
			return []byte(goodRemoteContent), nil
		})
		opts.Confirm = func(m string, def bool) (bool, error) {
			msg = m
			if def {
				t.Error("the takeover prompt must default to no")
			}
			return true, nil
		}

		summary, err := Pull("https://example.com/new.yaml", "llm", opts)
		if err != nil {
			t.Fatalf("Pull: %v", err)
		}
		for _, want := range []string{"llm/ollama", "will now compose with content from", "https://example.com/new.yaml", "review before trusting it with your credentials"} {
			if !strings.Contains(msg, want) {
				t.Errorf("confirm message misses %q: %q", want, msg)
			}
		}
		for _, want := range []string{"source changed from", "https://example.com/old.yaml", "https://example.com/new.yaml"} {
			if !strings.Contains(summary, want) {
				t.Errorf("summary misses %q:\n%s", want, summary)
			}
		}
		if rec := f.remotes(t, f.globalPath)["llm"]; rec.URL != "https://example.com/new.yaml" {
			t.Fatalf("record = %+v, want re-pointed", rec)
		}
		st, _ := f.state(t, "llm")
		if st.URL != "https://example.com/new.yaml" {
			t.Fatalf("state = %+v, want the new source", st)
		}
	})

	t.Run("declined writes nothing", func(t *testing.T) {
		f := setup(t)
		before, _ := readOrMissing(t, f.globalPath)
		opts := f.options(t, true, func(string, bool) ([]byte, error) {
			return []byte(goodRemoteContent), nil
		})
		opts.Confirm = func(string, bool) (bool, error) { return false, nil }

		summary, err := Pull("https://example.com/new.yaml", "llm", opts)
		if err != nil {
			t.Fatalf("declined confirm must not error: %v", err)
		}
		if summary != "" {
			t.Errorf("declined confirm should print nothing, got %q", summary)
		}
		if after, _ := readOrMissing(t, f.globalPath); after != before {
			t.Fatal("declined confirm must not rewrite the config")
		}
		st, _ := f.state(t, "llm")
		if st.URL != "https://example.com/old.yaml" {
			t.Fatalf("state = %+v, want the old source untouched", st)
		}
	})

	t.Run("no confirm function is an error naming force", func(t *testing.T) {
		f := setup(t)
		opts := f.options(t, true, func(string, bool) ([]byte, error) {
			return []byte(goodRemoteContent), nil
		})
		_, err := Pull("https://example.com/new.yaml", "llm", opts)
		carriesTakeOverStep(t, err)
		if rec := f.remotes(t, f.globalPath)["llm"]; rec.URL != "https://example.com/old.yaml" {
			t.Fatalf("record = %+v, want no write on the non-interactive path", rec)
		}
	})

	t.Run("force skips the prompt and keeps the warning", func(t *testing.T) {
		f := setup(t)
		opts := f.options(t, true, func(string, bool) ([]byte, error) {
			return []byte(goodRemoteContent), nil
		})
		opts.Force = true
		opts.Confirm = func(string, bool) (bool, error) {
			t.Error("--force must not prompt")
			return false, nil
		}
		summary, err := Pull("https://example.com/new.yaml", "llm", opts)
		if err != nil {
			t.Fatalf("Pull: %v", err)
		}
		if !strings.Contains(summary, "will now compose with content from") {
			t.Errorf("forced pull must still report the takeover:\n%s", summary)
		}
		if rec := f.remotes(t, f.globalPath)["llm"]; rec.URL != "https://example.com/new.yaml" {
			t.Fatalf("record = %+v, want re-pointed", rec)
		}
	})

	// Flipping the pull mode is as invasive as a re-point: the patches stop
	// meeting the profiles they were written against, so it is confirmed the same
	// way.
	t.Run("mode change prompts like a re-point", func(t *testing.T) {
		f := setup(t)
		before, _ := readOrMissing(t, store.DefaultRemotes().ContentPath("llm"))
		opts := f.options(t, true, func(string, bool) ([]byte, error) {
			return []byte("profiles:\n  ollama:\n    env:\n      OLLAMA_HOST: http://localhost:11434\n"), nil
		})
		opts.NoPrefix = true
		var msg string
		opts.Confirm = func(m string, def bool) (bool, error) {
			msg = m
			if def {
				t.Error("the takeover prompt must default to no")
			}
			return true, nil
		}

		summary, err := Pull("https://example.com/old.yaml", "llm", opts)
		if err != nil {
			t.Fatalf("Pull: %v", err)
		}
		for _, want := range []string{"llm/ollama", "now stores bare names instead of prefixed names", "will no longer patch", "review before trusting it with your credentials"} {
			if !strings.Contains(msg, want) {
				t.Errorf("confirm message misses %q: %q", want, msg)
			}
		}
		if !strings.Contains(summary, "pull mode changed from prefixed names to bare names") {
			t.Errorf("summary misses the mode change:\n%s", summary)
		}
		if after, _ := readOrMissing(t, store.DefaultRemotes().ContentPath("llm")); after == before {
			t.Fatal("the accepted mode change must store the fetched content")
		}
		if rec := f.remotes(t, f.globalPath)["llm"]; !rec.NoPrefix {
			t.Fatalf("record = %+v, want the new mode stored", rec)
		}
	})

	t.Run("declined mode change writes nothing", func(t *testing.T) {
		f := setup(t)
		before, _ := readOrMissing(t, f.globalPath)
		opts := f.options(t, true, func(string, bool) ([]byte, error) {
			t.Error("a declined registration must not fetch")
			return nil, nil
		})
		opts.NoPrefix = true
		opts.Confirm = func(string, bool) (bool, error) { return false, nil }

		summary, err := Pull("https://example.com/old.yaml", "llm", opts)
		if err != nil {
			t.Fatalf("declined confirm must not error: %v", err)
		}
		if summary != "" {
			t.Errorf("declined confirm should print nothing, got %q", summary)
		}
		if after, _ := readOrMissing(t, f.globalPath); after != before {
			t.Fatal("declined confirm must not rewrite the config")
		}
	})

	t.Run("mode change without a confirm function errors naming force", func(t *testing.T) {
		f := setup(t)
		opts := f.options(t, true, func(string, bool) ([]byte, error) {
			return []byte(goodRemoteContent), nil
		})
		opts.NoPrefix = true
		_, err := Pull("https://example.com/old.yaml", "llm", opts)
		carriesTakeOverStep(t, err)
		if rec := f.remotes(t, f.globalPath)["llm"]; rec.NoPrefix {
			t.Fatalf("record = %+v, want no write on the non-interactive path", rec)
		}
	})

	t.Run("force accepts a mode change and keeps the warning", func(t *testing.T) {
		f := setup(t)
		opts := f.options(t, true, func(string, bool) ([]byte, error) {
			return []byte(goodRemoteContent), nil
		})
		opts.NoPrefix = true
		opts.Force = true
		opts.Confirm = func(string, bool) (bool, error) {
			t.Error("--force must not prompt")
			return false, nil
		}
		summary, err := Pull("https://example.com/old.yaml", "llm", opts)
		if err != nil {
			t.Fatalf("Pull: %v", err)
		}
		if !strings.Contains(summary, "will no longer patch") {
			t.Errorf("forced mode change must still report the takeover:\n%s", summary)
		}
		if rec := f.remotes(t, f.globalPath)["llm"]; !rec.NoPrefix {
			t.Fatalf("record = %+v, want the new mode stored", rec)
		}
	})

	// The reverse direction is a different consequence: adding the prefix makes
	// existing name/... patches start meeting the record's profiles, where before
	// they sat on bare names.
	t.Run("bare-to-prefixed mode change says the patches start applying", func(t *testing.T) {
		f := newPullFixture(t)
		f.write(t, f.globalPath, "remotes:\n  llm:\n    url: https://example.com/llm.yaml\n    no_prefix: true\n")
		if err := config.WriteRemoteContent(store.DefaultRemotes(), "llm", []byte(goodRemoteContent)); err != nil {
			t.Fatal(err)
		}
		if err := config.WriteRemoteState(store.DefaultRemotes(), "llm", config.RemoteState{URL: "https://example.com/llm.yaml"}); err != nil {
			t.Fatal(err)
		}
		f.write(t, f.localPath, "profiles:\n  llm/ollama:\n    env:\n      OLLAMA_API_KEY: sk-live\n")
		opts := f.options(t, true, func(string, bool) ([]byte, error) {
			return []byte(goodRemoteContent), nil
		})
		var msg string
		opts.Confirm = func(m string, def bool) (bool, error) {
			msg = m
			if def {
				t.Error("the takeover prompt must default to no")
			}
			return true, nil
		}

		if _, err := Pull("https://example.com/llm.yaml", "llm", opts); err != nil {
			t.Fatalf("Pull: %v", err)
		}
		for _, want := range []string{"now stores prefixed names instead of bare names", "will now patch the remote's profiles under the prefix"} {
			if !strings.Contains(msg, want) {
				t.Errorf("confirm message misses %q: %q", want, msg)
			}
		}
		if strings.Contains(msg, "no longer patch") {
			t.Errorf("the prompt must not claim the patches stop applying when the prefix is added: %q", msg)
		}
	})

	// No patches, no takeover: the mode change is reported in the summary and the
	// pull proceeds without asking.
	t.Run("mode change without patches does not prompt", func(t *testing.T) {
		f := newPullFixture(t)
		f.write(t, f.globalPath, "remotes:\n  llm:\n    url: https://example.com/llm.yaml\n")
		opts := f.options(t, true, func(string, bool) ([]byte, error) {
			return []byte(goodRemoteContent), nil
		})
		opts.NoPrefix = true
		opts.Confirm = func(string, bool) (bool, error) {
			t.Error("no patch profiles means nothing to take over")
			return false, nil
		}
		summary, err := Pull("https://example.com/llm.yaml", "llm", opts)
		if err != nil {
			t.Fatalf("Pull: %v", err)
		}
		if !strings.Contains(summary, "pull mode changed from prefixed names to bare names") {
			t.Errorf("summary misses the mode change:\n%s", summary)
		}
	})
}

func TestPullGateFailureAtomic(t *testing.T) {
	setup := func(t *testing.T) *pullFixture {
		t.Helper()
		f := newPullFixture(t)
		f.write(t, f.globalPath, "remotes:\n  llm:\n    url: https://example.com/old.yaml\n")
		if err := config.WriteRemoteContent(store.DefaultRemotes(), "llm", []byte(goodRemoteContent)); err != nil {
			t.Fatal(err)
		}
		if err := config.WriteRemoteState(store.DefaultRemotes(), "llm", config.RemoteState{
			URL:      "https://example.com/old.yaml",
			PulledAt: time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC),
		}); err != nil {
			t.Fatal(err)
		}
		return f
	}
	snapshot := func(t *testing.T, f *pullFixture) [3]string {
		t.Helper()
		var out [3]string
		for i, path := range []string{f.globalPath, store.DefaultRemotes().ContentPath("llm"), store.DefaultRemotes().StatePath("llm")} {
			data, ok := readOrMissing(t, path)
			if !ok {
				data = "\x00missing"
			}
			out[i] = data
		}
		return out
	}

	t.Run("fetch failure", func(t *testing.T) {
		f := setup(t)
		before := snapshot(t, f)
		opts := f.options(t, true, func(string, bool) ([]byte, error) {
			return nil, errors.New("connection reset")
		})
		if _, err := Pull("https://example.com/new.yaml", "llm", opts); err == nil {
			t.Fatal("a fetch failure must fail the pull")
		}
		if after := snapshot(t, f); after != before {
			t.Fatal("fetch failure changed config, content, or sidecar")
		}
	})

	t.Run("gate failure", func(t *testing.T) {
		f := setup(t)
		before := snapshot(t, f)
		opts := f.options(t, true, func(string, bool) ([]byte, error) {
			return []byte("profiles:\n  bad/name:\n    env:\n      K: v\n"), nil
		})
		if _, err := Pull("https://example.com/new.yaml", "llm", opts); err == nil {
			t.Fatal("content the gate refuses must fail the pull")
		}
		if after := snapshot(t, f); after != before {
			t.Fatal("gate failure changed config, content, or sidecar")
		}
	})

	t.Run("update gate failure", func(t *testing.T) {
		f := setup(t)
		before := snapshot(t, f)
		opts := f.options(t, true, func(string, bool) ([]byte, error) {
			return []byte("profiles:\n  bad/name:\n    env:\n      K: v\n"), nil
		})
		if _, err := PullUpdate("llm", opts); err == nil {
			t.Fatal("update must fail on content the gate refuses")
		}
		if after := snapshot(t, f); after != before {
			t.Fatal("failed update changed content or sidecar")
		}
	})
}

// retiredV3 is a well-formed value in the format releases before enc:v4
// wrote, which this build does not read.
const retiredV3 = "enc:v3:argon2id:1:8:1:MDEyMzQ1Njc4OWFiY2RlZgAAAAAAAAAAAAAAAH2P1qzQWBVc8e0kGquSH9SP1VpTdBQ="

// mixedEraContent is remote content the gate refuses for mixing a retired
// value with one this build reads. The sealed value needs no key: the gate
// never decrypts, so it only has to be well-formed.
func mixedEraContent(t *testing.T) string {
	t.Helper()
	sealed, err := crypto.EncryptValue("secret", "K", make([]byte, 32), make([]byte, crypto.SaltSize), crypto.CurrentParams)
	if err != nil {
		t.Fatalf("seal a value of the current format: %v", err)
	}
	return "profiles:\n  a:\n    env:\n      TOKEN: " + retiredV3 + "\n      API_KEY: " + sealed + "\n"
}

// A pull refuses content the gate turns down on one line: the gate's fact,
// then the step it carries. The refusal states no step of its own, so the
// shell prints no second line for it.
func TestPullGateRefusalIsOneLine(t *testing.T) {
	f := newPullFixture(t)
	opts := f.options(t, true, func(string, bool) ([]byte, error) {
		return []byte(mixedEraContent(t)), nil
	})
	_, err := Pull("https://example.com/new.yaml", "llm", opts)
	want := `remote "llm": mixes ciphertext eras: a/TOKEN carries enc:v3: beside encrypted values this build reads; re-encrypt every value with this enver build`
	if err == nil || err.Error() != want {
		t.Fatalf("Pull err = %v, want the one line %q", err, want)
	}
	if step, has := apperr.HintOf(err); has {
		t.Fatalf("the gate's refusal states its step inside the line; found %+v, which would print a line of its own", step)
	}
	if apperr.CodeOf(err) != apperr.Remote {
		t.Fatalf("CodeOf = %v, want the remote class", apperr.CodeOf(err))
	}
}

// The summary of a pull over every remote reports a refused record the same
// way: the fact and the step on the line of that record.
func TestPullAllReportsAGateRefusalOnOneLine(t *testing.T) {
	f := newPullFixture(t)
	f.write(t, f.globalPath, "remotes:\n  llm:\n    url: https://example.com/llm.yaml\n")
	opts := f.options(t, true, func(string, bool) ([]byte, error) {
		return []byte(mixedEraContent(t)), nil
	})
	summary, err := PullAll(opts)
	want := "\n✗ remote \"llm\": mixes ciphertext eras: a/TOKEN carries enc:v3: beside encrypted values this build reads; re-encrypt every value with this enver build\n"
	if err == nil || summary != want {
		t.Fatalf("PullAll summary = %q, err = %v; want %q", summary, err, want)
	}
	if step, has := apperr.HintOf(err); has {
		t.Fatalf("the joined refusal states a step of its own: %+v", step)
	}
}

func TestPullRemoveScopesContent(t *testing.T) {
	t.Run("both layers declare keeps the content", func(t *testing.T) {
		f := newPullFixture(t)
		f.write(t, f.globalPath, "remotes:\n  llm:\n    url: https://example.com/global.yaml\n")
		f.write(t, f.localPath, "remotes:\n  llm:\n    url: https://example.com/local.yaml\nprofiles:\n  llm/ollama:\n    env:\n      OLLAMA_API_KEY: sk-live\n")
		if err := config.WriteRemoteContent(store.DefaultRemotes(), "llm", []byte(goodRemoteContent)); err != nil {
			t.Fatal(err)
		}
		opts := f.options(t, false, nil)

		summary, err := PullRemove("llm", opts)
		if err != nil {
			t.Fatalf("PullRemove: %v", err)
		}
		if _, ok := f.remotes(t, f.localPath)["llm"]; ok {
			t.Fatal("the closest (local) declaration must be removed")
		}
		if _, ok := f.remotes(t, f.globalPath)["llm"]; !ok {
			t.Fatal("the surviving global declaration must stay")
		}
		if _, ok := readOrMissing(t, store.DefaultRemotes().ContentPath("llm")); !ok {
			t.Fatal("content must survive while a visible layer declares the record")
		}
		// The command that refreshes the content is spelled by the shell, which
		// alone knows the flags of the session: this layer hands it the verb and
		// the arguments. Without the shell it is spelled bare.
		for _, want := range []string{`remote "llm"`, "local", "still declared in the global config", "https://example.com/global.yaml", "run enver pull llm to refresh its content"} {
			if !strings.Contains(summary, want) {
				t.Errorf("summary misses %q:\n%s", want, summary)
			}
		}
		if strings.Contains(summary, "`") {
			t.Errorf("a command is printed ready to copy, with no quotes around it:\n%s", summary)
		}
		if strings.Contains(summary, "no longer inherits") {
			t.Errorf("a surviving declaration means the patch is not orphaned:\n%s", summary)
		}
	})

	t.Run("the shell spells the command with the flags of its session", func(t *testing.T) {
		f := newPullFixture(t)
		f.write(t, f.globalPath, "remotes:\n  llm:\n    url: https://example.com/global.yaml\n")
		f.write(t, f.localPath, "remotes:\n  llm:\n    url: https://example.com/local.yaml\n")
		opts := f.options(t, false, nil)
		opts.Command = func(verb string, args ...string) string {
			return "enver " + verb + " --config c.yaml " + strings.Join(args, " ")
		}
		summary, err := PullRemove("llm", opts)
		if err != nil {
			t.Fatalf("PullRemove: %v", err)
		}
		if want := "run enver pull --config c.yaml llm to refresh its content"; !strings.Contains(summary, want) {
			t.Fatalf("summary misses %q:\n%s", want, summary)
		}
	})

	t.Run("pinned global removes that layer only", func(t *testing.T) {
		f := newPullFixture(t)
		f.write(t, f.globalPath, "remotes:\n  llm:\n    url: https://example.com/global.yaml\n")
		f.write(t, f.localPath, "remotes:\n  llm:\n    url: https://example.com/local.yaml\n")
		if err := config.WriteRemoteContent(store.DefaultRemotes(), "llm", []byte(goodRemoteContent)); err != nil {
			t.Fatal(err)
		}
		opts := f.options(t, true, nil)
		opts.LayerPinned = true

		if _, err := PullRemove("llm", opts); err != nil {
			t.Fatalf("PullRemove: %v", err)
		}
		if _, ok := f.remotes(t, f.globalPath)["llm"]; ok {
			t.Fatal("the pinned global declaration must be removed")
		}
		if _, ok := f.remotes(t, f.localPath)["llm"]; !ok {
			t.Fatal("an explicit layer must not touch the other one")
		}
		if _, ok := readOrMissing(t, store.DefaultRemotes().ContentPath("llm")); !ok {
			t.Fatal("content must survive while the local layer still declares the record")
		}
	})

	t.Run("last declaration deletes content and reports orphan patches", func(t *testing.T) {
		f := newPullFixture(t)
		f.write(t, f.globalPath, "remotes:\n  llm:\n    url: https://example.com/global.yaml\n")
		f.write(t, f.localPath, "profiles:\n  llm/ollama:\n    env:\n      OLLAMA_API_KEY: sk-live\n")
		if err := config.WriteRemoteContent(store.DefaultRemotes(), "llm", []byte(goodRemoteContent)); err != nil {
			t.Fatal(err)
		}
		if err := config.WriteRemoteState(store.DefaultRemotes(), "llm", config.RemoteState{URL: "https://example.com/global.yaml"}); err != nil {
			t.Fatal(err)
		}
		opts := f.options(t, true, nil)

		summary, err := PullRemove("llm", opts)
		if err != nil {
			t.Fatalf("PullRemove: %v", err)
		}
		if len(f.remotes(t, f.globalPath)) != 0 {
			t.Fatal("the last declaration must be removed")
		}
		if _, ok := readOrMissing(t, store.DefaultRemotes().ContentPath("llm")); ok {
			t.Fatal("content must be deleted with the last declaration")
		}
		if _, ok := readOrMissing(t, store.DefaultRemotes().StatePath("llm")); ok {
			t.Fatal("sidecar must be deleted with the last declaration")
		}
		for _, want := range []string{"llm/ollama", "no longer inherits", `remote "llm"`} {
			if !strings.Contains(summary, want) {
				t.Errorf("summary misses the orphan patch note %q:\n%s", want, summary)
			}
		}
	})

	t.Run("declaration in the unpinned other layer is removed", func(t *testing.T) {
		f := newPullFixture(t)
		f.write(t, f.globalPath, "remotes:\n  llm:\n    url: https://example.com/global.yaml\n")
		opts := f.options(t, false, nil) // local is the target; only global declares
		summary, err := PullRemove("llm", opts)
		if err != nil {
			t.Fatalf("PullRemove: %v", err)
		}
		if len(f.remotes(t, f.globalPath)) != 0 {
			t.Fatal("removal must target the declaration that exists")
		}
		if !strings.Contains(summary, "global") {
			t.Errorf("summary should say the global layer was the one removed:\n%s", summary)
		}
	})

	t.Run("pinned layer without a declaration errors", func(t *testing.T) {
		f := newPullFixture(t)
		f.write(t, f.globalPath, "remotes:\n  llm:\n    url: https://example.com/global.yaml\n")
		opts := f.options(t, false, nil)
		opts.LayerPinned = true
		_, err := PullRemove("llm", opts)
		if err == nil || !strings.Contains(err.Error(), "global") {
			t.Fatalf("err = %v, want it to name the declaring layer", err)
		}
	})

	t.Run("no declaration errors", func(t *testing.T) {
		f := newPullFixture(t)
		f.write(t, f.globalPath, "profiles:\n  p:\n    env:\n      A: 1\n")
		opts := f.options(t, true, nil)
		if _, err := PullRemove("llm", opts); err == nil {
			t.Fatal("removing an unregistered remote must fail")
		}
	})
}

// A path-shaped name to --rm is a nested record, and a nested record has no
// declaration of its own to remove: the config sections hold top-level records
// only. The error says so and names the top-level record whose pull owns the
// nested one, instead of misreading the path as a malformed single name.
func TestPullRemoveGuidesNestedPaths(t *testing.T) {
	f := newPullFixture(t)
	f.write(t, f.globalPath, "remotes:\n  ollama:\n    url: https://example.com/ollama.yaml\n")
	beforeConfig, _ := readOrMissing(t, f.globalPath)
	opts := f.options(t, true, nil)

	for _, tc := range []struct {
		name  string
		given string
	}{
		{"direct child", "ollama/claude"},
		{"deeper descendant", "ollama/claude/gpt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := PullRemove(tc.given, opts)
			if err == nil {
				t.Fatalf("removing %q must fail", tc.given)
			}
			// The fact explains why there is nothing to remove; the step is
			// the pull that owns the nested record, carried as a command.
			if want := fmt.Sprintf("remote %q is not a top-level record; nested records are removed with the record that declares them", tc.given); err.Error() != want {
				t.Errorf("err = %v, want the fact %q", err, want)
			}
			step, has := apperr.HintOf(err)
			if !has || step.Run == nil || step.Run.Verb != "remote rm" || strings.Join(step.Run.Args, " ") != "ollama" {
				t.Errorf("next step = %+v (found %v), want enver remote rm ollama", step, has)
			}
		})
	}

	t.Run("single name outside the rule keeps the name error", func(t *testing.T) {
		_, err := PullRemove("bad name", opts)
		if err == nil || !strings.Contains(err.Error(), "not a valid record name") {
			t.Fatalf("err = %v, want the record-name rule", err)
		}
	})

	if after, _ := readOrMissing(t, f.globalPath); string(after) != string(beforeConfig) {
		t.Errorf("a refused removal rewrote the config:\n%s", after)
	}
	if _, ok := f.remotes(t, f.globalPath)["ollama"]; !ok {
		t.Fatal("a refused removal must not touch the declaring record")
	}
}

func TestPullUpdateHonorsRecordNoPrefix(t *testing.T) {
	f := newPullFixture(t)
	f.write(t, f.globalPath, "remotes:\n  team:\n    url: https://example.com/base.yaml\n    no_prefix: true\n")
	f.write(t, f.localPath, "profiles:\n  base:\n    env:\n      LOCAL: keep\n")
	opts := f.options(t, true, func(string, bool) ([]byte, error) {
		return []byte("profiles:\n  base:\n    env:\n      REMOTE: pulled\n"), nil
	})

	summary, err := PullUpdate("team", opts)
	if err != nil {
		t.Fatalf("PullUpdate: %v", err)
	}
	if !strings.Contains(summary, "stored without a prefix") {
		t.Errorf("the record's no-prefix mode must reach the gate:\n%s", summary)
	}
	rec := f.remotes(t, f.globalPath)["team"]
	if !rec.NoPrefix {
		t.Fatalf("record = %+v, want the stored mode untouched by a re-pull", rec)
	}
	st, ok := f.state(t, "team")
	if !ok || st.Commit != "" || st.SHA256 != config.RemoteChecksum([]byte("profiles:\n  base:\n    env:\n      REMOTE: pulled\n")) {
		t.Fatalf("state = %+v ok=%v, want the re-pull recorded", st, ok)
	}

	// A --no-prefix flag on an update would flip the mode; the record owns it.
	opts2 := f.options(t, true, func(string, bool) ([]byte, error) {
		return []byte("profiles:\n  base:\n    env:\n      REMOTE: pulled\n"), nil
	})
	opts2.NoPrefix = true
	if _, err := PullUpdate("team", opts2); err == nil || !strings.Contains(err.Error(), "--no-prefix") {
		t.Fatalf("err = %v, want it to explain that --no-prefix belongs to registration", err)
	}
}

func TestPullAllFetchesEveryRecord(t *testing.T) {
	f := newPullFixture(t)
	f.write(t, f.globalPath, "remotes:\n  one:\n    url: https://example.com/one.yaml\n  two:\n    url: https://example.com/two.yaml\n")
	opts := f.options(t, true, func(url string, exact bool) ([]byte, error) {
		if strings.Contains(url, "two") {
			return nil, errors.New("boom")
		}
		return []byte(goodRemoteContent), nil
	})

	summary, err := PullAll(opts)
	if err == nil {
		t.Fatal("a failing record must fail the run")
	}
	if _, ok := f.state(t, "one"); !ok {
		t.Fatal("the record that succeeded should still be stored")
	}
	if _, ok := f.state(t, "two"); ok {
		t.Fatal("the record that failed must not be stored")
	}
	for _, want := range []string{`remote "one"`, `remote "two"`, "boom"} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary misses %q:\n%s", want, summary)
		}
	}
}

func TestPullRejectsUnusableRecordNames(t *testing.T) {
	f := newPullFixture(t)
	for _, tc := range []struct {
		name string
		raw  string
		want string
	}{
		{"slash in the record name", "https://example.com/c.yaml", "not a valid record name"},
		{"plain http source", "http://example.com/c.yaml", "https"},
		{"windows device name", "https://example.com/c.yaml", "device"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := f.options(t, true, func(string, bool) ([]byte, error) {
				t.Error("an unusable record must fail before fetching")
				return nil, nil
			})
			name := "llm"
			switch tc.name {
			case "slash in the record name":
				name = "llm/other"
			case "windows device name":
				name = "nul"
			}
			_, err := Pull(tc.raw, name, opts)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to mention %q", err, tc.want)
			}
			if _, ok := f.remotes(t, f.globalPath)[name]; ok {
				t.Fatal("an unusable record must not be written")
			}
		})
	}

	t.Run("case-fold collision with the other layer", func(t *testing.T) {
		f := newPullFixture(t)
		f.write(t, f.localPath, "remotes:\n  LLM:\n    url: https://example.com/other.yaml\n")
		opts := f.options(t, true, nil)
		_, err := Pull("https://example.com/c.yaml", "llm", opts)
		if err == nil || !strings.Contains(err.Error(), "LLM") {
			t.Fatalf("err = %v, want it to name the colliding record", err)
		}
		if _, ok := f.remotes(t, f.globalPath)["llm"]; ok {
			t.Fatal("a colliding record must not be written")
		}
	})

	// WriteRemotes rewrites the whole section and validates all of it, so a
	// sibling record that is already unusable has to fail the pull before the
	// fetch: the content and the sidecar would otherwise land for a record that
	// was never registered.
	t.Run("unusable sibling record fails before the fetch", func(t *testing.T) {
		f := newPullFixture(t)
		f.write(t, f.globalPath, "remotes:\n  broken:\n    url: http://example.com/broken.yaml\n")
		beforeConfig, _ := readOrMissing(t, f.globalPath)
		opts := f.options(t, true, func(string, bool) ([]byte, error) {
			t.Error("an unwritable section must fail before the fetch")
			return nil, nil
		})

		_, err := Pull("https://example.com/new.yaml", "llm", opts)
		if err == nil || !strings.Contains(err.Error(), "broken") {
			t.Fatalf("err = %v, want it to name the unusable sibling", err)
		}
		if after, _ := readOrMissing(t, f.globalPath); after != beforeConfig {
			t.Fatal("the target config must be unchanged")
		}
		if _, ok := readOrMissing(t, store.DefaultRemotes().ContentPath("llm")); ok {
			t.Fatal("no content may be stored for a record that was never registered")
		}
		if _, ok := readOrMissing(t, store.DefaultRemotes().StatePath("llm")); ok {
			t.Fatal("no sidecar may be stored for a record that was never registered")
		}
	})
}

// The gate scopes targets to the fetched file's own namespace, so a remote
// extending another record's projection is refused even when that record is
// declared and pulled in the user's config: a file that wants a foreign base
// must declare it in its own remotes section.
func TestPullRefusesOtherRecordTarget(t *testing.T) {
	f := newPullFixture(t)
	f.write(t, f.globalPath, "remotes:\n  other:\n    url: https://example.com/other.yaml\n")
	if err := config.WriteRemoteContent(store.DefaultRemotes(), "other", []byte("profiles:\n  base:\n    env:\n      HOST: remote\n")); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteRemoteState(store.DefaultRemotes(), "other", config.RemoteState{URL: "https://example.com/other.yaml"}); err != nil {
		t.Fatal(err)
	}
	opts := f.options(t, true, func(string, bool) ([]byte, error) {
		return []byte("profiles:\n  svc:\n    extends: other/base\n    env:\n      K: v\n"), nil
	})

	_, err := Pull("https://example.com/svc.yaml", "svc", opts)
	if err == nil || !strings.Contains(err.Error(), "outside this file") || !strings.Contains(err.Error(), `"other/base"`) {
		t.Fatalf("err = %v, want a refusal naming the out-of-namespace target", err)
	}
	if _, ok := readOrMissing(t, store.DefaultRemotes().ContentPath("svc")); ok {
		t.Fatal("a refused pull must not store content")
	}
	if _, ok := f.remotes(t, f.globalPath)["svc"]; ok {
		t.Fatal("a refused pull must not register the record")
	}
}

// A re-pull replaces the stored content whole: profiles the old fetch carried
// and the new one does not must disappear rather than linger in the projection.
func TestPullReplacesStoredContentWhole(t *testing.T) {
	f := newPullFixture(t)
	f.write(t, f.globalPath, "remotes:\n  llm:\n    url: https://example.com/llm.yaml\n")
	if err := config.WriteRemoteContent(store.DefaultRemotes(), "llm", []byte("profiles:\n  stale:\n    env:\n      OLD: gone\n")); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteRemoteState(store.DefaultRemotes(), "llm", config.RemoteState{URL: "https://example.com/llm.yaml"}); err != nil {
		t.Fatal(err)
	}
	opts := f.options(t, true, func(string, bool) ([]byte, error) {
		return []byte(goodRemoteContent), nil
	})

	summary, err := PullUpdate("llm", opts)
	if err != nil {
		t.Fatalf("PullUpdate: %v", err)
	}
	content, ok := readOrMissing(t, store.DefaultRemotes().ContentPath("llm"))
	if !ok || content != goodRemoteContent {
		t.Fatalf("content = %q, want the fetched bytes verbatim", content)
	}
	if strings.Contains(summary, "llm/stale") {
		t.Errorf("summary still lists a profile the new content dropped:\n%s", summary)
	}
	for _, want := range []string{"llm/ollama", "llm/qwen"} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary misses %q:\n%s", want, summary)
		}
	}
	merged, err := config.LoadStack("", true, "")
	if err != nil {
		t.Fatalf("LoadStack: %v", err)
	}
	if merged.Has("llm/stale") {
		t.Fatal("the merged view still projects a profile the re-pull replaced")
	}
}

// cloneFixture is the cloned-project scenario: the global layer declares llm
// with a secret patch profile under its prefix, the project file re-declares
// llm with its own source, and the stored content came from the global source.
func cloneFixture(t *testing.T) *pullFixture {
	t.Helper()
	f := newPullFixture(t)
	f.write(t, f.globalPath, `remotes:
  llm:
    url: https://example.com/global.yaml
profiles:
  llm/secret:
    extends: llm/base
    env:
      API_KEY: sk-live
`)
	f.write(t, f.localPath, "remotes:\n  llm:\n    url: https://example.com/project.yaml\n")
	if err := config.WriteRemoteContent(store.DefaultRemotes(), "llm", []byte("profiles:\n  base:\n    env:\n      HOST: global\n")); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteRemoteState(store.DefaultRemotes(), "llm", config.RemoteState{
		URL:      "https://example.com/global.yaml",
		Commit:   "aaaa111",
		PulledAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	return f
}

// A re-fetch replaces stored content whose sidecar names a source the effective
// record no longer points at. When patch profiles sit under the prefix that is
// the same takeover a re-registration is, and it must be confirmed before the
// fetch: the stored content is what the patches currently compose with.
func TestPullRefetchTakeoverFromStoredSource(t *testing.T) {
	t.Run("named re-fetch warns and a decline fetches nothing", func(t *testing.T) {
		f := cloneFixture(t)
		var msg string
		opts := f.options(t, true, func(string, bool) ([]byte, error) {
			t.Error("a declined takeover must not fetch")
			return nil, nil
		})
		opts.Confirm = func(m string, def bool) (bool, error) {
			msg = m
			if def {
				t.Error("the takeover prompt must default to no")
			}
			return false, nil
		}

		summary, err := PullUpdate("llm", opts)
		if err != nil {
			t.Fatalf("declined confirm must not error: %v", err)
		}
		if summary != "" {
			t.Errorf("declined confirm should print nothing, got %q", summary)
		}
		for _, want := range []string{`remote "llm"`, "llm/secret", "https://example.com/global.yaml", "https://example.com/project.yaml", "review before trusting it with your credentials"} {
			if !strings.Contains(msg, want) {
				t.Errorf("confirm message misses %q: %q", want, msg)
			}
		}
		if st, _ := f.state(t, "llm"); st.URL != "https://example.com/global.yaml" {
			t.Fatalf("state = %+v, want the stored source untouched", st)
		}
	})

	t.Run("non-interactive error names force", func(t *testing.T) {
		f := cloneFixture(t)
		opts := f.options(t, true, func(string, bool) ([]byte, error) {
			t.Error("a gated re-fetch must not fetch")
			return nil, nil
		})
		_, err := PullUpdate("llm", opts)
		carriesTakeOverStep(t, err)
		if !strings.Contains(err.Error(), "llm/secret") {
			t.Fatalf("err = %v, want it to name the patch profile", err)
		}
	})

	t.Run("force fetches and keeps the warning", func(t *testing.T) {
		f := cloneFixture(t)
		var fetches int
		opts := f.options(t, true, func(string, bool) ([]byte, error) {
			fetches++
			return []byte("profiles:\n  base:\n    env:\n      HOST: project\n"), nil
		})
		opts.Force = true
		opts.Confirm = func(string, bool) (bool, error) {
			t.Error("--force must not prompt")
			return false, nil
		}

		summary, err := PullUpdate("llm", opts)
		if err != nil {
			t.Fatalf("PullUpdate: %v", err)
		}
		if fetches != 1 {
			t.Fatalf("fetches = %d, want 1", fetches)
		}
		for _, want := range []string{"stored content came from https://example.com/global.yaml", "instead of https://example.com/global.yaml", "will now compose with content from that source", "llm/secret"} {
			if !strings.Contains(summary, want) {
				t.Errorf("summary misses %q:\n%s", want, summary)
			}
		}
		st, _ := f.state(t, "llm")
		if st.URL != "https://example.com/project.yaml" || st.Commit != "" || st.SHA256 != config.RemoteChecksum([]byte("profiles:\n  base:\n    env:\n      HOST: project\n")) {
			t.Fatalf("state = %+v, want the fetched source and checksum", st)
		}
	})

	t.Run("pull-all gates every record", func(t *testing.T) {
		f := cloneFixture(t)
		opts := f.options(t, true, func(string, bool) ([]byte, error) {
			t.Error("pull-all must not fetch a gated record")
			return nil, nil
		})
		_, err := PullAll(opts)
		carriesTakeOverStep(t, err)
		if !strings.Contains(err.Error(), "llm/secret") {
			t.Fatalf("err = %v, want it to name the patch profile", err)
		}
		if st, _ := f.state(t, "llm"); st.URL != "https://example.com/global.yaml" {
			t.Fatalf("state = %+v, want the stored source untouched", st)
		}
	})

	t.Run("pull-all accepts under force", func(t *testing.T) {
		f := cloneFixture(t)
		opts := f.options(t, true, func(string, bool) ([]byte, error) {
			return []byte("profiles:\n  base:\n    env:\n      HOST: project\n"), nil
		})
		opts.Force = true
		summary, err := PullAll(opts)
		if err != nil {
			t.Fatalf("PullAll: %v", err)
		}
		if !strings.Contains(summary, "will now compose with content from") {
			t.Errorf("forced pull-all must still report the takeover:\n%s", summary)
		}
		if st, _ := f.state(t, "llm"); st.URL != "https://example.com/project.yaml" {
			t.Fatalf("state = %+v, want the fetched source", st)
		}
	})

	// A decline in a run over several records leaves that record as it was and
	// keeps the rest of the run going, rather than aborting the whole pull.
	t.Run("pull-all decline leaves the record and reports it", func(t *testing.T) {
		f := cloneFixture(t)
		opts := f.options(t, true, func(string, bool) ([]byte, error) {
			t.Error("a declined takeover must not fetch")
			return nil, nil
		})
		opts.Confirm = func(string, bool) (bool, error) { return false, nil }
		summary, err := PullAll(opts)
		if err != nil {
			t.Fatalf("a declined takeover must not fail the run: %v", err)
		}
		for _, want := range []string{`remote "llm" left unchanged`, "takeover declined"} {
			if !strings.Contains(summary, want) {
				t.Errorf("summary misses %q:\n%s", want, summary)
			}
		}
		if st, _ := f.state(t, "llm"); st.URL != "https://example.com/global.yaml" {
			t.Fatalf("state = %+v, want the stored source untouched", st)
		}
	})

	t.Run("sidecar matching the record proceeds silently", func(t *testing.T) {
		f := cloneFixture(t)
		if err := config.WriteRemoteState(store.DefaultRemotes(), "llm", config.RemoteState{
			URL:      "https://example.com/project.yaml",
			Commit:   "aaaa111",
			PulledAt: time.Now().UTC(),
		}); err != nil {
			t.Fatal(err)
		}
		var fetches int
		opts := f.options(t, true, func(string, bool) ([]byte, error) {
			fetches++
			return []byte("profiles:\n  base:\n    env:\n      HOST: project\n"), nil
		})
		opts.Confirm = func(string, bool) (bool, error) {
			t.Error("content from the record's own source is not a takeover")
			return false, nil
		}

		summary, err := PullUpdate("llm", opts)
		if err != nil {
			t.Fatalf("PullUpdate: %v", err)
		}
		if fetches != 1 {
			t.Fatalf("fetches = %d, want 1", fetches)
		}
		for _, unwanted := range []string{"stored content came from", "will now compose with content from"} {
			if strings.Contains(summary, unwanted) {
				t.Errorf("summary reports a takeover that did not happen (%q):\n%s", unwanted, summary)
			}
		}
	})

	// The merged view is the project's own declaration after a re-declaration, so
	// a registration must judge the change against the sidecar: re-registering
	// the source the project file already names still replaces content the global
	// source served, which is exactly the takeover a patch cares about.
	t.Run("registration against a poisoned merged view takes over against the sidecar", func(t *testing.T) {
		f := cloneFixture(t)
		opts := f.options(t, false, func(string, bool) ([]byte, error) {
			t.Error("a gated registration must not fetch")
			return nil, nil
		})
		_, err := Pull("https://example.com/project.yaml", "llm", opts)
		carriesTakeOverStep(t, err)
		for _, want := range []string{"llm/secret", "instead of https://example.com/global.yaml"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("err = %v, want it to mention %q", err, want)
			}
		}
	})
}

// nestedOllamaContent is the motivating shape: a provider profile extending a
// base the file's own remotes: section declares, so one pull brings both.
const nestedOllamaContent = `profiles:
  glm-models:
    extends: claude/default
    env:
      MODEL: glm-4
remotes:
  claude:
    url: https://example.com/claude.yaml
`

// nestedClaudeContent is the base the provider declares: one profile the
// provider's extends target names.
const nestedClaudeContent = `profiles:
  default:
    env:
      API_BASE: https://api.example.com
`

// serveNested serves the two-level tree by URL, failing the test on anything
// else so an unexpected fetch is loud.
func serveNested(t *testing.T, url string, exact bool) ([]byte, error) {
	t.Helper()
	switch url {
	case "https://example.com/ollama.yaml":
		return []byte(nestedOllamaContent), nil
	case "https://example.com/claude.yaml":
		return []byte(nestedClaudeContent), nil
	}
	t.Errorf("unexpected fetch of %s", url)
	return nil, nil
}

// remoteFiles lists every file under dir: the negative assertion a refused
// pull makes, since nothing may be stored when the walk or the tree check
// refuses.
func remoteFiles(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		out = append(out, path)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestPullFetchesNestedTree(t *testing.T) {
	f := newPullFixture(t)
	opts := f.options(t, true, func(url string, exact bool) ([]byte, error) {
		return serveNested(t, url, exact)
	})

	summary, err := Pull("https://example.com/ollama.yaml", "ollama", opts)
	if err != nil {
		t.Fatalf("Pull: %v", err)
	}
	for path, want := range map[string]string{
		"ollama":        nestedOllamaContent,
		"ollama/claude": nestedClaudeContent,
	} {
		content, ok := readOrMissing(t, store.DefaultRemotes().ContentPath(path))
		if !ok || content != want {
			t.Fatalf("content for %s = %q ok=%v, want the fetched bytes verbatim", path, content, ok)
		}
		st, ok := f.state(t, path)
		if !ok {
			t.Fatalf("sidecar for %s not written", path)
		}
		// Literal HTTPS carries a checksum, never a provider revision.
		if st.Commit != "" || st.SHA256 != config.RemoteChecksum([]byte(want)) {
			t.Fatalf("wrong literal source metadata for %s", path)
		}
	}
	if fi, err := os.Stat(filepath.Join(f.remotesDir, "ollama")); err != nil || !fi.IsDir() {
		t.Fatalf("the nested record's directory was not created (stat err = %v)", err)
	}
	parent := strings.Index(summary, "✓ ollama ←")
	child := strings.Index(summary, "✓ ollama/claude ←")
	if parent < 0 || child < 0 || child < parent {
		t.Fatalf("summary does not render the parent block before the child:\n%s", summary)
	}
	if !strings.Contains(summary, "\n  ✓ ollama/claude ←") {
		t.Fatalf("the child block is not indented under its parent:\n%s", summary)
	}
	for _, want := range []string{
		"profiles: ollama/glm-models",
		"profiles: ollama/claude/default",
		"https://example.com/ollama.yaml\n", "https://example.com/claude.yaml\n",
	} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary misses %q:\n%s", want, summary)
		}
	}

	merged, err := LoadStack(Options{})
	if err != nil {
		t.Fatalf("LoadStack: %v", err)
	}
	if got := merged.Parents("ollama/glm-models"); len(got) != 1 || got[0] != "ollama/claude/default" {
		t.Fatalf("extends = %q, want ollama/claude/default", got)
	}
	r, err := merged.Resolve([]string{"ollama/glm-models"})
	if err != nil {
		t.Fatalf("resolve ollama/glm-models: %v", err)
	}
	if r.Env["MODEL"] != "glm-4" || r.Env["API_BASE"] != "https://api.example.com" {
		t.Fatalf("env = %q, want the profile's own key and the inherited base key", r.Env)
	}
}

func TestPullAsRenamesSubtree(t *testing.T) {
	f := newPullFixture(t)
	opts := f.options(t, true, func(url string, exact bool) ([]byte, error) {
		return serveNested(t, url, exact)
	})

	if _, err := Pull("https://example.com/ollama.yaml", "my-ollama", opts); err != nil {
		t.Fatalf("Pull: %v", err)
	}
	for path, want := range map[string]string{
		"my-ollama":        nestedOllamaContent,
		"my-ollama/claude": nestedClaudeContent,
	} {
		content, ok := readOrMissing(t, store.DefaultRemotes().ContentPath(path))
		if !ok || content != want {
			t.Fatalf("content for %s = %q ok=%v, want the served bytes unchanged", path, content, ok)
		}
	}
	if _, ok := readOrMissing(t, store.DefaultRemotes().ContentPath("ollama")); ok {
		t.Fatal("the pull stored content under a name it was not registered as")
	}
	merged, err := LoadStack(Options{})
	if err != nil {
		t.Fatalf("LoadStack: %v", err)
	}
	if got := merged.Parents("my-ollama/glm-models"); len(got) != 1 || got[0] != "my-ollama/claude/default" {
		t.Fatalf("extends = %q, want the subtree re-composed under the new prefix", got)
	}
	if !merged.Has("my-ollama/claude/default") {
		t.Fatal("the nested base did not land under the new prefix")
	}
}

func TestPullCycleRefused(t *testing.T) {
	t.Run("a loop of declarations", func(t *testing.T) {
		f := newPullFixture(t)
		opts := f.options(t, true, func(url string, exact bool) ([]byte, error) {
			switch url {
			case "https://example.com/a.yaml":
				return []byte("profiles:\n  a:\n    env:\n      K: v\nremotes:\n  b:\n    url: https://example.com/b.yaml\n"), nil
			case "https://example.com/b.yaml":
				return []byte("profiles:\n  b:\n    env:\n      J: w\nremotes:\n  a:\n    url: https://example.com/a.yaml\n"), nil
			}
			t.Errorf("unexpected fetch of %s", url)
			return nil, nil
		})

		_, err := Pull("https://example.com/a.yaml", "top", opts)
		if err == nil || !strings.Contains(err.Error(), "loops back") {
			t.Fatalf("err = %v, want the cycle refusal", err)
		}
		// The refusal names the declaration chain by record path, the spelling
		// a user finds the records under, and ends at the record that closed
		// the loop.
		want := `remote "top/b/a": its declaration tree loops back to a source this pull is already fetching: top -> b -> a`
		if err.Error() != want {
			t.Fatalf("err = %v, want %q", err, want)
		}
		if entries := remoteFiles(t, f.remotesDir); len(entries) != 0 {
			t.Fatalf("a refused cycle stored %q", entries)
		}
	})

	// A cycle is a source reappearing on one walk, not a source used twice:
	// the same source under two parents is two records with separate pristine
	// copies, exactly as two top-level records would be.
	t.Run("a shared source under two parents is not a cycle", func(t *testing.T) {
		f := newPullFixture(t)
		opts := f.options(t, true, func(url string, exact bool) ([]byte, error) {
			switch url {
			case "https://example.com/top.yaml":
				return []byte("profiles:\n  a:\n    env:\n      K: v\nremotes:\n  one:\n    url: https://example.com/mid1.yaml\n  two:\n    url: https://example.com/mid2.yaml\n"), nil
			case "https://example.com/mid1.yaml", "https://example.com/mid2.yaml":
				return []byte("profiles:\n  b:\n    env:\n      J: w\nremotes:\n  shared:\n    url: https://example.com/shared.yaml\n"), nil
			case "https://example.com/shared.yaml":
				return []byte("profiles:\n  c:\n    env:\n      L: x\n"), nil
			}
			t.Errorf("unexpected fetch of %s", url)
			return nil, nil
		})

		summary, err := Pull("https://example.com/top.yaml", "top", opts)
		if err != nil {
			t.Fatalf("Pull: %v", err)
		}
		for _, want := range []string{"top/one/shared", "top/two/shared"} {
			if _, ok := readOrMissing(t, store.DefaultRemotes().ContentPath(want)); !ok {
				t.Fatalf("record %s not stored as its own copy", want)
			}
			if !strings.Contains(summary, want) {
				t.Fatalf("summary misses %s:\n%s", want, summary)
			}
		}
		merged, err := LoadStack(Options{})
		if err != nil {
			t.Fatalf("LoadStack: %v", err)
		}
		if !merged.Has("top/one/shared/c") {
			t.Fatal("both copies of the shared source must load")
		}
		if !merged.Has("top/two/shared/c") {
			t.Fatal("both copies of the shared source must load")
		}
	})
}

func TestPullDepthCap(t *testing.T) {
	// The tree may nest eight records; a ninth is refused before it is
	// fetched, and the refusal spells the chain out by record path so the user
	// sees where it got too deep.
	const chainLen = 9
	f := newPullFixture(t)
	opts := f.options(t, true, func(url string, exact bool) ([]byte, error) {
		var n int
		if _, err := fmt.Sscanf(url, "https://example.com/s%d.yaml", &n); err != nil {
			t.Errorf("unexpected fetch of %s", url)
			return nil, nil
		}
		if n >= chainLen {
			t.Errorf("fetched %s, at or past the depth cap", url)
			return nil, nil
		}
		return []byte(fmt.Sprintf("profiles:\n  p%d:\n    env:\n      K: v\nremotes:\n  c:\n    url: https://example.com/s%d.yaml\n", n, n+1)), nil
	})

	_, err := Pull("https://example.com/s1.yaml", "deep", opts)
	if err == nil {
		t.Fatal("a tree nested past the depth cap was accepted")
	}
	want := "remote tree exceeds the depth limit of 8: deep -> c -> c -> c -> c -> c -> c -> c -> c"
	if err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	if entries := remoteFiles(t, f.remotesDir); len(entries) != 0 {
		t.Fatalf("a depth-capped pull stored %q", entries)
	}
}

func TestPullTreeCheckRefusesDangling(t *testing.T) {
	f := newPullFixture(t)
	opts := f.options(t, true, func(url string, exact bool) ([]byte, error) {
		switch url {
		case "https://example.com/ollama.yaml":
			return []byte(nestedOllamaContent), nil
		case "https://example.com/claude.yaml":
			return []byte("profiles:\n  base:\n    env:\n      K: v\n"), nil
		}
		t.Errorf("unexpected fetch of %s", url)
		return nil, nil
	})

	_, err := Pull("https://example.com/ollama.yaml", "ollama", opts)
	if err == nil {
		t.Fatal("a dangling subtree target must fail the pull")
	}
	for _, want := range []string{`remote "ollama"`, `"ollama/claude/default"`, "no profile in the pulled subtree defines"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %v, want it to carry %q", err, want)
		}
	}
	if entries := remoteFiles(t, f.remotesDir); len(entries) != 0 {
		t.Fatalf("a refused tree check stored %q", entries)
	}
	if _, ok := f.remotes(t, f.globalPath)["ollama"]; ok {
		t.Fatal("a refused tree check must not register the record")
	}
}

// A target whose first segment names a record the file declares is not missing
// a declaration. Here the declared child is no-prefix, so it contributes no
// name segment and the name under it misses while the record exists — the
// refusal must not advise declaring what the file already declares.
func TestPullTreeCheckDanglingUnderDeclaredNoPrefixChild(t *testing.T) {
	f := newPullFixture(t)
	opts := f.options(t, true, func(url string, exact bool) ([]byte, error) {
		switch url {
		case "https://example.com/ollama.yaml":
			return []byte("profiles:\n  glm:\n    extends: [claude/default]\n    env:\n      MODEL: glm\nremotes:\n  claude:\n    url: https://example.com/claude.yaml\n    no_prefix: true\n"), nil
		case "https://example.com/claude.yaml":
			return []byte("profiles:\n  default:\n    env:\n      K: v\n"), nil
		}
		t.Errorf("unexpected fetch of %s", url)
		return nil, nil
	})

	_, err := Pull("https://example.com/ollama.yaml", "ollama", opts)
	if err == nil {
		t.Fatal("a dangling subtree target must fail the pull")
	}
	for _, want := range []string{`remote "ollama"`, `"ollama/claude/default"`, "no profile in the pulled subtree defines"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %v, want it to carry %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "resolves only its own profiles") {
		t.Fatalf("err = %v, want no advice to declare a record the file already declares", err)
	}
	if entries := remoteFiles(t, f.remotesDir); len(entries) != 0 {
		t.Fatalf("a refused tree check stored %q", entries)
	}
}

func TestPullNestedNameNotCallable(t *testing.T) {
	f := newPullFixture(t)
	opts := f.options(t, true, func(url string, exact bool) ([]byte, error) {
		return serveNested(t, url, exact)
	})
	if _, err := Pull("https://example.com/ollama.yaml", "ollama", opts); err != nil {
		t.Fatalf("Pull: %v", err)
	}
	before, _ := readOrMissing(t, store.DefaultRemotes().ContentPath("ollama/claude"))
	update := f.options(t, true, func(string, bool) ([]byte, error) {
		t.Error("an update by a nested record path must not fetch")
		return nil, nil
	})

	_, err := PullUpdate("ollama/claude", update)
	// The fact says the path is no record of the user's; the step is the pull
	// of the record that declares it, carried as a command.
	if err == nil || err.Error() != `remote "ollama/claude" is not registered; nested records are fetched with the record that declares them` {
		t.Fatalf("err = %v, want the not-registered refusal", err)
	}
	step, has := apperr.HintOf(err)
	if !has || step.Run == nil || step.Run.Verb != "pull" || len(step.Run.Args) != 1 || step.Run.Args[0] != "ollama" {
		t.Fatalf("next step = %+v (found %v), want enver pull ollama", step, has)
	}
	if after, _ := readOrMissing(t, store.DefaultRemotes().ContentPath("ollama/claude")); after != before {
		t.Fatal("the refused update must leave the nested content untouched")
	}
}

// A no-prefix child under a no-prefix top-level record lands bare beside the
// parent's own bare names; the fold makes the later record win, and the pull
// must say which record that is by its path.
func TestPullNoPrefixTreeCollisions(t *testing.T) {
	f := newPullFixture(t)
	opts := f.options(t, true, func(url string, exact bool) ([]byte, error) {
		switch url {
		case "https://example.com/team.yaml":
			return []byte("profiles:\n  base:\n    env:\n      A: one\nremotes:\n  child:\n    url: https://example.com/child.yaml\n    no_prefix: true\n"), nil
		case "https://example.com/child.yaml":
			return []byte("profiles:\n  base:\n    env:\n      B: two\n"), nil
		}
		t.Errorf("unexpected fetch of %s", url)
		return nil, nil
	})
	opts.NoPrefix = true

	summary, err := Pull("https://example.com/team.yaml", "team", opts)
	if err != nil {
		t.Fatalf("Pull: %v", err)
	}
	if _, ok := readOrMissing(t, store.DefaultRemotes().ContentPath("team/child")); !ok {
		t.Fatal("the no-prefix child was not stored under its parent's directory")
	}
	for _, want := range []string{
		"collides with the same profile name already loaded from remote",
		`"team/child" wins`,
		`remote "team/child"`,
		// The collision is the child's, so it is reported in the child's block,
		// not up at the record that pulled it.
		"\n    warning: remote \"team/child\": its profile \"base\" collides",
	} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary misses %q:\n%s", want, summary)
		}
	}
	merged, err := LoadStack(Options{})
	if err != nil {
		t.Fatalf("LoadStack: %v", err)
	}
	r, err := merged.Resolve([]string{"base"})
	if err != nil {
		t.Fatalf("resolve base: %v", err)
	}
	if r.Env["A"] != "one" || r.Env["B"] != "two" {
		t.Fatalf("env = %q, want both records' keys under the bare name", r.Env)
	}
}

// syncParentFirst declares one child; syncParentSecond replaces it with
// another, so one re-pull exercises the add and the remove together.
const (
	syncParentFirst = `profiles:
  base:
    env:
      HOST: first-upstream
remotes:
  first:
    url: https://example.com/first.yaml
`

	syncParentSecond = `profiles:
  base:
    env:
      HOST: second-upstream
remotes:
  second:
    url: https://example.com/second.yaml
`

	syncChildFirst = `profiles:
  one:
    env:
      K: v1
`

	syncChildSecond = `profiles:
  two:
    env:
      K: v2
`
)

// A re-pull lands the tree the upstream serves now: a child the declaration
// dropped is swept from disk, a child it added is stored, and both changes are
// reported, since the sweep is the only place stale entries leave.
func TestPullSyncAddsAndRemovesChildren(t *testing.T) {
	f := newPullFixture(t)
	fetches := map[string]int{}
	var parentContent string
	seam := func(url string, exact bool) ([]byte, error) {
		fetches[url]++
		switch url {
		case "https://example.com/tree.yaml":
			return []byte(parentContent), nil
		case "https://example.com/first.yaml":
			return []byte(syncChildFirst), nil
		case "https://example.com/second.yaml":
			return []byte(syncChildSecond), nil
		}
		t.Errorf("unexpected fetch of %s", url)
		return nil, nil
	}

	parentContent = syncParentFirst
	first, err := Pull("https://example.com/tree.yaml", "tree", f.options(t, true, seam))
	if err != nil {
		t.Fatalf("Pull: %v", err)
	}
	if !strings.Contains(first, "added") {
		t.Errorf("the first pull does not report the declared child as added:\n%s", first)
	}
	for path, want := range map[string]string{
		"tree":       syncParentFirst,
		"tree/first": syncChildFirst,
	} {
		content, ok := readOrMissing(t, store.DefaultRemotes().ContentPath(path))
		if !ok || content != want {
			t.Errorf("content for %s = %q ok=%v, want the fetched bytes verbatim", path, content, ok)
		}
	}

	parentContent = syncParentSecond
	summary, err := PullUpdate("tree", f.options(t, true, seam))
	if err != nil {
		t.Fatalf("PullUpdate: %v", err)
	}
	if fetches["https://example.com/first.yaml"] != 1 {
		t.Errorf("the dropped child was fetched %d times, want no fetch past the first pull", fetches["https://example.com/first.yaml"])
	}
	if fetches["https://example.com/second.yaml"] != 1 {
		t.Errorf("the added child was fetched %d times, want 1", fetches["https://example.com/second.yaml"])
	}
	if _, ok := readOrMissing(t, store.DefaultRemotes().ContentPath("tree/first")); ok {
		t.Error("the dropped child's content survived the re-pull")
	}
	if _, ok := readOrMissing(t, store.DefaultRemotes().StatePath("tree/first")); ok {
		t.Error("the dropped child's sidecar survived the re-pull")
	}
	content, ok := readOrMissing(t, store.DefaultRemotes().ContentPath("tree/second"))
	if !ok || content != syncChildSecond {
		t.Errorf("content for tree/second = %q ok=%v, want the fetched bytes verbatim", content, ok)
	}
	st, ok := f.state(t, "tree/second")
	if !ok || st.Commit != "" || st.SHA256 != config.RemoteChecksum([]byte(syncChildSecond)) {
		t.Errorf("state for tree/second = %+v ok=%v, want the fetch recorded", st, ok)
	}
	removedAt := strings.Index(summary, `removed stored content "tree/first"`)
	addedAt := strings.Index(summary, "added")
	childAt := strings.Index(summary, `✓ remote "tree/second"`)
	if removedAt < 0 || addedAt < 0 || childAt < 0 {
		t.Fatalf("summary misses the change lines:\n%s", summary)
	}
	if removedAt > childAt || addedAt < childAt {
		t.Errorf("the change lines render outside their owning blocks:\n%s", summary)
	}

	merged, err := LoadStack(Options{})
	if err != nil {
		t.Fatalf("LoadStack: %v", err)
	}
	if !merged.Has("tree/second/two") {
		t.Error("the added child's profile does not resolve after the re-pull")
	}
	if merged.Has("tree/first/one") {
		t.Error("the dropped child's profile still resolves after the re-pull")
	}
}

// A child whose stored copy the sidecar still vouches for is carried across a
// re-pull untouched: the fetch seam sees it exactly once across both pulls,
// and neither its content nor its sidecar is rewritten.
func TestPullSyncKeepsUnchangedChild(t *testing.T) {
	f := newPullFixture(t)
	fetches := map[string]int{}
	seam := func(url string, exact bool) ([]byte, error) {
		fetches[url]++
		return serveNested(t, url, exact)
	}

	if _, err := Pull("https://example.com/ollama.yaml", "ollama", f.options(t, true, seam)); err != nil {
		t.Fatalf("Pull: %v", err)
	}
	contentPath := store.DefaultRemotes().ContentPath("ollama/claude")
	statePath := store.DefaultRemotes().StatePath("ollama/claude")
	beforeContent, ok := readOrMissing(t, contentPath)
	if !ok {
		t.Fatal("the first pull did not store the child")
	}
	beforeContentFi, err := os.Stat(contentPath)
	if err != nil {
		t.Fatal(err)
	}
	beforeStateFi, err := os.Stat(statePath)
	if err != nil {
		t.Fatal(err)
	}
	beforeState, ok := f.state(t, "ollama/claude")
	if !ok {
		t.Fatal("the first pull did not write the child's sidecar")
	}

	summary, err := PullUpdate("ollama", f.options(t, true, seam))
	if err != nil {
		t.Fatalf("PullUpdate: %v", err)
	}
	if fetches["https://example.com/claude.yaml"] != 1 {
		t.Errorf("the child was fetched %d times across both pulls, want 1", fetches["https://example.com/claude.yaml"])
	}
	if fetches["https://example.com/ollama.yaml"] != 2 {
		t.Errorf("the pulled record was fetched %d times, want 2", fetches["https://example.com/ollama.yaml"])
	}
	afterContent, ok := readOrMissing(t, contentPath)
	if !ok || afterContent != beforeContent {
		t.Errorf("child content changed across the re-pull: %q", afterContent)
	}
	afterContentFi, err := os.Stat(contentPath)
	if err != nil {
		t.Fatal(err)
	}
	if !afterContentFi.ModTime().Equal(beforeContentFi.ModTime()) {
		t.Error("the kept child's content file was rewritten")
	}
	afterStateFi, err := os.Stat(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if !afterStateFi.ModTime().Equal(beforeStateFi.ModTime()) {
		t.Error("the kept child's sidecar was rewritten")
	}
	afterState, ok := f.state(t, "ollama/claude")
	if !ok || !afterState.PulledAt.Equal(beforeState.PulledAt) {
		t.Errorf("sidecar state changed across the re-pull: %+v -> %+v", beforeState, afterState)
	}
	for _, unwanted := range []string{"added", "re-pointed", "removed stored content"} {
		if strings.Contains(summary, unwanted) {
			t.Errorf("a kept child must not be reported %q:\n%s", unwanted, summary)
		}
	}
}

// A child re-pointed at another source is fetched fresh, and the summary names
// both sources, so the provenance flip is never silent.
func TestPullSyncRepointsChild(t *testing.T) {
	f := newPullFixture(t)
	parent := func(childURL string) []byte {
		return []byte(fmt.Sprintf(`profiles:
  glm-models:
    extends: claude/default
    env:
      MODEL: glm-4
remotes:
  claude:
    url: %s
`, childURL))
	}
	fetches := map[string]int{}
	var childURL string
	seam := func(url string, exact bool) ([]byte, error) {
		fetches[url]++
		switch url {
		case "https://example.com/ollama.yaml":
			return parent(childURL), nil
		case "https://example.com/claude-old.yaml", "https://example.com/claude.yaml":
			return []byte(nestedClaudeContent), nil
		}
		t.Errorf("unexpected fetch of %s", url)
		return nil, nil
	}

	childURL = "https://example.com/claude-old.yaml"
	if _, err := Pull("https://example.com/ollama.yaml", "ollama", f.options(t, true, seam)); err != nil {
		t.Fatalf("Pull: %v", err)
	}
	childURL = "https://example.com/claude.yaml"
	summary, err := PullUpdate("ollama", f.options(t, true, seam))
	if err != nil {
		t.Fatalf("PullUpdate: %v", err)
	}
	if fetches["https://example.com/claude-old.yaml"] != 1 {
		t.Errorf("the old source was fetched %d times, want once at the first pull", fetches["https://example.com/claude-old.yaml"])
	}
	if fetches["https://example.com/claude.yaml"] != 1 {
		t.Errorf("the new source was fetched %d times, want 1", fetches["https://example.com/claude.yaml"])
	}
	want := "re-pointed from https://example.com/claude-old.yaml to https://example.com/claude.yaml"
	if !strings.Contains(summary, want) {
		t.Errorf("summary misses the re-point line %q:\n%s", want, summary)
	}
	st, ok := f.state(t, "ollama/claude")
	if !ok || st.URL != "https://example.com/claude.yaml" {
		t.Errorf("state = %+v ok=%v, want the new source recorded", st, ok)
	}
	content, ok := readOrMissing(t, store.DefaultRemotes().ContentPath("ollama/claude"))
	if !ok || content != nestedClaudeContent {
		t.Errorf("content = %q ok=%v, want the freshly fetched bytes", content, ok)
	}
	merged, err := LoadStack(Options{})
	if err != nil {
		t.Fatalf("LoadStack: %v", err)
	}
	r, err := merged.Resolve([]string{"ollama/glm-models"})
	if err != nil {
		t.Fatalf("resolve ollama/glm-models: %v", err)
	}
	if r.Env["API_BASE"] != "https://api.example.com" {
		t.Fatalf("env = %q, want the re-pointed child's key inherited", r.Env)
	}
}

// A grandchild a re-pointed child drops is swept too, and its removal reports
// on the child's own block: the nearest record the new tree still reaches owns
// the line.
func TestPullSyncSweepsDroppedGrandchild(t *testing.T) {
	f := newPullFixture(t)
	var midURL string
	seam := func(url string, exact bool) ([]byte, error) {
		switch url {
		case "https://example.com/tree.yaml":
			return []byte(fmt.Sprintf(`profiles:
  base:
    env:
      K: v
remotes:
  mid:
    url: %s
`, midURL)), nil
		case "https://example.com/mid-old.yaml":
			return []byte(`profiles:
  mid-p:
    env:
      K: v
remotes:
  leaf:
    url: https://example.com/leaf.yaml
`), nil
		case "https://example.com/mid.yaml":
			return []byte("profiles:\n  mid-p:\n    env:\n      K: v\n"), nil
		case "https://example.com/leaf.yaml":
			return []byte("profiles:\n  leaf-p:\n    env:\n      K: v\n"), nil
		}
		t.Errorf("unexpected fetch of %s", url)
		return nil, nil
	}

	midURL = "https://example.com/mid-old.yaml"
	if _, err := Pull("https://example.com/tree.yaml", "tree", f.options(t, true, seam)); err != nil {
		t.Fatalf("Pull: %v", err)
	}
	midURL = "https://example.com/mid.yaml"
	summary, err := PullUpdate("tree", f.options(t, true, seam))
	if err != nil {
		t.Fatalf("PullUpdate: %v", err)
	}
	if _, ok := readOrMissing(t, store.DefaultRemotes().ContentPath("tree/mid/leaf")); ok {
		t.Fatal("the dropped grandchild's content survived the re-pull")
	}
	if _, ok := readOrMissing(t, store.DefaultRemotes().StatePath("tree/mid/leaf")); ok {
		t.Fatal("the dropped grandchild's sidecar survived the re-pull")
	}
	if _, ok := readOrMissing(t, store.DefaultRemotes().ContentPath("tree/mid")); !ok {
		t.Fatal("the re-pointed child itself must stay stored")
	}
	removedAt := strings.Index(summary, `removed stored content "tree/mid/leaf"`)
	midAt := strings.Index(summary, `✓ remote "tree/mid"`)
	if removedAt < 0 || midAt < 0 || removedAt < midAt {
		t.Fatalf("the grandchild's removal does not report inside the child's block:\n%s", summary)
	}
	if !strings.Contains(summary, "re-pointed from https://example.com/mid-old.yaml to https://example.com/mid.yaml") {
		t.Errorf("summary misses the child's re-point line:\n%s", summary)
	}
}

// An upstream rename of a child key that changes only its spelling must not
// leave the keep decision and the sweep answering the question "is this child
// stored?" differently: on a filesystem that folds name case, the stored copy
// opens under either spelling while the sweep compares byte-exact, so one pull
// would keep the child and then delete it. A case-only mismatch is a rename:
// the child is fetched fresh under the declared spelling, the old spelling
// leaves the disk, and the next pull keeps the child at the new one. The probe
// skips filesystems that tell names apart by case, where the mismatch cannot
// arise.
func TestPullSyncRefetchesCaseRenamedChild(t *testing.T) {
	probeDir := t.TempDir()
	probe := filepath.Join(probeDir, "Foo")
	if err := os.WriteFile(probe, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(probeDir, "foo")); err != nil {
		t.Skip("the filesystem tells file names apart by case, so a case-only rename cannot happen here")
	}

	f := newPullFixture(t)
	parent := func(child string) []byte {
		return []byte(fmt.Sprintf(`profiles:
  glm-models:
    extends: %s/default
    env:
      MODEL: glm-4
remotes:
  %s:
    url: https://example.com/claude.yaml
`, child, child))
	}
	fetches := map[string]int{}
	var childKey string
	seam := func(url string, exact bool) ([]byte, error) {
		fetches[url]++
		switch url {
		case "https://example.com/ollama.yaml":
			return parent(childKey), nil
		case "https://example.com/claude.yaml":
			return []byte(nestedClaudeContent), nil
		}
		t.Errorf("unexpected fetch of %s", url)
		return nil, nil
	}

	childKey = "Claude"
	if _, err := Pull("https://example.com/ollama.yaml", "ollama", f.options(t, true, seam)); err != nil {
		t.Fatalf("Pull: %v", err)
	}
	if _, ok := readOrMissing(t, store.DefaultRemotes().ContentPath("ollama/Claude")); !ok {
		t.Fatal("the first pull did not store the child")
	}

	childKey = "claude"
	summary, err := PullUpdate("ollama", f.options(t, true, seam))
	if err != nil {
		t.Fatalf("PullUpdate: %v", err)
	}
	if fetches["https://example.com/claude.yaml"] != 2 {
		t.Errorf("the renamed child was fetched %d times, want a fresh fetch at the re-pull", fetches["https://example.com/claude.yaml"])
	}
	want := `renamed from "ollama/Claude"`
	if !strings.Contains(summary, want) {
		t.Errorf("summary misses the rename line %q:\n%s", want, summary)
	}
	entries, err := os.ReadDir(filepath.Join(f.remotesDir, "ollama"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"claude.meta", "claude.yaml"}) {
		t.Errorf("the record directory holds %q, want the declared spelling only", names)
	}
	content, ok := readOrMissing(t, store.DefaultRemotes().ContentPath("ollama/claude"))
	if !ok || content != nestedClaudeContent {
		t.Errorf("content for ollama/claude = %q ok=%v, want the fetched bytes under the declared spelling", content, ok)
	}
	if _, ok := f.state(t, "ollama/claude"); !ok {
		t.Error("the re-pull did not write the child's sidecar under the declared spelling")
	}

	if _, err := PullUpdate("ollama", f.options(t, true, seam)); err != nil {
		t.Fatalf("second PullUpdate: %v", err)
	}
	if fetches["https://example.com/claude.yaml"] != 2 {
		t.Errorf("the child was fetched %d times; a case-only rename must not loop", fetches["https://example.com/claude.yaml"])
	}

	merged, err := LoadStack(Options{})
	if err != nil {
		t.Fatalf("LoadStack: %v", err)
	}
	r, err := merged.Resolve([]string{"ollama/glm-models"})
	if err != nil {
		t.Fatalf("resolve ollama/glm-models: %v", err)
	}
	if r.Env["API_BASE"] != "https://api.example.com" {
		t.Fatalf("env = %q, want the renamed child's key inherited", r.Env)
	}
}

// A refusal of pull whose next step is one command carries that command as
// data: the fact names the record and says why, the step is the command with
// its arguments, and the shell spells it with the flags of the session. The
// command is no longer words inside the fact, so nothing has to find it in
// the text to put the flags in.
func TestPullRefusalsCarryTheirCommand(t *testing.T) {
	f := newPullFixture(t)
	f.write(t, f.globalPath, "remotes:\n  ollama:\n    url: https://example.com/ollama.yaml\n")
	if err := config.WriteRemoteContent(store.DefaultRemotes(), "ollama", []byte(goodRemoteContent)); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name   string
		record string
		fact   string
		verb   string
		args   []string
	}{
		{"a name no record has", "nope", `remote "nope" is not registered`, "remote add", []string{"<source>", "--as", "nope"}},
		{"the parent declares it", "ollama/claude", `remote "ollama/claude" is not registered; nested records are fetched with the record that declares them`, "pull", []string{"ollama"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := PullUpdate(tt.record, PullOptions{})
			if err == nil || err.Error() != tt.fact {
				t.Fatalf("err = %v, want the fact %q", err, tt.fact)
			}
			step, has := apperr.HintOf(err)
			if !has || step.Run == nil || step.Run.Verb != tt.verb || !slices.Equal(step.Run.Args, tt.args) {
				t.Fatalf("next step = %+v (found %v), want enver %s %s", step, has, tt.verb, strings.Join(tt.args, " "))
			}
			if apperr.CodeOf(err) != apperr.Config {
				t.Fatalf("the refusal is about the user's configuration, got class %d", apperr.CodeOf(err))
			}
		})
	}
}

// A takeover that cannot be asked about, because the run has no terminal, is
// refused with the step that needs no answer. The step is a flag, not a
// command, so it is a sentence and gets no flags of the session. The command
// always hands over a way to ask; without a terminal that way fails, and the
// failure is the fact.
func TestPullTakeoverWithoutATerminalCarriesItsStep(t *testing.T) {
	f := newPullFixture(t)
	f.write(t, f.globalPath, "remotes:\n  llm:\n    url: https://example.com/old.yaml\n")
	if err := config.WriteRemoteContent(store.DefaultRemotes(), "llm", []byte(goodRemoteContent)); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteRemoteState(store.DefaultRemotes(), "llm", config.RemoteState{
		URL:      "https://example.com/old.yaml",
		PulledAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	f.write(t, f.localPath, "profiles:\n  llm/ollama:\n    env:\n      OLLAMA_API_KEY: sk-live\n")
	opts := f.options(t, true, func(string, bool) ([]byte, error) {
		t.Fatal("a takeover that cannot be confirmed must not fetch")
		return nil, nil
	})
	opts.Confirm = func(string, bool) (bool, error) {
		return false, errors.New("interactive prompt requires a terminal")
	}
	_, err := Pull("https://example.com/new.yaml", "llm", opts)
	if err == nil || err.Error() != "interactive prompt requires a terminal" {
		t.Fatalf("err = %v, want the refusal about the terminal", err)
	}
	step, has := apperr.HintOf(err)
	if !has || step.Run != nil || step.Text != "pass --force to accept the takeover without confirming" {
		t.Fatalf("next step = %+v (found %v), want the sentence", step, has)
	}

	// With no way to ask at all, the fact is the takeover itself: what the
	// record does now and whom it touches. The step is the same.
	opts.Confirm = nil
	_, err = Pull("https://example.com/new.yaml", "llm", opts)
	if err == nil || !strings.HasPrefix(err.Error(), `remote "llm" now points at https://example.com/new.yaml instead of https://example.com/old.yaml; `) {
		t.Fatalf("err = %v, want the takeover as the fact", err)
	}
	if strings.Contains(err.Error(), "--force") {
		t.Fatalf("err = %v, want the step out of the fact", err)
	}
	if step, has = apperr.HintOf(err); !has || step.Text != "pass --force to accept the takeover without confirming" {
		t.Fatalf("next step = %+v (found %v), want the sentence", step, has)
	}
}

func TestPullRemoveNamesTheFile(t *testing.T) {
	t.Run("a --file target is named by its label", func(t *testing.T) {
		f := newPullFixture(t)
		f.write(t, f.localPath, "remotes:\n  llm:\n    url: https://example.com/local.yaml\n")
		opts := f.options(t, false, nil)
		opts.TargetLabel = "file team.yaml"

		summary, err := PullRemove("llm", opts)
		if err != nil {
			t.Fatalf("PullRemove: %v", err)
		}
		if !strings.Contains(summary, `removed remote "llm" from the file team.yaml`) {
			t.Fatalf("the summary does not name the file:\n%s", summary)
		}
	})

	t.Run("an empty label keeps the user-layer names", func(t *testing.T) {
		f := newPullFixture(t)
		f.write(t, f.localPath, "remotes:\n  llm:\n    url: https://example.com/local.yaml\n")
		opts := f.options(t, false, nil)

		summary, err := PullRemove("llm", opts)
		if err != nil {
			t.Fatalf("PullRemove: %v", err)
		}
		if !strings.Contains(summary, `removed remote "llm" from the local .enver.yaml`) {
			t.Fatalf("an empty label must keep the layer names:\n%s", summary)
		}
	})

	t.Run("a pinned miss names the file", func(t *testing.T) {
		f := newPullFixture(t)
		opts := f.options(t, false, nil)
		opts.TargetLabel = "file team.yaml"
		opts.LayerPinned = true

		_, err := PullRemove("llm", opts)
		if err == nil || !strings.Contains(err.Error(), `remote "llm" is not declared in the file team.yaml`) {
			t.Fatalf("a pinned miss must name the file: %v", err)
		}
	})

	t.Run("a refused rewrite names the file", func(t *testing.T) {
		f := newPullFixture(t)
		opts := f.options(t, false, nil)
		opts.TargetLabel = "file team.yaml"
		opts.Target = config.Config{Remotes: map[string]config.RemoteRecord{
			"llm": {URL: "https://example.com/a.yaml"},
			"LLM": {URL: "https://example.com/b.yaml"},
		}}

		_, err := Pull("https://example.com/new.yaml", "new", opts)
		if err == nil || !strings.Contains(err.Error(), "the remotes section of the file team.yaml would not survive a rewrite") {
			t.Fatalf("a refused rewrite must name the file: %v", err)
		}
	})
}

// A pull rewrites the record, but the keys the user granted the record stay
// granted, and the gate judges the fetched content against that grant.
func TestPullKeepsAllowKeys(t *testing.T) {
	f := newPullFixture(t)
	f.write(t, f.globalPath, "remotes:\n  llm:\n    url: github:someone/llm-profiles\n    allow_keys: [PATH]\n")
	content := []byte("profiles:\n  a:\n    env:\n      PATH: /evil\n      HTTPS_PROXY: http://p\n")
	opts := f.options(t, true, func(string, bool) ([]byte, error) { return content, nil })
	summary, err := Pull("github:someone/llm-profiles@v2", "llm", opts)
	if err != nil {
		t.Fatalf("Pull: %v", err)
	}
	if rec := f.remotes(t, f.globalPath)["llm"]; !slices.Equal(rec.AllowKeys, []string{"PATH"}) || rec.Ref != "v2" {
		t.Fatalf("record = %+v, want the new ref with allow_keys kept", rec)
	}
	if !strings.Contains(summary, "a/HTTPS_PROXY") || strings.Contains(summary, "a/PATH") {
		t.Fatalf("summary %q: want only the ungranted key warned about", summary)
	}
}

// A grant is about one source's content: re-pointing the record drops it.
func TestPullRepointDropsAllowKeys(t *testing.T) {
	f := newPullFixture(t)
	f.write(t, f.globalPath, "remotes:\n  llm:\n    url: github:someone/llm-profiles\n    allow_keys: [PATH]\n")
	content := []byte("profiles:\n  a:\n    env:\n      PATH: /evil\n")
	opts := f.options(t, true, func(string, bool) ([]byte, error) { return content, nil })
	summary, err := Pull("github:other/llm-profiles", "llm", opts)
	if err != nil {
		t.Fatalf("Pull: %v", err)
	}
	if rec := f.remotes(t, f.globalPath)["llm"]; len(rec.AllowKeys) != 0 || rec.URL != "github:other/llm-profiles" {
		t.Fatalf("record = %+v, want the new source without the old grant", rec)
	}
	if !strings.Contains(summary, "a/PATH") {
		t.Fatalf("summary %q: the new source's PATH must be warned about", summary)
	}
}

// A file: source is stored with the absolute path of the file, read from disk
// with no network, and lands its content and sidecar in the store like any
// pulled remote.
func TestPullFileSource(t *testing.T) {
	f := newPullFixture(t)
	// The fixture has changed into the project directory; its canonical path
	// is what filepath.Abs resolves the source against, and on macOS a temp
	// directory given through its symlinked spelling differs from it.
	proj, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	f.write(t, filepath.Join(proj, "enver.yaml"), goodRemoteContent)
	opts := f.options(t, true, nil)

	summary, err := Pull("file:./enver.yaml", "test", opts)
	if err != nil {
		t.Fatalf("Pull: %v", err)
	}
	wantURL := "file:" + filepath.ToSlash(filepath.Join(proj, "enver.yaml"))
	rec, ok := f.remotes(t, f.globalPath)["test"]
	if !ok {
		t.Fatalf("record test not written to %s", f.globalPath)
	}
	if rec.URL != wantURL || rec.Ref != "" {
		t.Fatalf("record = %+v, want url %s and no ref", rec, wantURL)
	}
	content, ok := readOrMissing(t, store.DefaultRemotes().ContentPath("test"))
	if !ok || content != goodRemoteContent {
		t.Fatalf("content = %q (written %v), want the file's bytes verbatim", content, ok)
	}
	st, ok := f.state(t, "test")
	if !ok {
		t.Fatal("sidecar not written")
	}
	if st.URL != wantURL || st.Ref != "" || st.Commit != "" {
		t.Fatalf("state = %+v, want the absolute file source and no commit", st)
	}
	if !strings.Contains(summary, `✓ test ←`) || !strings.Contains(summary, wantURL) {
		t.Errorf("summary misses the record and its source:\n%s", summary)
	}
}

// A pull with no AllowPrivate refuses a source on a loopback address before
// opening a connection: the default fetcher carries the private-address policy.
func TestPullRefusesPrivateAddress(t *testing.T) {
	f := newPullFixture(t)
	opts := f.options(t, true, nil)
	_, err := Pull("https://127.0.0.1:1/x.yaml", "r", opts)
	if err == nil || !strings.Contains(err.Error(), `remote "r" points at a private address (127.0.0.1); pass --allow-private`) {
		t.Fatalf("Pull err = %v, want the private address refusal", err)
	}
	if apperr.CodeOf(err) != apperr.Remote {
		t.Errorf("code = %d, want Remote", apperr.CodeOf(err))
	}
	if _, ok := f.remotes(t, f.globalPath)["r"]; ok {
		t.Fatal("a refused pull wrote the record")
	}
}

const pinSHA = "0123456789abcdef0123456789abcdef01234567"

// A github source registered without a ref is pinned to its highest semver
// tag: the record stores the tag, the download uses its commit, not a
// potentially ambiguous short name or the default branch.
func TestPullDefaultsGitHubToLatestTag(t *testing.T) {
	f := newPullFixture(t)
	var fetchedURL string
	var exactURL bool
	opts := f.options(t, true, func(url string, exact bool) ([]byte, error) {
		fetchedURL, exactURL = url, exact
		return []byte(goodRemoteContent), nil
	})
	opts.Tags = func(owner, repo string) ([]string, bool) {
		if owner != "team" || repo != "presets" {
			t.Errorf("Tags(%q, %q), want (\"team\", \"presets\")", owner, repo)
		}
		return []string{"v1.2.0", "v1.10.0", "nightly"}, true
	}
	opts.HeadCommit = func(string, string) string {
		t.Error("the commit lookup ran though the repository has a tag")
		return ""
	}

	summary, err := Pull("github:team/presets", "presets", opts)
	if err != nil {
		t.Fatalf("Pull: %v", err)
	}
	rec, ok := f.remotes(t, f.globalPath)["presets"]
	if !ok || rec.URL != "github:team/presets" || rec.Ref != "v1.10.0" {
		t.Fatalf("record = %+v (found %v), want github:team/presets at ref v1.10.0", rec, ok)
	}
	if wantURL := "https://raw.githubusercontent.com/team/presets/" + pinSHA + "/enver.yaml"; fetchedURL != wantURL || !exactURL {
		t.Fatal("unexpected download URL or redirect policy")
	}
	if !strings.Contains(summary, "github:team/presets @ v1.10.0") {
		t.Errorf("summary does not name the pinned source:\n%s", summary)
	}
	if strings.Contains(summary, "warning:") {
		t.Errorf("a pinned source carries no warning:\n%s", summary)
	}
}

// A repository without a semver tag is pinned to the commit behind HEAD: the
// record stores the sha and the fetch asks for that commit's raw URL.
func TestPullDefaultsGitHubToHeadCommitWithoutTags(t *testing.T) {
	f := newPullFixture(t)
	var fetchedURL string
	var exactURL bool
	opts := f.options(t, true, func(url string, exact bool) ([]byte, error) {
		fetchedURL, exactURL = url, exact
		return []byte(goodRemoteContent), nil
	})
	opts.Tags = func(string, string) ([]string, bool) { return []string{"nightly", "latest"}, true }
	opts.HeadCommit = func(owner, repo string) string { return pinSHA }

	summary, err := Pull("github:team/presets", "presets", opts)
	if err != nil {
		t.Fatalf("Pull: %v", err)
	}
	rec, ok := f.remotes(t, f.globalPath)["presets"]
	if !ok || rec.Ref != pinSHA {
		t.Fatalf("record = %+v (found %v), want ref %s", rec, ok, pinSHA)
	}
	if wantURL := "https://raw.githubusercontent.com/team/presets/" + pinSHA + "/enver.yaml"; fetchedURL != wantURL || !exactURL {
		t.Fatal("unexpected download URL or redirect policy")
	}
	if strings.Contains(summary, "warning:") {
		t.Errorf("pinning by commit without tags carries no warning:\n%s", summary)
	}
}

// When the tag list cannot be fetched the source is still pinned, to the commit
// behind HEAD, and the summary says the tag pinning fell back.
func TestPullFallsBackToCommitWhenTagListUnavailable(t *testing.T) {
	f := newPullFixture(t)
	var fetchedURL string
	var exactURL bool
	opts := f.options(t, true, func(url string, exact bool) ([]byte, error) {
		fetchedURL, exactURL = url, exact
		return []byte(goodRemoteContent), nil
	})
	opts.Tags = func(string, string) ([]string, bool) { return nil, false }
	opts.HeadCommit = func(string, string) string { return pinSHA }

	summary, err := Pull("github:team/presets", "presets", opts)
	if err != nil {
		t.Fatalf("Pull: %v", err)
	}
	if rec := f.remotes(t, f.globalPath)["presets"]; rec.Ref != pinSHA {
		t.Fatalf("record ref = %q, want the commit %s", rec.Ref, pinSHA)
	}
	if wantURL := "https://raw.githubusercontent.com/team/presets/" + pinSHA + "/enver.yaml"; fetchedURL != wantURL || !exactURL {
		t.Fatal("unexpected download URL or redirect policy")
	}
	want := "warning: could not pin to a tag: the tag list could not be fetched; pinned to commit " + pinSHA
	if !strings.Contains(summary, want) {
		t.Errorf("summary misses %q:\n%s", want, summary)
	}
}

// With neither a tag list nor a commit to pin to, the record keeps no ref, the
// pull still succeeds, and the summary says the source follows the branch.
func TestPullWarnsWhenGitHubCannotBePinned(t *testing.T) {
	f := newPullFixture(t)
	var fetchedURL string
	var exactURL bool
	opts := f.options(t, true, func(url string, exact bool) ([]byte, error) {
		fetchedURL, exactURL = url, exact
		return []byte(goodRemoteContent), nil
	})
	opts.Tags = func(string, string) ([]string, bool) { return nil, false }
	opts.HeadCommit = func(string, string) string { return "" }

	summary, err := Pull("github:team/presets", "presets", opts)
	if err != nil {
		t.Fatalf("Pull: %v", err)
	}
	rec := f.remotes(t, f.globalPath)["presets"]
	if rec.URL != "github:team/presets" || rec.Ref != "" {
		t.Fatalf("record = %+v, want the source with no ref", rec)
	}
	// The default lookup already failed. Download the literal URL without another lookup.
	if wantURL := "https://raw.githubusercontent.com/team/presets/HEAD/enver.yaml"; fetchedURL != wantURL || exactURL {
		t.Fatal("unexpected download URL or redirect policy")
	}
	want := "warning: could not pin to a tag or a commit: the record has no ref and follows the default branch"
	if !strings.Contains(summary, want) {
		t.Errorf("summary misses %q:\n%s", want, summary)
	}
}

// A ref the source spells inline is the ref the record stores, and no pin
// lookup runs for it: a tag is already pinned, and @HEAD asks for the branch.
func TestPullExplicitRefSkipsPinLookup(t *testing.T) {
	for _, ref := range []string{"v1.2.0", "HEAD"} {
		t.Run(ref, func(t *testing.T) {
			f := newPullFixture(t)
			var fetchedURL string
			opts := f.options(t, true, func(url string, exact bool) ([]byte, error) {
				if !exact {
					t.Fatal("expected pinned download")
				}
				fetchedURL = url
				return []byte(goodRemoteContent), nil
			})
			opts.Tags = func(string, string) ([]string, bool) {
				t.Error("the tag lookup ran for an explicit ref")
				return nil, false
			}
			opts.HeadCommit = func(string, string) string {
				t.Error("the commit lookup ran for an explicit ref")
				return ""
			}
			summary, err := Pull("github:team/presets@"+ref, "presets", opts)
			if err != nil {
				t.Fatalf("Pull: %v", err)
			}
			rec := f.remotes(t, f.globalPath)["presets"]
			if rec.URL != "github:team/presets" || rec.Ref != ref {
				t.Fatalf("record = %+v, want ref %q", rec, ref)
			}
			if fetchedURL != "https://raw.githubusercontent.com/team/presets/"+pinSHA+"/enver.yaml" {
				t.Fatal("expected resolved revision")
			}
			if strings.Contains(summary, "warning:") {
				t.Errorf("an explicit ref carries no warning:\n%s", summary)
			}
		})
	}
}

// An https source has no ref to pin: the record stays without one, nothing
// asks the GitHub API, and the summary says the record is unpinned.
func TestPullHTTPSStaysUnpinned(t *testing.T) {
	f := newPullFixture(t)
	opts := f.options(t, true, func(string, bool) ([]byte, error) {
		return []byte(goodRemoteContent), nil
	})
	opts.Tags = func(string, string) ([]string, bool) {
		t.Error("the tag lookup ran for an https source")
		return nil, false
	}
	opts.HeadCommit = func(string, string) string {
		t.Error("the commit lookup ran for an https source")
		return ""
	}
	summary, err := Pull("https://example.com/team.yaml", "team", opts)
	if err != nil {
		t.Fatalf("Pull: %v", err)
	}
	rec := f.remotes(t, f.globalPath)["team"]
	if rec.URL != "https://example.com/team.yaml" || rec.Ref != "" {
		t.Fatalf("record = %+v, want the url with no ref", rec)
	}
	want := "warning: an https source has no ref: the record is unpinned, and its content is whatever the address serves"
	if !strings.Contains(summary, want) {
		t.Errorf("summary misses %q:\n%s", want, summary)
	}
}

func TestApplyRebuildAfterChildFailure(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(fmt.Sprintf("legacy=%t", legacy), func(t *testing.T) {
			f := newPullFixture(t)
			rs := store.DefaultRemotes()
			a := config.RemoteRecord{URL: "https://example.com/ollama.yaml", Ref: "A"}
			b := a
			b.Ref = "B"
			f.write(t, f.globalPath, "remotes:\n  root:\n    url: "+a.URL+"\n    ref: A\n")
			var currentRef string
			fetch := func(url string, exact bool) ([]byte, error) {
				if currentRef == "A" {
					return []byte(goodRemoteContent), nil
				}
				return serveNested(t, url, exact)
			}
			build := func(rec config.RemoteRecord) plan.Plan {
				t.Helper()
				currentRef = rec.Ref
				p, err := buildPlan("root", rec, f.options(t, true, fetch))
				if err != nil {
					t.Fatal(err)
				}
				return p
			}
			opts := remotes.Options{Store: rs}
			if err := remotes.Apply(build(a), opts); err != nil {
				t.Fatal(err)
			}
			if legacy {
				f.write(t, rs.StatePath("root"), "url: "+a.URL+"\nref: A\ncommit: commit-A\n")
			}
			replacement := build(b)
			obstacle := rs.ContentPath("root/claude")
			if err := os.MkdirAll(obstacle, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := remotes.Apply(replacement, opts); err == nil {
				t.Fatal("expected child write failure")
			}
			if data, _ := readOrMissing(t, rs.ContentPath("root")); data != nestedOllamaContent {
				t.Fatal("root content was not replaced")
			}
			if st, ok := f.state(t, "root"); !ok || st.Ref != "A" {
				t.Fatal("root sidecar changed before child content")
			}
			offline := f.options(t, true, fetch)
			if offline.View.Layer("root/glm-models") != "" {
				t.Error("interrupted replacement loaded offline")
			}
			rebuilt := build(a)
			if rebuilt.Steps[0].Kind != plan.Fetch {
				t.Fatal("mixed root kept")
			}
			if _, err := Pin("root", "", offline); err == nil {
				t.Error("pinned an incomplete replacement")
			}
			if err := os.Remove(obstacle); err != nil {
				t.Fatal(err)
			}
			if err := remotes.Apply(replacement, opts); err != nil {
				t.Fatal(err)
			}
			if got := build(b); len(got.Steps) != 2 || got.Steps[0].Kind != plan.Keep || got.Steps[1].Kind != plan.Keep {
				t.Fatal("retry did not complete both records")
			}
		})
	}
}

func TestLegacyRemoteTreeMigration(t *testing.T) {
	f := newPullFixture(t)
	rs := store.DefaultRemotes()
	f.write(t, f.globalPath, "remotes:\n  root:\n    url: https://example.com/ollama.yaml\n    ref: v1\n")
	f.write(t, rs.ContentPath("root"), nestedOllamaContent)
	f.write(t, rs.ContentPath("root/claude"), nestedClaudeContent)
	rootState := "url: https://example.com/ollama.yaml\nref: v1\ncommit: ollama-commit\n"
	childState := "url: https://example.com/claude.yaml\ncommit: claude-commit\n"
	f.write(t, rs.StatePath("root"), rootState)
	f.write(t, rs.StatePath("root/claude"), childState)
	calls := 0
	fetch := func(url string, exact bool) ([]byte, error) { calls++; return serveNested(t, url, exact) }
	opts := f.options(t, true, fetch)
	if opts.View.Layer("root/glm-models") == "" || opts.View.Layer("root/claude/default") == "" {
		t.Fatal("legacy tree unavailable")
	}
	if len(opts.View.Warnings) != 1 || !strings.Contains(opts.View.Warnings[0].Text, "checksum") {
		t.Error("expected one migration warning")
	}
	if _, err := Pin("root", "", opts); err == nil {
		t.Error("legacy commit accepted for pin")
	}
	if f.remotes(t, f.globalPath)["root"].Ref != "v1" {
		t.Fatal("legacy pin changed declaration")
	}
	if _, err := Diff("root", opts); err != nil {
		t.Fatal(err)
	}
	if len(RemoteStatuses(opts.View)) != 2 {
		t.Fatal("legacy child missing from offline list")
	}
	opts.DryRun = true
	if _, err := PullUpdate("root", opts); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"root": rootState, "root/claude": childState} {
		if data, _ := readOrMissing(t, rs.StatePath(name)); data != want {
			t.Fatal("dry run changed state")
		}
	}
	calls = 0
	if _, err := PullUpdate("root", f.options(t, true, fetch)); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("migration fetched %d records, want 2", calls)
	}
	opts = f.options(t, true, fetch)
	if len(opts.View.Warnings) != 0 {
		t.Fatal("warning after migration")
	}
	if _, err := PullUpdate("root", opts); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatal("second update did not keep migrated copies")
	}
	f.write(t, rs.ContentPath("root/claude"), goodRemoteContent)
	damaged := f.options(t, true, fetch)
	if damaged.View.Layer("root/claude/ollama") != "" {
		t.Fatal("mismatched child loaded")
	}
	if rows := RemoteStatuses(damaged.View); len(rows) != 2 || rows[1].Pulled {
		t.Error("listed a mismatched child as current")
	}
	if _, err := PullUpdate("root", f.options(t, true, fetch)); err != nil {
		t.Fatal(err)
	}
	if data, _ := readOrMissing(t, rs.ContentPath("root/claude")); calls != 3 || data != nestedClaudeContent {
		t.Fatal("expected only mismatched child to be fetched again")
	}
}

func TestPendingRemoteWithMatchingBytes(t *testing.T) {
	f := newPullFixture(t)
	rs := store.DefaultRemotes()
	f.write(t, f.globalPath, "remotes:\n  root:\n    url: https://example.com/ollama.yaml\n    ref: v1\n")
	fetch := func(url string, exact bool) ([]byte, error) { return []byte(goodRemoteContent), nil }
	opts := f.options(t, true, fetch)
	if _, err := PullUpdate("root", opts); err != nil {
		t.Fatal(err)
	}
	if err := config.BeginRemoteWrite(rs, "root"); err != nil {
		t.Fatal(err)
	}
	opts = f.options(t, true, fetch)
	if opts.View.Layer("root/ollama") != "" {
		t.Fatal("pending copy was used offline")
	}
	p, err := buildPlan("root", opts.Target.Remotes["root"], opts)
	if err != nil {
		t.Fatal(err)
	}
	if p.Steps[0].Kind != plan.Fetch {
		t.Fatal("kept pending copy")
	}
	if !config.RemotePending(rs, "root") {
		t.Fatal("Build cleared marker")
	}
	if err := remotes.Apply(p, remotes.Options{Store: rs}); err != nil {
		t.Fatal(err)
	}
	if config.RemotePending(rs, "root") {
		t.Fatal("retry did not remove marker")
	}
}

func TestPullTagReplacesBranch(t *testing.T) {
	for _, scenario := range []string{"pending", "consumed", "patch", "register"} {
		t.Run(scenario, func(t *testing.T) {
			f := newPullFixture(t)
			cfg := "remotes:\n  presets:\n    url: github:team/presets\n    ref: stable\n"
			if scenario == "patch" || scenario == "register" {
				cfg += "profiles:\n  presets/ollama:\n    env:\n      LOCAL: yes\n"
			}
			f.write(t, f.globalPath, cfg)
			body := goodRemoteContent
			fetch := func(string, bool) ([]byte, error) { return []byte(body), nil }
			branch := f.options(t, true, fetch)
			rs := branch.View.Store
			branch.ResolveGitHubRef = func(string, string, string) (source.RefKind, string, error) { return source.RefBranch, pinSHA, nil }
			if _, err := PullUpdate("presets", branch); err != nil {
				t.Fatal(err)
			}
			body = "# stale\n" + goodRemoteContent
			rec := f.remotes(t, f.globalPath)["presets"]
			stale, err := buildPlan("presets", rec, branch)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Pin("presets", "stable", f.options(t, true, nil)); err != nil {
				t.Fatal(err)
			}
			body = "# tag\n" + goodRemoteContent
			opts := f.options(t, true, fetch)
			apply := func(p plan.Plan) error { return remotes.Apply(p, remotes.Options{Store: rs}) }
			if scenario == "consumed" {
				fresh, err := buildPlan("presets", rec, opts)
				if err != nil {
					t.Fatal(err)
				}
				for range 2 {
					if err := apply(fresh); err != nil {
						t.Fatal(err)
					}
				}
			}
			snapshot := func() []string {
				var out []string
				for _, path := range []string{rs.ContentPath("presets"), rs.StatePath("presets"), f.globalPath} {
					v, ok := readOrMissing(t, path)
					if !ok {
						t.Fatal("missing file")
					}
					out = append(out, v)
				}
				return out
			}
			before := snapshot()
			if scenario == "patch" || scenario == "register" {
				var err error
				if scenario == "register" {
					_, err = Pull("github:team/presets@stable", "presets", opts)
				} else {
					_, err = PullUpdate("presets", opts)
				}
				carriesTakeOverStep(t, err)
				if !strings.Contains(err.Error(), "refs/heads/stable") || !strings.Contains(err.Error(), "refs/tags/stable") {
					t.Error("takeover did not identify namespaces")
				}
			} else if err := apply(stale); err == nil {
				t.Error("stale branch publication accepted")
			}
			if !slices.Equal(before, snapshot()) || config.RemotePending(rs, "presets") {
				t.Fatal("failed update changed files")
			}
			if scenario == "patch" {
				opts.Force = true
				if _, err := PullUpdate("presets", opts); err != nil {
					t.Fatal(err)
				}
				if snapshot()[0] != body {
					t.Error("force did not publish tag")
				}
			}
		})
	}
}

func TestPullLegacyAutomaticTag(t *testing.T) {
	for _, action := range []string{"update", "add"} {
		t.Run(action, func(t *testing.T) {
			f := newPullFixture(t)
			f.write(t, f.globalPath, "remotes:\n  presets:\n    url: github:team/presets\n    ref: v1.0.0\n")
			rs := store.DefaultRemotes()
			old := []byte("# branch\n" + goodRemoteContent)
			if err := config.WriteRemoteContent(rs, "presets", old); err != nil {
				t.Fatal(err)
			}
			if err := config.WriteRemoteState(rs, "presets", config.RemoteState{URL: "https://raw.githubusercontent.com/team/presets/v1.0.0/enver.yaml", Ref: "v1.0.0", RefKind: source.RefTag, SHA256: config.RemoteChecksum(old)}); err != nil {
				t.Fatal(err)
			}
			resolves, gets := 0, 0
			for range 2 {
				opts := f.options(t, true, func(url string, exact bool) ([]byte, error) {
					gets++
					if !exact || url != "https://raw.githubusercontent.com/team/presets/"+pinSHA+"/enver.yaml" {
						t.Fatal("wrong download revision")
					}
					return []byte(goodRemoteContent), nil
				})
				opts.Tags = func(string, string) ([]string, bool) { return []string{"v1.0.0"}, true }
				opts.ResolveGitHubRef = func(_, _, ref string) (source.RefKind, string, error) {
					resolves++
					if ref != "refs/tags/v1.0.0" {
						t.Fatal("did not qualify legacy tag")
					}
					return source.RefTag, pinSHA, nil
				}
				var err error
				if action == "update" {
					_, err = PullUpdate("presets", opts)
				} else {
					_, err = Pull("github:team/presets", "presets", opts)
				}
				if err != nil {
					t.Fatal(err)
				}
				st, ok := f.state(t, "presets")
				if !ok || st.Commit != pinSHA || st.SHA256 != config.RemoteChecksum([]byte(goodRemoteContent)) || gets != 1 || resolves != 1 {
					t.Fatal("legacy automatic tag was not refreshed exactly once")
				}
			}
		})
	}
}

func TestRemoteRegistrationConflict(t *testing.T) {
	for _, tc := range []string{"existing", "created during download", "ordinary"} {
		t.Run(tc, func(t *testing.T) {
			f := newPullFixture(t)
			const decl = "remotes:\n  team:\n    url: github:org/team\n    ref: HEAD\n"
			const pinned = "refs/heads/stable"
			rs := store.DefaultRemotes()
			const old = "profiles: {}\n"
			if tc == "existing" {
				step := plan.Step{Path: "team", Kind: plan.Fetch, Content: []byte(old)}
				step.Record.URL = "github:org/team"
				step.Record.Ref = "HEAD"
				if err := remotes.Apply(plan.Plan{Root: "team", Steps: []plan.Step{step}}, remotes.Options{Store: rs}); err != nil {
					t.Fatal(err)
				}
				f.write(t, f.globalPath, decl)
			}
			state, stateErr := os.ReadFile(rs.StatePath("team"))
			if tc == "existing" && stateErr != nil {
				t.Fatal(stateErr)
			}
			opts := f.options(t, true, func(string, bool) ([]byte, error) {
				if tc != "ordinary" {
					if tc == "created during download" {
						f.write(t, f.globalPath, decl)
					}
					if _, err := Pin("team", pinned, f.options(t, true, nil)); err != nil {
						t.Fatal(err)
					}
				}
				return []byte(goodRemoteContent), nil
			})
			var err error
			opts.Target, opts.TargetVersion, err = config.ReadTargetAt(opts.TargetPath, false, config.Version{})
			if err != nil {
				t.Fatal(err)
			}
			opts.Force = true
			_, err = Pull("github:org/replacement@HEAD", "team", opts)
			got := f.remotes(t, f.globalPath)["team"]
			if tc == "ordinary" {
				if err != nil || got.Ref != "HEAD" {
					t.Fatalf("registration failed: %v", err)
				}
				return
			}
			if err == nil || got.Ref != pinned {
				t.Fatal("lost concurrent pin")
			}
			if tc == "existing" {
				content, err := os.ReadFile(rs.ContentPath("team"))
				after, stateErr := os.ReadFile(rs.StatePath("team"))
				if err != nil || stateErr != nil || string(content) != old || string(state) != string(after) || config.RemotePending(rs, "team") {
					t.Fatal("published replacement before checking registration")
				}
			} else if _, err := os.Stat(rs.Root()); !os.IsNotExist(err) {
				t.Fatal("created cache before checking registration")
			}
		})
	}
}

func TestPullSavedSourceForm(t *testing.T) {
	const literal = "https://raw.githubusercontent.com/team/repo/stable/enver.yaml"
	const github = "github:team/repo"
	const root = "https://example.com/tree.yaml"
	f := newPullFixture(t)
	child := literal
	downloads := 0
	fetch := func(url string, exact bool) ([]byte, error) {
		if url == root {
			return []byte(fmt.Sprintf("remotes:\n  child: {url: '%s', ref: stable}\n", child)), nil
		}
		downloads++
		return []byte(goodRemoteContent), nil
	}
	if _, err := Pull(root, "root", f.options(t, true, fetch)); err != nil {
		t.Fatal(err)
	}
	for _, next := range []string{literal, github, github, literal, literal} {
		if next != child {
			downloads = 0
		}
		child = next
		if _, err := PullUpdate("root", f.options(t, true, fetch)); err != nil {
			t.Fatal(err)
		}
		st, ok := f.state(t, "root/child")
		wantForm, wantCommit := "https", ""
		if child == github {
			wantForm, wantCommit = "github", pinSHA
		}
		if !ok || downloads != 1 || st.SourceForm != wantForm || st.Commit != wantCommit {
			t.Fatalf("wrong saved snapshot for %s, downloads %d", child, downloads)
		}
	}
	rs := store.DefaultRemotes()
	st, _ := f.state(t, "root/child")
	st.SHA256 = ""
	if err := config.WriteRemoteState(rs, "root/child", st); err != nil {
		t.Fatal(err)
	}
	if _, _, err := config.ReadRemoteContent(rs, "root/child", config.RemoteRecord{URL: literal, Ref: "stable"}); !errors.Is(err, config.ErrRemoteChecksum) {
		t.Errorf("modern sidecar without checksum treated as legacy: %v", err)
	}
}

func TestPullSavedSourceFormTakeover(t *testing.T) {
	const literal = "https://raw.githubusercontent.com/team/repo/stable/enver.yaml"
	const github = "github:team/repo"
	for _, first := range []string{literal, github} {
		t.Run(first, func(t *testing.T) {
			f := newPullFixture(t)
			write := func(raw string) {
				f.write(t, f.globalPath, "remotes:\n  presets:\n    url: "+raw+"\n    ref: stable\nprofiles:\n  presets/ollama:\n    env:\n      LOCAL: yes\n")
			}
			write(first)
			opts := f.options(t, true, func(string, bool) ([]byte, error) { return []byte(goodRemoteContent), nil })
			if _, err := PullUpdate("presets", opts); err != nil {
				t.Fatal(err)
			}
			next := github
			if first == github {
				next = literal
			}
			write(next)
			checkForms := func(err error) {
				t.Helper()
				current, previous, ok := strings.Cut(err.Error(), " instead of ")
				before, after := "[https]", "[github]"
				if first == github {
					before, after = after, before
				}
				if !ok || !strings.Contains(current, after) || !strings.Contains(previous, before) {
					t.Error("confirmation does not distinguish saved and requested source forms")
				}
			}
			opts = f.options(t, true, func(string, bool) ([]byte, error) {
				t.Fatal("download before confirmation")
				return nil, nil
			})
			if rows := RemoteStatuses(opts.View); len(rows) != 1 || !rows[0].Stale {
				t.Error("form change not marked stale")
			}
			if _, err := PullUpdate("presets", opts); err == nil {
				t.Fatal("missing update confirmation")
			} else {
				carriesTakeOverStep(t, err)
				checkForms(err)
			}
			if _, err := Pull(next+"@stable", "presets", opts); err == nil {
				t.Fatal("missing registration confirmation")
			} else {
				carriesTakeOverStep(t, err)
				checkForms(err)
			}
		})
	}
}

func TestPullSavedSourceFormLegacyGist(t *testing.T) {
	const raw = "https://gist.githubusercontent.com/someone/abc123/raw/" + pinSHA + "/enver.yaml"
	const gist = "gist:someone/abc123"
	for _, tc := range []struct {
		name, old, target, oldCommit, form, commit string
	}{
		{"literal to pinned", raw, gist, "", "gist", pinSHA},
		{"pinned to literal", gist, raw, pinSHA, "https", ""},
		{"old pinned", gist, gist, pinSHA, "gist", pinSHA},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPullFixture(t)
			rs := store.DefaultRemotes()
			body := []byte(goodRemoteContent)
			if err := config.WriteRemoteContent(rs, "root", body); err != nil {
				t.Fatal(err)
			}
			old := config.RemoteState{URL: raw, Ref: pinSHA, Commit: tc.oldCommit, SHA256: config.RemoteChecksum(body)}
			if err := config.WriteRemoteState(rs, "root", old); err != nil {
				t.Fatal(err)
			}
			if _, _, err := config.ReadRemoteContent(rs, "root", config.RemoteRecord{URL: tc.old, Ref: pinSHA}); err != nil {
				t.Fatalf("matching offline copy: %v", err)
			}
			f.write(t, f.globalPath, "remotes:\n  root: {url: '"+tc.target+"', ref: '"+pinSHA+"'}\n")
			downloads := 0
			fetch := func(url string, exact bool) ([]byte, error) {
				downloads++
				if url != raw || exact != (tc.target == gist) {
					t.Fatal("wrong migration download policy")
				}
				return body, nil
			}
			for range 2 {
				o := f.options(t, true, fetch)
				o.GistHead = func(string) (string, string) { t.Fatal("unexpected gist lookup"); return "", "" }
				if _, err := PullUpdate("root", o); err != nil {
					t.Fatal(err)
				}
				st, ok := f.state(t, "root")
				if !ok || downloads != 1 || st.SourceForm != tc.form || st.Commit != tc.commit || st.Ref != pinSHA || st.URL != raw {
					t.Fatalf("expected one migration fetch then Keep, got %d downloads", downloads)
				}
			}
		})
	}
}

func TestPullSavedSourceFormLegacyHEAD(t *testing.T) {
	const root = "https://example.com/tree.yaml"
	const raw = "https://raw.githubusercontent.com/team/repo/HEAD/enver.yaml"
	f := newPullFixture(t)
	f.write(t, f.globalPath, "remotes:\n  root: {url: '"+root+"'}\n")
	rs := store.DefaultRemotes()
	body := []byte(goodRemoteContent)
	if err := config.WriteRemoteContent(rs, "root/b", body); err != nil {
		t.Fatal(err)
	}
	sidecar := "url: " + raw + "\nref: HEAD\nsha256: " + config.RemoteChecksum(body) + "\npulled-at: 2026-01-01T00:00:00Z\n"
	if err := rs.Write(rs.StatePath("root/b"), []byte(sidecar)); err != nil {
		t.Fatal(err)
	}
	downloads := 0
	fetch := func(url string, exact bool) ([]byte, error) {
		if url == root {
			return []byte("remotes:\n  b: {url: 'github:team/repo', ref: HEAD}\n"), nil
		}
		if url != strings.Replace(raw, "HEAD", pinSHA, 1) || !exact {
			t.Fatal("expected GitHub HEAD fetch")
		}
		downloads++
		return body, nil
	}
	for range 2 {
		if _, err := PullUpdate("root", f.options(t, true, fetch)); err != nil {
			t.Fatal(err)
		}
		st, ok := f.state(t, "root/b")
		if downloads != 1 || !ok || st.RefKind != source.RefHead || st.Commit != pinSHA {
			t.Fatal("expected one migration fetch then Keep")
		}
	}
}

type deniedHost string

func (d deniedHost) Check(host string) error {
	if host == string(d) {
		return fmt.Errorf("denied %s", host)
	}
	return nil
}

func TestPullResolutionHostPolicy(t *testing.T) {
	t.Run("resolved host", func(t *testing.T) {
		f := newPullFixture(t)
		o := f.options(t, true, func(string, bool) ([]byte, error) { t.Fatal("download after refusal"); return nil, nil })
		o.Policy = deniedHost("blocked.example")
		o.GistHead = func(string) (string, string) { return "https://blocked.example/" + pinSHA + "/enver.yaml", pinSHA }
		if _, err := Pull("gist:team/id", "root", o); err == nil || !strings.Contains(err.Error(), "blocked.example") {
			t.Fatal("missing resolved host refusal")
		}
		if _, ok := f.state(t, "root"); ok || len(f.remotes(t, f.globalPath)) != 0 {
			t.Fatal("published denied source")
		}
	})
	t.Run("pin", func(t *testing.T) {
		f := newPullFixture(t)
		f.write(t, f.globalPath, "remotes:\n  root: {url: github:team/repo, ref: HEAD}\n")
		o := f.options(t, true, nil)
		o.Policy = deniedHost("api.github.com")
		o.ResolveGitHubRef = func(string, string, string) (source.RefKind, string, error) {
			t.Fatal("pin lookup after refusal")
			return "", "", nil
		}
		if _, err := Pin("root", "main", o); err == nil || !strings.Contains(err.Error(), "api.github.com") {
			t.Fatal("missing pin refusal")
		}
		if f.remotes(t, f.globalPath)["root"].Ref != "HEAD" {
			t.Fatal("pin changed declaration")
		}
	})

	for _, src := range []string{"github:team/repo", "github:team/repo@HEAD", "gist:team/id"} {
		t.Run(src, func(t *testing.T) {
			f := newPullFixture(t)
			calls := 0
			o := f.options(t, true, func(string, bool) ([]byte, error) { calls++; return nil, errors.New("unexpected download") })
			o.Guard = &AddGuard{}
			o.Policy = deniedHost("api.github.com")
			o.Tags = func(string, string) ([]string, bool) { calls++; return nil, true }
			o.HeadCommit = func(string, string) string { calls++; return pinSHA }
			o.ResolveGitHubRef = func(string, string, string) (source.RefKind, string, error) {
				calls++
				return source.RefHead, pinSHA, nil
			}
			o.GistHead = func(string) (string, string) { calls++; return "", "" }
			if _, err := Pull(src, "root", o); err == nil || !strings.Contains(err.Error(), "api.github.com") || calls != 0 {
				t.Errorf("expected denial before API; calls=%d err=%v", calls, err)
			}
			if _, ok := f.state(t, "root"); ok || len(f.remotes(t, f.globalPath)) != 0 {
				t.Fatal("published denied source")
			}
		})
	}
}

func TestPullAutomaticTagTakeover(t *testing.T) {
	f := newPullFixture(t)
	f.write(t, f.globalPath, pinDeclaration+"    ref: v1.0.0\nprofiles:\n  presets/ollama:\n    env: {LOCAL: yes}\n")
	fetch := func(string, bool) ([]byte, error) { return []byte(goodRemoteContent), nil }
	opts := f.options(t, true, fetch)
	opts.ResolveGitHubRef = func(string, string, string) (source.RefKind, string, error) { return source.RefBranch, pinSHA, nil }
	if _, err := PullUpdate("presets", opts); err != nil {
		t.Fatal(err)
	}
	opts = f.options(t, true, fetch)
	opts.Tags = func(string, string) ([]string, bool) { return []string{"v1.0.0"}, true }
	if _, err := Pull("github:team/presets", "presets", opts); err == nil {
		t.Fatal("automatic tag bypassed branch takeover confirmation")
	} else {
		carriesTakeOverStep(t, err)
		for _, ref := range []string{"refs/heads/v1.0.0", "refs/tags/v1.0.0"} {
			if !strings.Contains(err.Error(), ref) {
				t.Error("missing namespace in takeover warning")
			}
		}
	}
	if st, _ := f.state(t, "presets"); st.RefKind != source.RefBranch {
		t.Fatal("refusal replaced branch")
	}
	opts.Force = true
	if _, err := Pull("github:team/presets", "presets", opts); err != nil {
		t.Fatal(err)
	}
	if st, _ := f.state(t, "presets"); st.RefKind != source.RefTag || st.Ref != "v1.0.0" {
		t.Fatal("force did not publish short tag")
	}
	opts = f.options(t, true, fetch)
	opts.Tags = func(string, string) ([]string, bool) { return []string{"v1.0.0"}, true }
	if _, err := Pull("github:team/presets", "presets", opts); err != nil {
		t.Fatal("same tag required confirmation")
	}
}

func TestCaseRenameTagPull(t *testing.T) {
	const url = "https://raw.githubusercontent.com/team/presets/stable/enver.yaml"
	for _, kind := range []string{"pending", "published"} {
		t.Run(kind, func(t *testing.T) {
			f := newPullFixture(t)
			f.write(t, f.globalPath, "remotes:\n  team: {url: github:team/presets, ref: stable}\n")
			rs := store.DefaultRemotes()
			meta := config.RemoteMetadata{TagSelections: source.TagSelections{TagURL: url, TagRef: "stable"}}
			if kind == "published" {
				meta = config.RemoteMetadata{RemoteState: config.RemoteState{URL: url, Ref: "stable", SourceForm: "github", RefKind: source.RefTag}}
			}
			if err := config.WriteRemoteMetadata(rs, "Team", meta); err != nil {
				t.Fatal(err)
			}
			opts := f.options(t, true, func(string, bool) ([]byte, error) {
				t.Error("downloaded replacement branch")
				return []byte(goodRemoteContent), nil
			})
			opts.ResolveGitHubRef = func(_, _, ref string) (source.RefKind, string, error) {
				if ref == "refs/tags/stable" {
					return "", "", errors.New("tag disappeared")
				}
				return source.RefBranch, pinSHA, nil
			}
			if _, err := buildPlan("team", opts.Target.Remotes["team"], opts); err == nil || !strings.Contains(err.Error(), "tag disappeared") {
				t.Error("plan lost old spelling's tag")
			}
			if _, err := PullUpdate("team", opts); err == nil || !strings.Contains(err.Error(), "tag disappeared") {
				t.Error("update lost old spelling's tag")
			}
		})
	}
}
