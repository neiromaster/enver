package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/remote/fetch"
	"github.com/neiromaster/enver/internal/remote/source"
	"github.com/neiromaster/enver/internal/store"
	"github.com/spf13/cobra"
)

// pullContent is a minimal valid remote: two profiles, one extending the other
// inside the same file.
const pullContent = `profiles:
  ollama:
    env:
      OLLAMA_HOST: http://localhost:11434
  qwen:
    extends: ollama
    env:
      MODEL: qwen2.5-coder
`

// hostContent declares a child record on a host no saved record knows, so an
// add needs the new-host confirmation.
const hostContent = `profiles:
  base:
    env:
      BASE: "1"
remotes:
  extra:
    url: https://cdn.example.net/base.yaml
`

const childContent = `profiles:
  base:
    env:
      CHILD: "1"
`

// keyContent declares a key that can change what runs, so an add needs the
// dangerous-key confirmation.
const keyContent = "profiles:\n  base:\n    env:\n      PATH: /opt/x\n"

// pullCmdFixture isolates the global config, the local .enver.yaml, and the
// remotes directory, and points globalFlags at the isolated global file.
type pullCmdFixture struct {
	globalPath string
	localPath  string
	remotesDir string
}

func (en *cli) newPullCmdFixture(t *testing.T) *pullCmdFixture {
	t.Helper()
	en.pullResolveRef = func(string, string, string) (source.RefKind, string, error) { return source.RefTag, pinSHA, nil }
	dir := chdirTemp(t)
	en.saveGlobalFlags(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	remotes := store.DefaultRemotes().Dir

	en.globalFlags = globalOptions{configPath: filepath.Join(dir, "config.yaml")}

	// Fixtures below create divergent views on purpose; keep their advisories out
	// of the test log unless a test captures the sink.
	prevOut := en.loadWarningsOut
	en.loadWarningsOut = io.Discard
	t.Cleanup(func() { en.loadWarningsOut = prevOut })

	return &pullCmdFixture{
		globalPath: en.globalFlags.configPath,
		localPath:  store.LocalPath(),
		remotesDir: remotes,
	}
}

// withPullFlags snapshots the remote flags and seams, restores them on
// cleanup, and installs an injected fetch that serves pullContent. The
// default seams fail the test when a path reaches them, so a lookup no
// command should make is caught; a test that pins by default replaces them
// after calling this.
func (en *cli) withPullFlags(t *testing.T, fetchFn func(url, ref string) ([]byte, string, error)) {
	t.Helper()
	prevAs, prevNoPrefix, prevYes, prevDryRun, prevUpdateDryRun, prevRefresh := en.remoteAs, en.remoteNoPrefix, en.remoteYes, en.remoteDryRun, en.remoteUpdateDryRun, en.remoteRefresh
	prevForce, prevList, prevRm, prevAllowPrivate := en.pullForce, en.pullList, en.pullRm, en.pullAllowPrivate
	prevFetch, prevGistHead, prevTags, prevHeadCommit := en.pullFetch, en.pullGistHead, en.pullTags, en.pullHeadCommit
	t.Cleanup(func() {
		en.remoteAs, en.remoteNoPrefix, en.remoteYes, en.remoteDryRun, en.remoteUpdateDryRun, en.remoteRefresh = prevAs, prevNoPrefix, prevYes, prevDryRun, prevUpdateDryRun, prevRefresh
		en.pullForce, en.pullList, en.pullRm, en.pullAllowPrivate = prevForce, prevList, prevRm, prevAllowPrivate
		en.pullFetch, en.pullGistHead, en.pullTags, en.pullHeadCommit = prevFetch, prevGistHead, prevTags, prevHeadCommit
	})
	en.remoteAs, en.remoteNoPrefix, en.remoteYes, en.remoteDryRun, en.remoteUpdateDryRun, en.remoteRefresh = "", false, false, false, false, false
	en.pullForce, en.pullList, en.pullRm, en.pullAllowPrivate = false, false, false, false
	if fetchFn == nil {
		fetchFn = func(string, string) ([]byte, string, error) {
			t.Error("no fetch expected on this path")
			return nil, "", errors.New("unexpected fetch")
		}
	}
	en.pullFetch = fetchFn
	en.pullGistHead = func(string) (string, string) {
		t.Error("no gist lookup expected on this path")
		return "", ""
	}
	en.pullTags = func(owner, repo string) ([]string, bool) {
		t.Error("no tag lookup expected on this path")
		return nil, false
	}
	en.pullHeadCommit = func(owner, repo string) string {
		t.Error("no commit lookup expected on this path")
		return ""
	}
}

func writePullFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	allowIfLocal(t, path)
}

// runSub invokes one subcommand's RunE directly, so inherited persistent flags
// are read from globalFlags instead of being parsed and the subcommand's own
// flags come from the fields their RunE reads.
func (en *cli) runSub(t *testing.T, cmd *cobra.Command, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	t.Cleanup(func() { cmd.SetOut(nil); cmd.SetErr(nil) })
	err := cmd.RunE(cmd, args)
	return out.String(), err
}

// runPull invokes the pull alias the way a test can: RunE directly.
func (en *cli) runPull(t *testing.T, args ...string) (string, error) {
	t.Helper()
	return en.runSub(t, en.pullCmd, args...)
}

func pullRemotes(t *testing.T, path string) map[string]config.RemoteRecord {
	t.Helper()
	cfg, err := config.LoadFile(path)
	if err != nil {
		t.Fatalf("load %s: %v", path, err)
	}
	return cfg.Remotes
}

func TestRemoteAddRegistersRemote(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	f := en.newPullCmdFixture(t)
	var fetchedURL, fetchedRef string
	en.withPullFlags(t, func(url, ref string) ([]byte, string, error) {
		fetchedURL, fetchedRef = url, ref
		return []byte(pullContent), pinSHA, nil
	})
	en.remoteAs = "llm"

	out, err := en.runSub(t, en.remoteAddCmd, "github:someone/llm-profiles@v2")
	if err != nil {
		t.Fatalf("remote add: %v", err)
	}
	// Only the fetch uses the SHA; the stored source keeps its name.
	if want := "https://raw.githubusercontent.com/someone/llm-profiles/" + pinSHA + "/enver.yaml"; fetchedURL != want {
		t.Fatalf("fetched %q, want %q", fetchedURL, want)
	}
	if fetchedRef != pinSHA {
		t.Fatalf("fetched ref %q, want resolved commit", fetchedRef)
	}
	for _, want := range []string{
		"✓ llm ← github:someone/llm-profiles @ v2 (commit " + pinSHA + ")",
		"profiles: llm/ollama, llm/qwen",
		"next: enver x ",
		" llm/ollama -- <command>",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("trust screen misses %q:\n%s", want, out)
		}
	}
	rec, ok := pullRemotes(t, f.globalPath)["llm"]
	if !ok {
		t.Fatalf("record not registered in the global config %s", f.globalPath)
	}
	if rec.URL != "github:someone/llm-profiles" || rec.Ref != "v2" {
		t.Fatalf("record = %+v, want the source spelling with its ref split out", rec)
	}
	if _, ok := pullRemotes(t, f.localPath)["llm"]; ok {
		t.Fatal("registration must default to the global layer")
	}
	if _, err := os.Stat(store.DefaultRemotes().ContentPath("llm")); err != nil {
		t.Fatalf("content not stored: %v", err)
	}
	if st, ok := config.ReadRemoteState(store.DefaultRemotes(), "llm"); !ok || st.Commit != pinSHA || !st.RevisionVerified {
		t.Fatalf("sidecar = %+v ok=%v, want the fetched commit recorded", st, ok)
	}
}

// A github source with no --as takes the repository name, and a name already
// held by a record is refused unless --as names another.
func TestRemoteAddDerivesNameFromSource(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	f := en.newPullCmdFixture(t)
	en.withPullFlags(t, func(string, string) ([]byte, string, error) {
		return []byte(pullContent), "9f2c1ab", nil
	})

	out, err := en.runSub(t, en.remoteAddCmd, "github:someone/llm-profiles@v2")
	if err != nil {
		t.Fatalf("remote add: %v", err)
	}
	if !strings.Contains(out, `✓ llm-profiles ← `) || !strings.Contains(out, "profiles: llm-profiles/ollama, llm-profiles/qwen") {
		t.Errorf("screen misses the derived name:\n%s", out)
	}
	if _, ok := pullRemotes(t, f.globalPath)["llm-profiles"]; !ok {
		t.Fatalf("record not registered under the derived name: %v", pullRemotes(t, f.globalPath))
	}

	_, err = en.runSub(t, en.remoteAddCmd, "github:someone/llm-profiles@v2")
	if err == nil || err.Error() != `remote "llm-profiles" already exists; pass --as <name> to register it under another name` {
		t.Fatalf("err = %v, want the occupied-name refusal", err)
	}
	if apperr.CodeOf(err) != apperr.Usage {
		t.Fatalf("code = %d, want usage", apperr.CodeOf(err))
	}
}

func TestRemoteAddRequiresNameForHTTPSAndFile(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	en.newPullCmdFixture(t)
	en.withPullFlags(t, nil)

	for _, tc := range []struct {
		raw  string
		want string
	}{
		{"https://example.com/llm.yaml", "a name is required for an https: source; pass --as <name>"},
		{"file:./enver.yaml", "a name is required for a file: source; pass --as <name>"},
	} {
		_, err := en.runSub(t, en.remoteAddCmd, tc.raw)
		if err == nil || err.Error() != tc.want {
			t.Fatalf("remote add %q: err = %v, want %q", tc.raw, err, tc.want)
		}
		if apperr.CodeOf(err) != apperr.Usage {
			t.Fatalf("remote add %q: code = %d, want usage", tc.raw, apperr.CodeOf(err))
		}
	}
}

func TestRemoteAddTakesOneSource(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	en.newPullCmdFixture(t)
	en.withPullFlags(t, nil)

	if _, err := en.runSub(t, en.remoteAddCmd); err == nil || err.Error() != "remote add takes one source" {
		t.Fatalf("err = %v, want the missing-source refusal", err)
	}
	en.remoteAs = "llm"
	_, err := en.runSub(t, en.remoteAddCmd)
	if err == nil || err.Error() != "--as names the record for a source" {
		t.Fatalf("err = %v, want --as to name the record for a source", err)
	}
	step, has := apperr.HintOf(err)
	if !has || step.Run == nil || step.Run.Verb != "remote add" || len(step.Run.Args) != 3 || step.Run.Args[0] != "<source>" || step.Run.Args[1] != "--as" || step.Run.Args[2] != "<name>" {
		t.Fatalf("hint = %+v (found %v), want remote add <source> --as <name>", step, has)
	}
	en.remoteAs = ""
	if _, err := en.runSub(t, en.remoteAddCmd, "a", "b"); err == nil || err.Error() != "remote add takes one source" {
		t.Fatalf("err = %v, want one source only", err)
	}
}

// Registering a github source without a ref pins the record to the highest
// tag the API lists, and a later re-fetch reads from that stored ref and
// leaves the record as it was.
func TestRemoteAddPinsGitHubSourceByDefault(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	f := en.newPullCmdFixture(t)
	var fetchedURL, fetchedRef string
	en.withPullFlags(t, func(url, ref string) ([]byte, string, error) {
		fetchedURL, fetchedRef = url, ref
		return []byte(pullContent), pinSHA, nil
	})
	// Resolve the selected tag in its own namespace, then download by SHA.
	lookups := 0
	en.pullResolveRef = func(owner, repo, ref string) (source.RefKind, string, error) {
		lookups++
		if owner != "team" || repo != "presets" || ref != "refs/tags/v1.10.0" {
			t.Error("expected an exact lookup of team/presets tag v1.10.0")
		}
		return source.RefTag, pinSHA, nil
	}
	en.pullTags = func(owner, repo string) ([]string, bool) {
		if owner != "team" || repo != "presets" {
			t.Errorf("Tags(%q, %q), want (\"team\", \"presets\")", owner, repo)
		}
		return []string{"v1.2.0", "v1.10.0"}, true
	}

	if _, err := en.runSub(t, en.remoteAddCmd, "github:team/presets"); err != nil {
		t.Fatalf("remote add: %v", err)
	}
	if want := "https://raw.githubusercontent.com/team/presets/" + pinSHA + "/enver.yaml"; lookups != 1 || fetchedURL != want || fetchedRef != pinSHA {
		t.Fatal("expected one exact tag lookup and a download at the resolved SHA")
	}
	if rec, ok := pullRemotes(t, f.globalPath)["presets"]; !ok || rec.URL != "github:team/presets" || rec.Ref != "v1.10.0" {
		t.Fatalf("record = %+v (found %v), want github:team/presets at ref v1.10.0", rec, ok)
	}
	before, err := os.ReadFile(f.globalPath)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := en.runPull(t, "presets"); err != nil {
		t.Fatalf("re-pull: %v", err)
	}
	if st, ok := config.ReadRemoteState(store.DefaultRemotes(), "presets"); !ok || st.Ref != "v1.10.0" || st.RefKind != source.RefTag || st.Commit != pinSHA || !st.RevisionVerified {
		t.Fatalf("sidecar = %+v ok=%v, want ref v1.10.0", st, ok)
	}
	after, err := os.ReadFile(f.globalPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatal("the re-pull rewrote the record")
	}
}

// A github source whose repository has no semver tag is pinned to the commit
// behind HEAD, resolved through the command's commit seam.
func TestRemoteAddPinsGitHubSourceToCommitWithoutTags(t *testing.T) {
	const sha = "0123456789abcdef0123456789abcdef01234567"
	en := newCLI()
	en.setNonInteractive(t)
	f := en.newPullCmdFixture(t)
	var fetchedURL, fetchedRef string
	en.withPullFlags(t, func(url, ref string) ([]byte, string, error) {
		fetchedURL, fetchedRef = url, ref
		return []byte(pullContent), "", nil
	})
	en.pullTags = func(owner, repo string) ([]string, bool) {
		return []string{"nightly"}, true
	}
	en.pullHeadCommit = func(owner, repo string) string {
		if owner != "team" || repo != "presets" {
			t.Errorf("HeadCommit(%q, %q), want (\"team\", \"presets\")", owner, repo)
		}
		return sha
	}

	if _, err := en.runSub(t, en.remoteAddCmd, "github:team/presets"); err != nil {
		t.Fatalf("remote add: %v", err)
	}
	if want := "https://raw.githubusercontent.com/team/presets/" + sha + "/enver.yaml"; fetchedURL != want || fetchedRef != sha {
		t.Fatalf("fetched (%q, %q), want (%q, %q)", fetchedURL, fetchedRef, want, sha)
	}
	if rec, ok := pullRemotes(t, f.globalPath)["presets"]; !ok || rec.URL != "github:team/presets" || rec.Ref != sha {
		t.Fatalf("record = %+v (found %v), want github:team/presets at ref %s", rec, ok, sha)
	}
}

func TestRemoteAddLocalWritesProjectFile(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	f := en.newPullCmdFixture(t)
	en.withPullFlags(t, func(string, string) ([]byte, string, error) {
		return []byte(pullContent), "", nil
	})
	en.remoteAs = "llm"
	en.globalFlags.local = true

	if _, err := en.runSub(t, en.remoteAddCmd, "https://example.com/llm.yaml"); err != nil {
		t.Fatalf("remote add --local: %v", err)
	}
	if _, ok := pullRemotes(t, f.localPath)["llm"]; !ok {
		t.Fatalf("record not written to %s", f.localPath)
	}
	if _, ok := pullRemotes(t, f.globalPath)["llm"]; ok {
		t.Fatal("--local must not write the global config")
	}
}

// A new host is a question: outside a terminal the add is refused with the
// host and the flag that answers without a question; with --yes it is
// accepted and the trust screen prints the host; in a terminal the question is
// asked once, and a decline writes nothing.
func TestRemoteAddNewHostGuard(t *testing.T) {
	serve := func(t *testing.T) func(string, string) ([]byte, string, error) {
		return func(url, ref string) ([]byte, string, error) {
			switch url {
			case "https://raw.githubusercontent.com/team/presets/" + pinSHA + "/enver.yaml":
				return []byte(hostContent), "1f0c9ab", nil
			case "https://cdn.example.net/base.yaml":
				return []byte(childContent), "c2", nil
			}
			t.Errorf("unexpected fetch of %s", url)
			return nil, "", nil
		}
	}

	t.Run("non-interactive refusal", func(t *testing.T) {
		en := newCLI()
		en.setNonInteractive(t)
		f := en.newPullCmdFixture(t)
		childFetched := false
		en.withPullFlags(t, func(url, ref string) ([]byte, string, error) {
			if strings.Contains(url, "cdn.example.net") {
				childFetched = true
			}
			return serve(t)(url, ref)
		})
		_, err := en.runSub(t, en.remoteAddCmd, "github:team/presets@v1.2.0")
		if err == nil || err.Error() != `remote "presets" declares a new host cdn.example.net` {
			t.Fatalf("err = %v, want the new-host refusal", err)
		}
		if apperr.CodeOf(err) != apperr.Usage {
			t.Fatalf("code = %d, want usage", apperr.CodeOf(err))
		}
		step, has := apperr.HintOf(err)
		if !has || !strings.Contains(step.Text, "--yes") {
			t.Fatalf("hint = %+v (found %v), want --yes", step, has)
		}
		if childFetched {
			t.Fatal("a refused new host must not be fetched")
		}
		if _, ok := pullRemotes(t, f.globalPath)["presets"]; ok {
			t.Fatal("a refused add must not write the record")
		}
		if _, err := os.Stat(store.DefaultRemotes().ContentPath("presets")); !os.IsNotExist(err) {
			t.Fatal("a refused add must not store content")
		}
	})

	t.Run("--yes accepts and prints the host line", func(t *testing.T) {
		en := newCLI()
		en.setNonInteractive(t)
		f := en.newPullCmdFixture(t)
		en.withPullFlags(t, serve(t))
		en.remoteYes = true
		out, err := en.runSub(t, en.remoteAddCmd, "github:team/presets@v1.2.0")
		if err != nil {
			t.Fatalf("remote add --yes: %v", err)
		}
		if !strings.Contains(out, "new hosts: cdn.example.net") {
			t.Errorf("screen misses the new host:\n%s", out)
		}
		if _, ok := pullRemotes(t, f.globalPath)["presets"]; !ok {
			t.Fatal("an accepted add must write the record")
		}
	})

	t.Run("interactive asks once", func(t *testing.T) {
		en := newCLI()
		f := en.newPullCmdFixture(t)
		en.withPullFlags(t, serve(t))
		en.interactive = func() bool { return true }
		var titles []string
		en.uiConfirm = func(title string, defaultYes bool) (bool, error) {
			titles = append(titles, title+" "+map[bool]string{true: "yes", false: "no"}[defaultYes])
			return true, nil
		}
		if _, err := en.runSub(t, en.remoteAddCmd, "github:team/presets@v1.2.0"); err != nil {
			t.Fatalf("remote add: %v", err)
		}
		if len(titles) != 1 || titles[0] != `Add remote "presets"? yes` {
			t.Fatalf("questions = %q, want one Add remote \"presets\"? defaulting yes", titles)
		}
		if _, ok := pullRemotes(t, f.globalPath)["presets"]; !ok {
			t.Fatal("an accepted add must write the record")
		}
	})

	t.Run("interactive decline writes nothing", func(t *testing.T) {
		en := newCLI()
		f := en.newPullCmdFixture(t)
		en.withPullFlags(t, serve(t))
		en.interactive = func() bool { return true }
		en.uiConfirm = func(string, bool) (bool, error) { return false, nil }
		out, err := en.runSub(t, en.remoteAddCmd, "github:team/presets@v1.2.0")
		if err != nil {
			t.Fatalf("declined add must not error: %v", err)
		}
		if !strings.Contains(out, "aborted") {
			t.Fatalf("declined add prints the abort, got %q", out)
		}
		if _, ok := pullRemotes(t, f.globalPath)["presets"]; ok {
			t.Fatal("a declined add must not write the record")
		}
	})
}

func TestRemoteAddDangerousKeyGuard(t *testing.T) {
	t.Run("non-interactive refusal", func(t *testing.T) {
		en := newCLI()
		en.setNonInteractive(t)
		f := en.newPullCmdFixture(t)
		en.withPullFlags(t, func(string, string) ([]byte, string, error) {
			return []byte(keyContent), "c1", nil
		})
		en.remoteAs = "team"
		_, err := en.runSub(t, en.remoteAddCmd, "https://example.com/k.yaml")
		if err == nil || err.Error() != `remote "team" sets keys that can change what runs: team/base/PATH` {
			t.Fatalf("err = %v, want the dangerous-key refusal", err)
		}
		if apperr.CodeOf(err) != apperr.Usage {
			t.Fatalf("code = %d, want usage", apperr.CodeOf(err))
		}
		step, has := apperr.HintOf(err)
		if !has || !strings.Contains(step.Text, "--yes") {
			t.Fatalf("hint = %+v (found %v), want --yes", step, has)
		}
		if _, ok := pullRemotes(t, f.globalPath)["team"]; ok {
			t.Fatal("a refused add must not write the record")
		}
	})

	t.Run("--yes accepts and prints the key line", func(t *testing.T) {
		en := newCLI()
		en.setNonInteractive(t)
		f := en.newPullCmdFixture(t)
		en.withPullFlags(t, func(string, string) ([]byte, string, error) {
			return []byte(keyContent), "c1", nil
		})
		en.remoteAs = "team"
		en.remoteYes = true
		out, err := en.runSub(t, en.remoteAddCmd, "https://example.com/k.yaml")
		if err != nil {
			t.Fatalf("remote add --yes: %v", err)
		}
		if !strings.Contains(out, "keys that can change what runs: team/base/PATH") {
			t.Errorf("screen misses the key line:\n%s", out)
		}
		if _, ok := pullRemotes(t, f.globalPath)["team"]; !ok {
			t.Fatal("an accepted add must write the record")
		}
	})

	t.Run("one question covers host and key", func(t *testing.T) {
		en := newCLI()
		f := en.newPullCmdFixture(t)
		content := "profiles:\n  a:\n    env:\n      PATH: /opt/x\nremotes:\n  child:\n    url: https://cdn.example.net/child.yaml\n"
		en.withPullFlags(t, func(url, _ string) ([]byte, string, error) {
			switch url {
			case "https://example.com/top.yaml":
				return []byte(content), "c1", nil
			case "https://cdn.example.net/child.yaml":
				return []byte(childContent), "c2", nil
			}
			t.Errorf("unexpected fetch of %s", url)
			return nil, "", nil
		})
		en.interactive = func() bool { return true }
		en.remoteAs = "top"
		var asked int
		en.uiConfirm = func(string, bool) (bool, error) {
			asked++
			return true, nil
		}
		if _, err := en.runSub(t, en.remoteAddCmd, "https://example.com/top.yaml"); err != nil {
			t.Fatalf("remote add: %v", err)
		}
		if asked != 1 {
			t.Fatalf("questions = %d, want one for host and key together", asked)
		}
		if _, ok := pullRemotes(t, f.globalPath)["top"]; !ok {
			t.Fatal("an accepted add must write the record")
		}
	})
}

// --dry-run prints the plan and asks nothing, not even in a terminal, and
// touches neither the config nor the store.
func TestRemoteAddDryRunWritesNothing(t *testing.T) {
	en := newCLI()
	f := en.newPullCmdFixture(t)
	en.withPullFlags(t, func(url, _ string) ([]byte, string, error) {
		switch url {
		case "https://raw.githubusercontent.com/team/presets/" + pinSHA + "/enver.yaml":
			return []byte(hostContent + "  extra2:\n    url: https://cdn.example.net/x.yaml\n"), "1f0c9ab", nil
		case "https://cdn.example.net/base.yaml", "https://cdn.example.net/x.yaml":
			return []byte(childContent), "c2", nil
		}
		t.Errorf("unexpected fetch of %s", url)
		return nil, "", nil
	})
	en.interactive = func() bool { return true }
	en.uiConfirm = func(string, bool) (bool, error) {
		t.Error("--dry-run must not ask")
		return true, nil
	}
	en.remoteAs = "presets"
	en.remoteDryRun = true

	out, err := en.runSub(t, en.remoteAddCmd, "github:team/presets@v1.2.0")
	if err != nil {
		t.Fatalf("remote add --dry-run: %v", err)
	}
	for _, want := range []string{
		`plan for remote "presets":`,
		"  fetch presets ← github:team/presets @ v1.2.0 (commit 1f0c9ab)",
		"    profiles: presets/base",
		`  fetch presets/extra ← https://cdn.example.net/base.yaml (commit c2)`,
		"  new hosts: cdn.example.net",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("plan misses %q:\n%s", want, out)
		}
	}
	if _, ok := pullRemotes(t, f.globalPath)["presets"]; ok {
		t.Fatal("dry run must not write the record")
	}
	if _, err := os.Stat(store.DefaultRemotes().ContentPath("presets")); !os.IsNotExist(err) {
		t.Fatal("dry run must not store content")
	}
	if _, err := os.Stat(store.DefaultRemotes().StatePath("presets")); !os.IsNotExist(err) {
		t.Fatal("dry run must not write the sidecar")
	}
}

func TestRemoteListShowsFreshnessWithoutNetwork(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	f := en.newPullCmdFixture(t)
	pulledAt := time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)
	prevNow := en.pullListNow
	t.Cleanup(func() { en.pullListNow = prevNow })
	en.pullListNow = func() time.Time { return pulledAt.Add(3 * time.Hour) }

	writePullFile(t, f.globalPath, "remotes:\n  team:\n    url: https://example.com/team.yaml\n  llm:\n    url: github:someone/llm-profiles\n")
	// Only a full commit verified against the download is shown in the listing.
	if err := config.WriteRemoteState(store.DefaultRemotes(), "llm", config.RemoteState{
		URL:              "https://raw.githubusercontent.com/someone/llm-profiles/HEAD/enver.yaml",
		Ref:              "HEAD",
		Commit:           pinSHA,
		RefKind:          source.RefHead,
		RevisionVerified: true,
		PulledAt:         pulledAt,
	}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(f.globalPath)
	if err != nil {
		t.Fatal(err)
	}
	en.withPullFlags(t, nil) // a listing must not fetch or look anything up

	out, err := en.runSub(t, en.remoteListCmd)
	if err != nil {
		t.Fatalf("remote list: %v", err)
	}
	for _, want := range []string{
		"# remotes: 2",
		"llm  github:someone/llm-profiles",
		"unpinned",
		"last pulled commit " + pinSHA,
		"pulled 2026-11-15 09:00 UTC (3h ago)",
		"team  https://example.com/team.yaml",
		"never pulled",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("listing misses %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "update available") {
		t.Errorf("a plain listing must not claim an update:\n%s", out)
	}
	if strings.ContainsRune(out, '\x1b') {
		t.Errorf("a redirected listing carries ANSI escapes: %q", out)
	}
	if after, err := os.ReadFile(f.globalPath); err != nil || !bytes.Equal(after, before) {
		t.Fatalf("a listing must not rewrite the config: %v", err)
	}
	if _, err := os.Stat(store.DefaultRemotes().ContentPath("team")); !os.IsNotExist(err) {
		t.Fatalf("a listing must not fetch: team content = %v", err)
	}
}

func TestRemoteListEmpty(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	en.newPullCmdFixture(t)
	en.withPullFlags(t, nil)

	out, err := en.runSub(t, en.remoteListCmd)
	if err != nil {
		t.Fatalf("remote list: %v", err)
	}
	if !strings.Contains(out, "no remotes registered") || !strings.Contains(out, "enver remote add ") || !strings.Contains(out, " <source>") {
		t.Fatalf("empty listing misses the hint:\n%s", out)
	}
}

func TestRemoteListRejectsArgsAndLayerFlags(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	en.newPullCmdFixture(t)
	en.withPullFlags(t, nil)

	if _, err := en.runSub(t, en.remoteListCmd, "llm"); err == nil || err.Error() != "remote list takes no arguments" {
		t.Fatalf("err = %v, want remote list to take no arguments", err)
	}
	en.globalFlags.global = true
	if _, err := en.runSub(t, en.remoteListCmd); err == nil || err.Error() != "remote list reads the merged view; -g/--local select the layer a registration writes" {
		t.Fatalf("err = %v, want remote list to refuse -g", err)
	}
	en.globalFlags.global = false
	en.globalFlags.local = true
	if _, err := en.runSub(t, en.remoteListCmd); err == nil || err.Error() != "remote list reads the merged view; -g/--local select the layer a registration writes" {
		t.Fatalf("err = %v, want remote list to refuse --local", err)
	}
	for _, flag := range []string{"as", "no-prefix", "rm", "force", "dry-run"} {
		if en.remoteListCmd.Flags().Lookup(flag) != nil {
			t.Errorf("remote list declares registration flag --%s", flag)
		}
	}
}

// --refresh compares each record with its source and marks what has something
// newer; without it no lookup is made.
func TestRemoteListRefresh(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	f := en.newPullCmdFixture(t)
	writePullFile(t, f.globalPath, "remotes:\n  presets:\n    url: github:team/presets\n    ref: v1.2.0\n  llm:\n    url: github:someone/llm-profiles\n  fresh:\n    url: github:team/fresh\n    ref: v1.11.0\n")
	const llmSHA = "9f2c1ab000000000000000000000000000000001"
	const freshSHA = "c200000000000000000000000000000000000002"
	const tipSHA = "abc1230000000000000000000000000000000000"
	for name, st := range map[string]config.RemoteState{
		"presets": {URL: "https://raw.githubusercontent.com/team/presets/v1.2.0/enver.yaml", Ref: "v1.2.0", Commit: pinSHA, RefKind: source.RefTag},
		"llm":     {URL: "https://raw.githubusercontent.com/someone/llm-profiles/HEAD/enver.yaml", Ref: "HEAD", Commit: llmSHA, RefKind: source.RefHead},
		"fresh":   {URL: "https://raw.githubusercontent.com/team/fresh/v1.11.0/enver.yaml", Ref: "v1.11.0", Commit: freshSHA, RefKind: source.RefTag},
	} {
		st.RevisionVerified = true
		if err := config.WriteRemoteState(store.DefaultRemotes(), name, st); err != nil {
			t.Fatal(err)
		}
	}
	en.withPullFlags(t, nil)
	en.pullTags = func(owner, repo string) ([]string, bool) {
		switch repo {
		case "presets":
			return []string{"v1.2.0", "v1.3.0"}, true
		case "fresh":
			return []string{"v1.11.0"}, true
		}
		return nil, false
	}
	en.pullHeadCommit = func(owner, repo string) string {
		if repo == "llm-profiles" {
			return tipSHA
		}
		return ""
	}

	plain, err := en.runSub(t, en.remoteListCmd)
	if err != nil {
		t.Fatalf("remote list: %v", err)
	}
	if strings.Contains(plain, "update available") {
		t.Errorf("a plain listing must not show updates:\n%s", plain)
	}

	en.remoteRefresh = true
	out, err := en.runSub(t, en.remoteListCmd)
	if err != nil {
		t.Fatalf("remote list --refresh: %v", err)
	}
	for _, want := range []string{
		"presets  github:team/presets at ref v1.2.0  # tag v1.2.0 · update available (v1.3.0) · commit " + pinSHA,
		"llm  github:someone/llm-profiles  # unpinned · update available (" + tipSHA + ") · last pulled commit " + llmSHA,
		"fresh  github:team/fresh at ref v1.11.0  # tag v1.11.0 · commit " + freshSHA,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("refreshed listing misses %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "fresh  github:team/fresh at ref v1.11.0  # tag v1.11.0 · update available") {
		t.Errorf("an up-to-date record must not show an update:\n%s", out)
	}
}

func TestRemoteUpdateByNameAndAll(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	f := en.newPullCmdFixture(t)
	writePullFile(t, f.globalPath, "remotes:\n  one:\n    url: https://example.com/one.yaml\n  two:\n    url: https://example.com/two.yaml\n")
	en.withPullFlags(t, func(url, ref string) ([]byte, string, error) {
		if url != "https://example.com/one.yaml" && url != "https://example.com/two.yaml" {
			t.Errorf("unexpected fetch of %s", url)
		}
		return []byte(pullContent), "", nil
	})

	out, err := en.runSub(t, en.remoteUpdateCmd, "one")
	if err != nil {
		t.Fatalf("remote update one: %v", err)
	}
	if !strings.Contains(out, `✓ remote "one" ←`) {
		t.Errorf("update summary misses the updated record:\n%s", out)
	}
	if _, ok := config.ReadRemoteState(store.DefaultRemotes(), "one"); !ok {
		t.Fatal("one was not updated")
	}
	if _, ok := config.ReadRemoteState(store.DefaultRemotes(), "two"); ok {
		t.Fatal("naming one record must not update another")
	}

	out, err = en.runSub(t, en.remoteUpdateCmd)
	if err != nil {
		t.Fatalf("remote update: %v", err)
	}
	for _, want := range []string{`✓ remote "one" ←`, `✓ remote "two" ←`} {
		if !strings.Contains(out, want) {
			t.Errorf("summary misses %q:\n%s", want, out)
		}
	}
	if rec := pullRemotes(t, f.globalPath)["one"]; rec.URL != "https://example.com/one.yaml" {
		t.Fatalf("record = %+v, want an unchanged record", rec)
	}

	if _, err := en.runSub(t, en.remoteUpdateCmd, "nope"); err == nil || err.Error() != `remote "nope" is not registered` {
		t.Fatalf("err = %v, want an unregistered name to be refused", err)
	}
	if _, err := en.runSub(t, en.remoteUpdateCmd, "not a name"); err == nil || err.Error() != `"not a name" is not a registered remote name` {
		t.Fatalf("err = %v, want an invalid name to be refused", err)
	}
}

// TestRemoteUpdatePartialFailureKeepsSummary pins that an update where one
// record fails still prints what happened to every record: the run fails, and
// the log shows both the record that was refreshed and the one that was not.
func TestRemoteUpdatePartialFailureKeepsSummary(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	f := en.newPullCmdFixture(t)
	writePullFile(t, f.globalPath, "remotes:\n  a:\n    url: https://example.invalid/a.yaml\n  b:\n    url: https://example.invalid/b.yaml\n")
	en.withPullFlags(t, func(url, ref string) ([]byte, string, error) {
		if strings.HasSuffix(url, "/b.yaml") {
			return nil, "", errors.New("boom")
		}
		return []byte(pullContent), "", nil
	})

	out, err := en.runSub(t, en.remoteUpdateCmd)
	if err == nil {
		t.Fatal("want the failing record to fail the run")
	}
	for _, want := range []string{`✓ remote "a" ←`, "\n✗ ", "boom"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

// --dry-run shows the plan the update would apply and writes nothing.
func TestRemoteUpdateDryRunWritesNothing(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	f := en.newPullCmdFixture(t)
	writePullFile(t, f.globalPath, "remotes:\n  llm:\n    url: https://example.com/llm.yaml\n")
	if err := config.WriteRemoteContent(store.DefaultRemotes(), "llm", []byte(pullContent)); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteRemoteState(store.DefaultRemotes(), "llm", config.RemoteState{URL: "https://example.com/llm.yaml", Commit: "c0"}); err != nil {
		t.Fatal(err)
	}
	en.withPullFlags(t, func(string, string) ([]byte, string, error) {
		return []byte("profiles:\n  other:\n    env:\n      K: v\n"), "c1", nil
	})
	en.remoteUpdateDryRun = true

	out, err := en.runSub(t, en.remoteUpdateCmd, "llm")
	if err != nil {
		t.Fatalf("remote update --dry-run: %v", err)
	}
	if !strings.Contains(out, `plan for remote "llm":`) || !strings.Contains(out, "fetch llm ← https://example.com/llm.yaml (commit c1)") {
		t.Fatalf("plan = %q", out)
	}
	if st, _ := config.ReadRemoteState(store.DefaultRemotes(), "llm"); st.Commit != "c0" {
		t.Fatalf("state = %+v, want the old sidecar untouched", st)
	}

	// The pull alias shares the dry-run switch, and without a name the plan
	// covers every record and still writes nothing.
	en.remoteUpdateDryRun = true
	out, err = en.runPull(t, "llm")
	if err != nil || !strings.Contains(out, `plan for remote "llm":`) {
		t.Fatalf("pull --dry-run = %q, %v", out, err)
	}
	out, err = en.runSub(t, en.remoteUpdateCmd)
	if err != nil {
		t.Fatalf("remote update --dry-run: %v", err)
	}
	if !strings.Contains(out, `plan for remote "llm":`) || !strings.Contains(out, "fetch llm ← https://example.com/llm.yaml (commit c1)") {
		t.Fatalf("plan without a name = %q", out)
	}
	if st, _ := config.ReadRemoteState(store.DefaultRemotes(), "llm"); st.Commit != "c0" {
		t.Fatalf("state = %+v, want the old sidecar untouched", st)
	}
}

// An argument-less update with nothing registered explains how to register a
// remote instead of reporting an aborted run.
func TestRemoteUpdateEmptyShowsRegistrationHint(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	en.newPullCmdFixture(t)
	en.withPullFlags(t, nil)

	out, err := en.runSub(t, en.remoteUpdateCmd)
	if err != nil {
		t.Fatalf("remote update: %v", err)
	}
	if !strings.Contains(out, "no remotes registered") || !strings.Contains(out, "register one with enver remote add ") || !strings.Contains(out, " <source>") {
		t.Fatalf("empty update misses the hint:\n%s", out)
	}
}

// remote diff shows the plan for a registered record and writes nothing.
func TestRemoteDiff(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	f := en.newPullCmdFixture(t)
	writePullFile(t, f.globalPath, "remotes:\n  llm:\n    url: https://example.com/llm.yaml\n")
	if err := config.WriteRemoteContent(store.DefaultRemotes(), "llm", []byte("profiles:\n  stale:\n    env:\n      OLD: gone\n")); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteRemoteContent(store.DefaultRemotes(), "llm/stale", []byte("profiles:\n  old:\n    env:\n      OLD: gone\n")); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteRemoteState(store.DefaultRemotes(), "llm", config.RemoteState{URL: "https://example.com/llm.yaml", Commit: "c0"}); err != nil {
		t.Fatal(err)
	}
	en.withPullFlags(t, func(url, _ string) ([]byte, string, error) {
		if url != "https://example.com/llm.yaml" {
			t.Errorf("unexpected fetch of %s", url)
		}
		return []byte(pullContent), "c1", nil
	})

	out, err := en.runSub(t, en.remoteDiffCmd, "llm")
	if err != nil {
		t.Fatalf("remote diff: %v", err)
	}
	for _, want := range []string{
		`plan for remote "llm":`,
		"  fetch llm ← https://example.com/llm.yaml (commit c1)",
		"    profiles: llm/ollama, llm/qwen",
		"  sweep llm/stale",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("plan misses %q:\n%s", want, out)
		}
	}
	if content, err := os.ReadFile(store.DefaultRemotes().ContentPath("llm")); err != nil || !strings.Contains(string(content), "stale") {
		t.Fatal("diff must not replace stored content")
	}
	if st, ok := config.ReadRemoteState(store.DefaultRemotes(), "llm"); !ok || st.Commit != "c0" {
		t.Fatalf("state = %+v ok=%v, want the old sidecar untouched", st, ok)
	}
	if _, err := en.runSub(t, en.remoteDiffCmd, "nope"); err == nil || !strings.Contains(err.Error(), `remote "nope" is not registered`) {
		t.Fatalf("err = %v, want the not-registered refusal", err)
	}
	if _, err := en.runSub(t, en.remoteDiffCmd); err == nil || err.Error() != "remote diff takes one remote name" {
		t.Fatalf("err = %v, want one name required", err)
	}
	if _, err := en.runSub(t, en.remoteDiffCmd, "a", "b"); err == nil || err.Error() != "remote diff takes one remote name" {
		t.Fatalf("err = %v, want one name only", err)
	}
}

func TestRemoteRmRemovesClosestOrExplicitLayer(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	both := func(t *testing.T) *pullCmdFixture {
		f := en.newPullCmdFixture(t)
		writePullFile(t, f.globalPath, "remotes:\n  llm:\n    url: https://example.com/global.yaml\n")
		writePullFile(t, f.localPath, "remotes:\n  llm:\n    url: https://example.com/local.yaml\n")
		if err := config.WriteRemoteContent(store.DefaultRemotes(), "llm", []byte(pullContent)); err != nil {
			t.Fatal(err)
		}
		return f
	}

	t.Run("closest declaration without a layer flag", func(t *testing.T) {
		f := both(t)
		en.withPullFlags(t, nil)

		out, err := en.runSub(t, en.remoteRmCmd, "llm")
		if err != nil {
			t.Fatalf("remote rm: %v", err)
		}
		if _, ok := pullRemotes(t, f.localPath)["llm"]; ok {
			t.Fatal("the effective (local) declaration must be removed")
		}
		if _, ok := pullRemotes(t, f.globalPath)["llm"]; !ok {
			t.Fatal("the global declaration must survive")
		}
		if _, err := os.Stat(store.DefaultRemotes().ContentPath("llm")); err != nil {
			t.Fatalf("content must survive a surviving declaration: %v", err)
		}
		for _, want := range []string{`remote "llm"`, "global", "https://example.com/global.yaml", hint(en.wsOf(nil), "pull", "llm")} {
			if !strings.Contains(out, want) {
				t.Errorf("summary misses %q:\n%s", want, out)
			}
		}
	})

	t.Run("explicit global layer", func(t *testing.T) {
		f := both(t)
		en.withPullFlags(t, nil)
		en.globalFlags.global = true

		out, err := en.runSub(t, en.remoteRmCmd, "llm")
		if err != nil {
			t.Fatalf("remote rm -g: %v", err)
		}
		if _, ok := pullRemotes(t, f.globalPath)["llm"]; ok {
			t.Fatal("the pinned global declaration must be removed")
		}
		if _, ok := pullRemotes(t, f.localPath)["llm"]; !ok {
			t.Fatal("an explicit layer must leave the other layer alone")
		}
		if _, err := os.Stat(store.DefaultRemotes().ContentPath("llm")); err != nil {
			t.Fatalf("content must survive the remaining local declaration: %v", err)
		}
		if !strings.Contains(out, "local") {
			t.Errorf("summary should name the surviving layer:\n%s", out)
		}
		en.globalFlags.global = false
	})

	t.Run("explicit local layer", func(t *testing.T) {
		f := both(t)
		en.withPullFlags(t, nil)
		en.globalFlags.local = true

		if _, err := en.runSub(t, en.remoteRmCmd, "llm"); err != nil {
			t.Fatalf("remote rm --local: %v", err)
		}
		if _, ok := pullRemotes(t, f.localPath)["llm"]; ok {
			t.Fatal("the pinned local declaration must be removed")
		}
		if _, ok := pullRemotes(t, f.globalPath)["llm"]; !ok {
			t.Fatal("an explicit layer must leave the other layer alone")
		}
		en.globalFlags.local = false
	})

	t.Run("last declaration deletes content", func(t *testing.T) {
		f := en.newPullCmdFixture(t)
		writePullFile(t, f.globalPath, "remotes:\n  llm:\n    url: https://example.com/global.yaml\n")
		writePullFile(t, f.localPath, "profiles:\n  llm/ollama:\n    env:\n      OLLAMA_API_KEY: sk-live\n")
		if err := config.WriteRemoteContent(store.DefaultRemotes(), "llm", []byte(pullContent)); err != nil {
			t.Fatal(err)
		}
		if err := config.WriteRemoteState(store.DefaultRemotes(), "llm", config.RemoteState{URL: "https://example.com/global.yaml"}); err != nil {
			t.Fatal(err)
		}
		en.withPullFlags(t, nil)

		out, err := en.runSub(t, en.remoteRmCmd, "llm")
		if err != nil {
			t.Fatalf("remote rm: %v", err)
		}
		if _, err := os.Stat(store.DefaultRemotes().ContentPath("llm")); !os.IsNotExist(err) {
			t.Fatalf("content must be deleted with the last declaration: %v", err)
		}
		if _, err := os.Stat(store.DefaultRemotes().StatePath("llm")); !os.IsNotExist(err) {
			t.Fatalf("sidecar must be deleted with the content: %v", err)
		}
		for _, want := range []string{"llm/ollama", "no longer inherits"} {
			if !strings.Contains(out, want) {
				t.Errorf("summary misses the orphaned patch note %q:\n%s", want, out)
			}
		}
	})
}

func TestRemoteRmTakesOneNameAndRefusesConflictingLayers(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	f := en.newPullCmdFixture(t)
	writePullFile(t, f.globalPath, "remotes:\n  llm:\n    url: https://example.com/global.yaml\n")
	writePullFile(t, f.localPath, "remotes:\n  llm:\n    url: https://example.com/local.yaml\n")
	en.withPullFlags(t, nil)

	if _, err := en.runSub(t, en.remoteRmCmd); err == nil || err.Error() != "remote rm takes one remote name" {
		t.Fatalf("err = %v, want a remote name required", err)
	}
	en.globalFlags.global, en.globalFlags.local = true, true
	if err := en.applyGlobalFlags(); err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
		t.Fatalf("err = %v, want -g with --local rejected like any other command", err)
	}
	en.globalFlags.global, en.globalFlags.local = false, false
	for _, flag := range []string{"as", "no-prefix", "rm", "force", "dry-run", "allow-private"} {
		if en.remoteRmCmd.Flags().Lookup(flag) != nil {
			t.Errorf("remote rm declares flag --%s", flag)
		}
	}
	for _, path := range []string{f.globalPath, f.localPath} {
		if _, ok := pullRemotes(t, path)["llm"]; !ok {
			t.Fatalf("a rejected removal must not remove the declaration in %s", path)
		}
	}
}

// A removal must see every declaration, --no-local included: deleting the
// content a project file still declares would blank its profiles.
func TestRemoteRmNoLocalSeesTheProjectFile(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	f := en.newPullCmdFixture(t)
	writePullFile(t, f.globalPath, "remotes:\n  llm:\n    url: https://example.com/global.yaml\n")
	writePullFile(t, f.localPath, "remotes:\n  llm:\n    url: https://example.com/local.yaml\n")
	if err := config.WriteRemoteContent(store.DefaultRemotes(), "llm", []byte(pullContent)); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteRemoteState(store.DefaultRemotes(), "llm", config.RemoteState{URL: "https://example.com/local.yaml"}); err != nil {
		t.Fatal(err)
	}
	en.withPullFlags(t, nil)
	en.globalFlags.noLocal = true
	en.globalFlags.global = true

	out, err := en.runSub(t, en.remoteRmCmd, "llm")
	if err != nil {
		t.Fatalf("remote rm --no-local -g: %v", err)
	}
	if _, ok := pullRemotes(t, f.globalPath)["llm"]; ok {
		t.Fatal("the pinned global declaration must be removed")
	}
	if _, ok := pullRemotes(t, f.localPath)["llm"]; !ok {
		t.Fatal("the local declaration must survive --no-local")
	}
	if _, err := os.Stat(store.DefaultRemotes().ContentPath("llm")); err != nil {
		t.Fatalf("content must survive the surviving local declaration: %v", err)
	}
	if _, err := os.Stat(store.DefaultRemotes().StatePath("llm")); err != nil {
		t.Fatalf("sidecar must survive the surviving local declaration: %v", err)
	}
	if !strings.Contains(out, "local") {
		t.Errorf("summary should name the surviving layer:\n%s", out)
	}
}

// --no-local means the global scope: the removal targets the global declaration,
// while the project file stays visible for the content decision.
func TestRemoteRmNoLocalTargetsGlobal(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	f := en.newPullCmdFixture(t)
	writePullFile(t, f.globalPath, "remotes:\n  llm:\n    url: https://example.com/global.yaml\n")
	writePullFile(t, f.localPath, "remotes:\n  llm:\n    url: https://example.com/local.yaml\n")
	if err := config.WriteRemoteContent(store.DefaultRemotes(), "llm", []byte(pullContent)); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteRemoteState(store.DefaultRemotes(), "llm", config.RemoteState{URL: "https://example.com/local.yaml"}); err != nil {
		t.Fatal(err)
	}
	en.withPullFlags(t, nil)
	en.globalFlags.noLocal = true

	out, err := en.runSub(t, en.remoteRmCmd, "llm")
	if err != nil {
		t.Fatalf("remote rm --no-local: %v", err)
	}
	if _, ok := pullRemotes(t, f.globalPath)["llm"]; ok {
		t.Fatal("--no-local targets the global declaration")
	}
	if _, ok := pullRemotes(t, f.localPath)["llm"]; !ok {
		t.Fatal("the project file's declaration is out of view and must survive")
	}
	if _, err := os.Stat(store.DefaultRemotes().ContentPath("llm")); err != nil {
		t.Fatalf("content must survive a declaration the hidden layer still needs: %v", err)
	}
	if _, err := os.Stat(store.DefaultRemotes().StatePath("llm")); err != nil {
		t.Fatalf("sidecar must survive a declaration the hidden layer still needs: %v", err)
	}
	if !strings.Contains(out, "still declared in the local") {
		t.Errorf("summary should name the surviving local declaration:\n%s", out)
	}
}

func TestRemotePinToSidecarCommit(t *testing.T) {
	const sha = "1f0c9ab000000000000000000000000000000001"
	en := newCLI()
	en.setNonInteractive(t)
	f := en.newPullCmdFixture(t)
	writePullFile(t, f.globalPath, "remotes:\n  presets:\n    url: github:team/presets\n    ref: HEAD\n")
	if err := config.WriteRemoteContent(store.DefaultRemotes(), "presets", []byte(pullContent)); err != nil {
		t.Fatal(err)
	}
	pulledAt := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	if err := config.WriteRemoteState(store.DefaultRemotes(), "presets", config.RemoteState{
		URL: "https://raw.githubusercontent.com/team/presets/HEAD/enver.yaml",
		Ref: "HEAD",
		// A checksum alone cannot prove which HEAD revision supplied the bytes.
		Commit:           sha,
		RevisionVerified: true,
		RefKind:          source.RefHead,
		SHA256:           config.RemoteChecksum([]byte(pullContent)),
		PulledAt:         pulledAt,
	}); err != nil {
		t.Fatal(err)
	}
	en.withPullFlags(t, nil)

	out, err := en.runSub(t, en.remotePinCmd, "presets")
	if err != nil {
		t.Fatalf("remote pin: %v", err)
	}
	if want := `✓ pinned remote "presets" to ` + sha; !strings.Contains(out, want) {
		t.Errorf("summary = %q, want %q", out, want)
	}
	if rec := pullRemotes(t, f.globalPath)["presets"]; rec.Ref != sha || rec.URL != "github:team/presets" {
		t.Fatalf("record = %+v, want ref %s", rec, sha)
	}
	st, ok := config.ReadRemoteState(store.DefaultRemotes(), "presets")
	if !ok || !st.RevisionVerified || st.Commit != sha || st.Ref != sha || st.URL != "https://raw.githubusercontent.com/team/presets/"+sha+"/enver.yaml" || !st.PulledAt.Equal(pulledAt) {
		t.Fatalf("state = %+v ok=%v, want the pinned source with the old commit and time", st, ok)
	}

	// The next update finds the pinned commit and fetches nothing.
	out, err = en.runSub(t, en.remoteUpdateCmd, "presets")
	if err != nil {
		t.Fatalf("remote update after pin: %v", err)
	}
	if !strings.Contains(out, `✓ remote "presets" ←`) {
		t.Fatalf("update after pin = %q, want an unchanged keep", out)
	}
}

func TestRemotePinToRefAndErrors(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	f := en.newPullCmdFixture(t)
	writePullFile(t, f.globalPath, "remotes:\n  presets:\n    url: github:team/presets\n    ref: v1.2.0\n  llm:\n    url: https://example.com/llm.yaml\n")
	oldState := config.RemoteState{
		URL:              "https://raw.githubusercontent.com/team/presets/v1.2.0/enver.yaml",
		Ref:              "v1.2.0",
		Commit:           "c000000000000000000000000000000000000000",
		RevisionVerified: true,
		RefKind:          source.RefTag,
		SHA256:           config.RemoteChecksum([]byte(pullContent)),
		PulledAt:         time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
	}
	if err := config.WriteRemoteContent(store.DefaultRemotes(), "presets", []byte(pullContent)); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteRemoteState(store.DefaultRemotes(), "presets", oldState); err != nil {
		t.Fatal(err)
	}
	en.withPullFlags(t, nil)

	out, err := en.runSub(t, en.remotePinCmd, "presets", "v1.3.0")
	if err != nil {
		t.Fatalf("remote pin ref: %v", err)
	}
	if !strings.Contains(out, `✓ pinned remote "presets" to v1.3.0`) {
		t.Errorf("summary = %q", out)
	}
	if rec := pullRemotes(t, f.globalPath)["presets"]; rec.Ref != "v1.3.0" {
		t.Fatalf("record = %+v, want ref v1.3.0", rec)
	}
	if st, _ := config.ReadRemoteState(store.DefaultRemotes(), "presets"); st != oldState {
		t.Fatalf("state = %+v, want the sidecar untouched until the next update", st)
	}

	en.pullFetch = func(url, ref string) ([]byte, string, error) {
		// The declaration keeps its ref but the fetch must use its exact commit.
		if want := "https://raw.githubusercontent.com/team/presets/" + pinSHA + "/enver.yaml"; url != want || ref != pinSHA {
			t.Errorf("fetched (%q, %q), want (%q, %q)", url, ref, want, pinSHA)
		}
		return []byte(pullContent), pinSHA, nil
	}
	if _, err := en.runSub(t, en.remoteUpdateCmd, "presets"); err != nil {
		t.Fatalf("remote update after pin: %v", err)
	}
	if st, _ := config.ReadRemoteState(store.DefaultRemotes(), "presets"); st.Ref != "v1.3.0" || st.Commit != pinSHA || !st.RevisionVerified {
		t.Fatalf("state = %+v, want the update recorded at v1.3.0", st)
	}

	if _, err := en.runSub(t, en.remotePinCmd, "llm"); err == nil || err.Error() != `remote "llm" has no downloaded commit to pin` {
		t.Fatalf("err = %v, want the missing-commit refusal", err)
	} else {
		step, has := apperr.HintOf(err)
		if !has || step.Run == nil || step.Run.Verb != "remote pin" || strings.Join(step.Run.Args, " ") != "llm <ref>" {
			t.Fatalf("hint = %+v (found %v), want remote pin llm <ref>", step, has)
		}
		if apperr.CodeOf(err) != apperr.Config {
			t.Fatalf("code = %d, want config", apperr.CodeOf(err))
		}
	}
	// GitHub refs may contain slashes, but not empty segments.
	if _, err := en.runSub(t, en.remotePinCmd, "presets", "a//b"); err == nil || apperr.CodeOf(err) != apperr.Usage {
		t.Fatalf("err = %v, want an invalid ref to be usage", err)
	}
	if _, err := en.runSub(t, en.remotePinCmd, "ollama/claude", "v1"); err == nil || !strings.Contains(err.Error(), "not a top-level record") {
		t.Fatalf("err = %v, want the top-level refusal", err)
	} else {
		step, has := apperr.HintOf(err)
		if !has || step.Run == nil || step.Run.Verb != "remote pin" || strings.Join(step.Run.Args, " ") != "ollama" {
			t.Fatalf("hint = %+v (found %v), want remote pin ollama", step, has)
		}
	}
	if _, err := en.runSub(t, en.remotePinCmd); err == nil || err.Error() != "remote pin takes a remote name and an optional ref" {
		t.Fatalf("err = %v, want a name required", err)
	}
	if _, err := en.runSub(t, en.remotePinCmd, "a", "b", "c"); err == nil || err.Error() != "remote pin takes a remote name and an optional ref" {
		t.Fatalf("err = %v, want at most a name and a ref", err)
	}
}

// A remote that cannot be fetched keeps the old content and the record, and the
// command fails: an update never half-lands.
func TestRemoteUpdateFetchFailureKeepsEverything(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	f := en.newPullCmdFixture(t)
	writePullFile(t, f.globalPath, "remotes:\n  llm:\n    url: https://example.com/llm.yaml\n")
	if err := config.WriteRemoteContent(store.DefaultRemotes(), "llm", []byte(pullContent)); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteRemoteState(store.DefaultRemotes(), "llm", config.RemoteState{URL: "https://example.com/llm.yaml"}); err != nil {
		t.Fatal(err)
	}
	en.withPullFlags(t, func(string, string) ([]byte, string, error) {
		return nil, "", errors.New("connection reset")
	})

	if _, err := en.runSub(t, en.remoteUpdateCmd, "llm"); err == nil || !strings.Contains(err.Error(), "connection reset") {
		t.Fatalf("err = %v, want the fetch failure", err)
	}
	content, err := os.ReadFile(store.DefaultRemotes().ContentPath("llm"))
	if err != nil || string(content) != pullContent {
		t.Fatalf("content = %q, %v; want the previous bytes", content, err)
	}
	if st, ok := config.ReadRemoteState(store.DefaultRemotes(), "llm"); !ok || st.URL != "https://example.com/llm.yaml" {
		t.Fatalf("sidecar = %+v ok=%v, want the previous state", st, ok)
	}
	// fetch.ErrDowngrade must not be how a plain-http registration fails: that
	// is a source-grammar error, and conflating the two would hide a real
	// redirect downgrade.
	en.remoteAs = "http"
	_, err = en.runSub(t, en.remoteAddCmd, "http://example.com/llm.yaml")
	if err == nil || errors.Is(err, fetch.ErrDowngrade) {
		t.Fatalf("err = %v, want a plain source error, not ErrDowngrade", err)
	}
}

func TestRemoteAddTakeoverNeedsForceWhenNonInteractive(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	f := en.newPullCmdFixture(t)
	writePullFile(t, f.globalPath, "remotes:\n  llm:\n    url: https://example.com/old.yaml\n")
	writePullFile(t, f.localPath, "profiles:\n  llm/ollama:\n    env:\n      OLLAMA_API_KEY: sk-live\n")
	if err := config.WriteRemoteContent(store.DefaultRemotes(), "llm", []byte(pullContent)); err != nil {
		t.Fatal(err)
	}
	en.withPullFlags(t, func(string, string) ([]byte, string, error) {
		return []byte(pullContent), "", nil
	})
	en.remoteAs = "llm"

	_, err := en.runSub(t, en.remoteAddCmd, "https://example.com/new.yaml")
	// The flag that needs no answer is the next step, apart from the fact.
	if err == nil || err.Error() != "interactive prompt requires a terminal" {
		t.Fatalf("err = %v, want the refusal about the terminal", err)
	}
	if step, has := apperr.HintOf(err); !has || step.Text != "pass --force to accept the takeover without confirming" {
		t.Fatalf("next step = %+v (found %v), want the flag", step, has)
	}
	if rec := pullRemotes(t, f.globalPath)["llm"]; rec.URL != "https://example.com/old.yaml" {
		t.Fatalf("record = %+v, want no write without confirmation", rec)
	}

	// --force is the non-interactive escape and still reports the takeover.
	en.pullForce = true
	out, err := en.runSub(t, en.remoteAddCmd, "https://example.com/new.yaml")
	if err != nil {
		t.Fatalf("remote add --force: %v", err)
	}
	if !strings.Contains(out, "will now compose with content from") {
		t.Errorf("forced add must still warn about the takeover:\n%s", out)
	}
	if rec := pullRemotes(t, f.globalPath)["llm"]; rec.URL != "https://example.com/new.yaml" {
		t.Fatalf("record = %+v, want re-pointed under --force", rec)
	}
}

// A project that re-declares a global record with its own source makes a plain
// re-fetch a takeover: the stored content came from the global source and a
// global patch profile sits under the prefix, so a non-interactive run must
// refuse before fetching and name --force.
func TestRemoteUpdateTakeoverNeedsForceWhenNonInteractive(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	f := en.newPullCmdFixture(t)
	writePullFile(t, f.globalPath, "remotes:\n  llm:\n    url: https://example.com/global.yaml\nprofiles:\n  llm/secret:\n    extends: llm/base\n    env:\n      API_KEY: sk-live\n")
	writePullFile(t, f.localPath, "remotes:\n  llm:\n    url: https://example.com/project.yaml\n")
	if err := config.WriteRemoteContent(store.DefaultRemotes(), "llm", []byte(pullContent)); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteRemoteState(store.DefaultRemotes(), "llm", config.RemoteState{URL: "https://example.com/global.yaml"}); err != nil {
		t.Fatal(err)
	}
	var fetches int
	en.withPullFlags(t, func(string, string) ([]byte, string, error) {
		fetches++
		return []byte(pullContent), "bbbb222", nil
	})

	_, err := en.runSub(t, en.remoteUpdateCmd, "llm")
	// The flag that needs no answer is the next step, apart from the fact.
	if err == nil || err.Error() != "interactive prompt requires a terminal" {
		t.Fatalf("err = %v, want the refusal about the terminal", err)
	}
	if step, has := apperr.HintOf(err); !has || step.Text != "pass --force to accept the takeover without confirming" {
		t.Fatalf("next step = %+v (found %v), want the flag", step, has)
	}
	if fetches != 0 {
		t.Fatalf("fetches = %d, want none before the takeover is accepted", fetches)
	}

	en.pullForce = true
	out, err := en.runSub(t, en.remoteUpdateCmd, "llm")
	if err != nil {
		t.Fatalf("remote update --force llm: %v", err)
	}
	if fetches != 1 {
		t.Fatalf("fetches = %d, want the forced fetch", fetches)
	}
	for _, want := range []string{"will now compose with content from", "stored content came from https://example.com/global.yaml"} {
		if !strings.Contains(out, want) {
			t.Errorf("forced re-fetch misses %q:\n%s", want, out)
		}
	}
}

// TestRemoteAddFileTakeoverNeedsForceWhenNonInteractive is the --file twin of
// TestRemoteAddTakeoverNeedsForceWhenNonInteractive: a patch profile in the
// file itself triggers the takeover gate, and without a TTY the add refuses
// and names --force instead of hanging.
func TestRemoteAddFileTakeoverNeedsForceWhenNonInteractive(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	en.newPullCmdFixture(t)
	dir := chdirTemp(t)
	file := filepath.Join(dir, "team.yaml")
	writePullFile(t, file, "remotes:\n  llm:\n    url: https://example.com/old.yaml\nprofiles:\n  llm/ollama:\n    env:\n      OLLAMA_API_KEY: sk-live\n")
	en.resetFile(t, file)
	if err := en.applyGlobalFlags(); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteRemoteContent(store.DefaultRemotes(), "llm", []byte(pullContent)); err != nil {
		t.Fatal(err)
	}
	en.withPullFlags(t, func(string, string) ([]byte, string, error) {
		return []byte(pullContent), "", nil
	})
	en.remoteAs = "llm"

	_, err := en.runSub(t, en.remoteAddCmd, "https://example.com/new.yaml")
	// The flag that needs no answer is the next step, apart from the fact.
	if err == nil || err.Error() != "interactive prompt requires a terminal" {
		t.Fatalf("err = %v, want the refusal about the terminal", err)
	}
	if step, has := apperr.HintOf(err); !has || step.Text != "pass --force to accept the takeover without confirming" {
		t.Fatalf("next step = %+v (found %v), want the flag", step, has)
	}
	if data, err := os.ReadFile(file); err != nil || strings.Contains(string(data), "new.yaml") {
		t.Fatalf("the file was rewritten without confirmation: %v\n%s", err, data)
	}
}

// TestPrintRemoteStatusesColor pins the styling contract: the record name is the
// key and renders bold, the source stays plain, and the freshness note renders
// dim.
func TestPrintRemoteStatusesColor(t *testing.T) {
	en := newCLI()
	const (
		ansiBold  = "\x1b[1m"
		ansiDim   = "\x1b[2m"
		ansiReset = "\x1b[m"
	)
	pulledAt := time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)
	prevNow := en.pullListNow
	t.Cleanup(func() { en.pullListNow = prevNow })
	en.pullListNow = func() time.Time { return pulledAt.Add(3 * time.Hour) }
	rows := []app.RemoteStatus{{
		Name:     "llm",
		Source:   "github:someone/llm-profiles",
		Pulled:   true,
		Commit:   "9f2c1ab",
		PulledAt: pulledAt,
	}}

	var plain bytes.Buffer
	if err := en.printRemoteStatuses(en.wsOf(nil), &plain, rows); err != nil {
		t.Fatalf("printRemoteStatuses: %v", err)
	}
	if strings.ContainsRune(plain.String(), '\x1b') {
		t.Fatalf("a non-terminal writer got styling: %q", plain.String())
	}
	if !strings.Contains(plain.String(), "llm  github:someone/llm-profiles") {
		t.Fatalf("plain listing lost the row: %q", plain.String())
	}

	orig := en.writerIsTTY
	t.Cleanup(func() { en.writerIsTTY = orig })
	en.writerIsTTY = func(io.Writer) bool { return true }
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	colored := filepath.Join(t.TempDir(), "listing.txt")
	if err := os.WriteFile(colored, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(colored, os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := en.printRemoteStatuses(en.wsOf(nil), f, rows); err != nil {
		t.Fatalf("printRemoteStatuses: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	out, err := os.ReadFile(colored)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"name":   ansiBold + "llm" + ansiReset,
		"note":   ansiDim + "# unpinned · last pulled commit 9f2c1ab",
		"source": "  github:someone/llm-profiles  ",
	} {
		if !strings.Contains(string(out), want) {
			t.Errorf("colored listing missing %s: want %q in %q", name, want, out)
		}
	}
}

// A tree listing indents each child row under its parent and keeps the exact
// columns a flat listing renders, so nested records read as the tree a pull
// stores.
func TestPrintRemoteStatusesIndentsTree(t *testing.T) {
	en := newCLI()
	rows := []app.RemoteStatus{
		{Name: "tree", Source: "https://example.com/tree.yaml", Depth: 1},
		{Name: "tree/alpha", Source: "https://example.com/alpha.yaml", Depth: 2},
		{Name: "tree/alpha/deep", Source: "https://example.com/deep.yaml", Depth: 3},
	}

	var plain bytes.Buffer
	if err := en.printRemoteStatuses(en.wsOf(nil), &plain, rows); err != nil {
		t.Fatalf("printRemoteStatuses: %v", err)
	}
	want := `# remotes: 3
tree  https://example.com/tree.yaml  # unpinned · never pulled
  tree/alpha  https://example.com/alpha.yaml  # unpinned · never pulled
    tree/alpha/deep  https://example.com/deep.yaml  # unpinned · never pulled
`
	if plain.String() != want {
		t.Fatalf("listing =\n%q\nwant\n%q", plain.String(), want)
	}
}

// A file: source registers the absolute path of the file it names, whatever
// relative spelling the user typed: the record keeps a path the next pull
// from another directory still finds.
func TestRemoteAddFileSourceStoresAbsolutePath(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	f := en.newPullCmdFixture(t)
	proj := filepath.Dir(f.localPath)
	writePullFile(t, filepath.Join(proj, "enver.yaml"), pullContent)
	var fetchedURL, fetchedRef string
	en.withPullFlags(t, func(url, ref string) ([]byte, string, error) {
		fetchedURL, fetchedRef = url, ref
		return []byte(pullContent), "", nil
	})
	en.remoteAs = "test"

	out, err := en.runSub(t, en.remoteAddCmd, "file:./enver.yaml")
	if err != nil {
		t.Fatalf("remote add: %v", err)
	}
	want := "file:" + filepath.ToSlash(filepath.Join(proj, "enver.yaml"))
	if fetchedURL != want || fetchedRef != "" {
		t.Fatalf("fetched (%q, %q), want (%q, \"\")", fetchedURL, fetchedRef, want)
	}
	if rec, ok := pullRemotes(t, f.globalPath)["test"]; !ok || rec.URL != want {
		t.Fatalf("record = %+v (found %v), want url %s", rec, ok, want)
	}
	if !strings.Contains(out, `✓ test ← file:`) || !strings.Contains(out, "profiles: test/ollama, test/qwen") {
		t.Errorf("trust screen misses the file source:\n%s", out)
	}
}

func TestPullCommandCompletesRecordNames(t *testing.T) {
	en := newCLI()
	f := en.newPullCmdFixture(t)
	writePullFile(t, f.globalPath, "remotes:\n  llm:\n    url: https://example.com/llm.yaml\n  team-base:\n    url: https://example.com/team.yaml\n")

	cmd := &cobra.Command{}
	cmd.Flags().String("config", "", "")
	cmd.Flags().Bool("no-local", false, "")
	_ = cmd.Flags().Set("config", f.globalPath)

	got, directive := en.completePull(cmd, nil, "")
	if directive != cobra.ShellCompDirectiveNoFileComp {
		t.Fatalf("directive = %v, want NoFileComp", directive)
	}
	want := []string{"llm", "team-base"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("completions = %v, want %v", got, want)
	}
	if got, _ := en.completePull(cmd, []string{"llm"}, ""); got != nil {
		t.Fatalf("completions past arg 0 = %v, want none", got)
	}
	for _, c := range []*cobra.Command{en.remoteUpdateCmd, en.remoteDiffCmd, en.remoteRmCmd, en.remotePinCmd, en.pullCmd} {
		if c.ValidArgsFunction == nil {
			t.Errorf("%s has no completion function", c.Name())
		}
	}
}

// The pull alias of remote update fetches the same records and refuses the
// modes that moved to the remote group, telling the command that replaced
// each one.
func TestPullAliasRefusesRemovedModes(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"list", []string{"pull", "--list"}, "pull is an alias of remote update; list records with enver remote list"},
		{"rm", []string{"pull", "--rm", "presets"}, "pull is an alias of remote update; remove a record with enver remote rm"},
		{"as", []string{"pull", "--as", "llm", "https://example.com/x.yaml"}, "unknown flag: --as"},
		{"no-prefix", []string{"pull", "--no-prefix", "github:team/presets"}, "unknown flag: --no-prefix"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			en := newCLI()
			en.setNonInteractive(t)
			en.newPullCmdFixture(t)
			en.withPullFlags(t, nil)
			var out bytes.Buffer
			en.rootCmd.SetArgs(tc.args)
			en.rootCmd.SetOut(&out)
			en.rootCmd.SetErr(&out)
			t.Cleanup(func() {
				en.rootCmd.SetArgs(nil)
				en.rootCmd.SetOut(nil)
				en.rootCmd.SetErr(nil)
			})
			err := en.rootCmd.Execute()
			if err == nil || err.Error() != tc.want {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if got := exitStatus(err); got != int(apperr.Usage) {
				t.Fatalf("exit = %d, want %d", got, apperr.Usage)
			}
		})
	}
}

const pinSHA = "0123456789abcdef0123456789abcdef01234567"
