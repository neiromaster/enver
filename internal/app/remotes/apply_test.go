package remotes

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/remote/plan"
	"github.com/neiromaster/enver/internal/remote/source"
	"github.com/neiromaster/enver/internal/store"
)

func fetchStep(path, rawURL, ref, content, commit string) plan.Step {
	return plan.Step{
		Path:    path,
		Kind:    plan.Fetch,
		Record:  model.Record{URL: rawURL, Ref: ref},
		Content: []byte(content),
		Commit:  commit,
		Change:  "new",
	}
}

func readContent(t *testing.T, rs store.Remotes, path string) string {
	t.Helper()
	data, err := os.ReadFile(rs.ContentPath(path))
	if err != nil {
		t.Fatalf("read content of %q: %v", path, err)
	}
	return string(data)
}

func requireRemoteState(t *testing.T, rs store.Remotes, path, url, ref, commit string) {
	t.Helper()
	st, ok := config.ReadRemoteState(rs, path)
	if !ok {
		t.Fatalf("remote %q has no sidecar", path)
	}
	if st.URL != url || st.Ref != ref || st.Commit != commit {
		t.Fatalf("sidecar of %q = %+v, want url %q, ref %q, commit %q", path, st, url, ref, commit)
	}
	if st.PulledAt.IsZero() {
		t.Fatalf("sidecar of %q has no pulled-at time", path)
	}
}

func requireGone(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("%s still exists (stat err = %v)", path, err)
	}
}

// Applying a plan stores the content and the sidecar of every fetched record
// and removes what its sweep names, the removed record's directory included.
func TestApplyWritesContentSidecarsAndSweeps(t *testing.T) {
	rs := store.Remotes{Dir: t.TempDir()}
	if err := config.WriteRemoteContent(rs, "a/c", []byte("old: one\n")); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteRemoteState(rs, "a/c", config.RemoteState{URL: "https://example.com/old.yaml", PulledAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteRemoteContent(rs, "a/c/leaf", []byte("leaf: one\n")); err != nil {
		t.Fatal(err)
	}

	p := plan.Plan{Root: "a", Steps: []plan.Step{
		fetchStep("a", "https://example.com/a.yaml", "v1", "profiles:\n  one:\n    env:\n      K: v\n", "c0ffee"),
		fetchStep("a/b", "github:someone/b", "v2", "profiles:\n  two:\n    env:\n      J: w\n", "beef000000000000000000000000000000000000"),
		{Path: "a/c", Kind: plan.Sweep},
	}}
	if err := Apply(p, Options{Store: rs}); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	if got := readContent(t, rs, "a"); got != "profiles:\n  one:\n    env:\n      K: v\n" {
		t.Fatalf("content of a = %q, want the step's bytes", got)
	}
	if got := readContent(t, rs, "a/b"); got != "profiles:\n  two:\n    env:\n      J: w\n" {
		t.Fatalf("content of a/b = %q, want the step's bytes", got)
	}
	requireRemoteState(t, rs, "a", "https://example.com/a.yaml", "v1", "c0ffee")
	requireRemoteState(t, rs, "a/b", "https://raw.githubusercontent.com/someone/b/v2/enver.yaml", "v2", "beef000000000000000000000000000000000000")

	requireGone(t, rs.ContentPath("a/c"))
	requireGone(t, rs.StatePath("a/c"))
	requireGone(t, filepath.Join(rs.Root(), "a", "c"))
}

func TestApplyUnchangedNamedRevision(t *testing.T) {
	rs := store.Remotes{Dir: t.TempDir()}
	const sha = "1111111111111111111111111111111111111111"
	step := fetchStep("a", "github:team/repo", "stable", "profiles: {}\n", sha)
	step.RefKind = "branch"
	p := plan.Plan{Root: "a", Steps: []plan.Step{step}}
	if err := Apply(p, Options{Store: rs}); err != nil {
		t.Fatal(err)
	}
	st, ok := config.ReadRemoteState(rs, "a")
	if !ok || !st.RevisionVerified || st.Commit != sha {
		t.Fatal("missing fetched revision")
	}
	st.RevisionVerified = false
	if err := config.WriteRemoteState(rs, "a", st); err != nil {
		t.Fatal(err)
	}
	if err := Apply(p, Options{Store: rs}); err != nil {
		t.Fatal(err)
	}
	if refreshed, ok := config.ReadRemoteState(rs, "a"); !ok || !refreshed.RevisionVerified || refreshed.Commit != sha {
		t.Fatal("identical fetch failed to record revision evidence")
	}
}

// A plan applied a second time touches no file at all: the content, the
// sidecar and the config record keep the bytes and the modification time
// they were given, wherever the clock stands.
func TestApplySecondRunTouchesNoFile(t *testing.T) {
	rs := store.Remotes{Dir: t.TempDir()}
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := config.WriteRemoteContent(rs, "a/old", []byte("stale: yes\n")); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteRemoteState(rs, "a/old", config.RemoteState{URL: "https://example.com/old.yaml", PulledAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}

	p := plan.Plan{Root: "a", Steps: []plan.Step{
		fetchStep("a", "https://example.com/a.yaml", "v1", "profiles:\n  one:\n    env:\n      K: v\n", "c0ffee"),
		fetchStep("a/b", "https://example.com/b.yaml", "", "profiles:\n  two:\n    env:\n      J: w\n", ""),
		{Path: "a/old", Kind: plan.Sweep},
	}}
	opts := Options{
		Store:        rs,
		Registration: &Registration{Path: cfgPath, Name: "a", Record: config.RemoteRecord{URL: "https://example.com/a.yaml", Ref: "v1"}},
	}
	_, version, err := config.ReadDocument(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	opts.Registration.TargetVersion = version
	if err := Apply(p, opts); err != nil {
		t.Fatalf("first Apply: %v", err)
	}
	if rec := loadRemotes(t, cfgPath)["a"]; !rec.Equal(opts.Registration.Record) {
		t.Fatalf("record = %+v, want %+v", rec, opts.Registration.Record)
	}

	past := time.Unix(1700000000, 0).UTC()
	watched := []string{
		rs.ContentPath("a"),
		rs.StatePath("a"),
		rs.ContentPath("a/b"),
		rs.StatePath("a/b"),
		cfgPath,
	}
	for _, path := range watched {
		if err := os.Chtimes(path, past, past); err != nil {
			t.Fatalf("set time on %s: %v", path, err)
		}
	}

	if err := Apply(p, opts); err != nil {
		t.Fatalf("second Apply: %v", err)
	}
	for _, path := range watched {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat %s: %v", path, err)
		}
		if !fi.ModTime().Equal(past) {
			t.Errorf("%s was modified again: mtime %v, want %v", path, fi.ModTime(), past)
		}
	}
}

// When the second content write fails, the first file is already replaced and
// neither sidecar nor the config record was written; once the obstacle is
// gone, applying the same plan again completes the work.
func TestApplyFailureMidwayKeepsStateConsistentAndRetryCompletes(t *testing.T) {
	rs := store.Remotes{Dir: t.TempDir()}
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := config.WriteRemoteContent(rs, "a", []byte("old content\n")); err != nil {
		t.Fatal(err)
	}
	oldPulledAt := time.Unix(1700000000, 0).UTC()
	if err := config.WriteRemoteState(rs, "a", config.RemoteState{
		URL:      "https://example.com/prev.yaml",
		PulledAt: oldPulledAt,
	}); err != nil {
		t.Fatal(err)
	}
	// A directory sits where the second record's content would land, so its
	// write fails after the first record's write has succeeded.
	obstacle := rs.ContentPath("a/b")
	if err := os.MkdirAll(obstacle, 0o700); err != nil {
		t.Fatal(err)
	}

	p := plan.Plan{Root: "a", Steps: []plan.Step{
		fetchStep("a", "https://example.com/a.yaml", "", "new content\n", ""),
		fetchStep("a/b", "https://example.com/b.yaml", "", "b content\n", ""),
	}}
	opts := Options{
		Store:        rs,
		Registration: &Registration{Path: cfgPath, Name: "a", Record: config.RemoteRecord{URL: "https://example.com/a.yaml"}},
	}
	if err := Apply(p, opts); err == nil {
		t.Fatal("Apply succeeded while the second content can not be written")
	}

	if got := readContent(t, rs, "a"); got != "new content\n" {
		t.Fatalf("content of a = %q, want the first file already replaced", got)
	}
	st, ok := config.ReadRemoteState(rs, "a")
	if !ok || st.URL != "https://example.com/prev.yaml" || !st.PulledAt.Equal(oldPulledAt) {
		t.Fatalf("sidecar of a = %+v (ok=%v), want the old one untouched", st, ok)
	}
	if _, ok := config.ReadRemoteState(rs, "a/b"); ok {
		t.Fatal("the second record's sidecar was written although its content was not")
	}
	if _, ok := loadRemotes(t, cfgPath)["a"]; ok {
		t.Fatal("the config record was written although the content was not")
	}

	if err := os.RemoveAll(obstacle); err != nil {
		t.Fatal(err)
	}
	if err := Apply(p, opts); err != nil {
		t.Fatalf("retry Apply: %v", err)
	}
	if got := readContent(t, rs, "a"); got != "new content\n" {
		t.Fatalf("content of a after retry = %q", got)
	}
	if got := readContent(t, rs, "a/b"); got != "b content\n" {
		t.Fatalf("content of a/b after retry = %q", got)
	}
	requireRemoteState(t, rs, "a", "https://example.com/a.yaml", "", "")
	requireRemoteState(t, rs, "a/b", "https://example.com/b.yaml", "", "")
	if rec, ok := loadRemotes(t, cfgPath)["a"]; !ok || !rec.Equal(opts.Registration.Record) {
		t.Fatalf("record after retry = %+v (ok=%v), want %+v", rec, ok, opts.Registration.Record)
	}
}

func loadRemotes(t *testing.T, path string) map[string]config.RemoteRecord {
	t.Helper()
	cfg, err := config.LoadFile(path)
	if err != nil {
		t.Fatalf("load %s: %v", path, err)
	}
	return cfg.Remotes
}

func TestApplyInterruptedMigrationOfUnchangedParent(t *testing.T) {
	rs := store.Remotes{Dir: t.TempDir()}
	const url = "https://example.com/a.yaml"
	const body = "remotes:\n  b:\n    url: https://example.com/b.yaml\n"
	if err := config.WriteRemoteContent(rs, "a", []byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteRemoteState(rs, "a", config.RemoteState{URL: url}); err != nil {
		t.Fatal(err)
	}
	obstacle := rs.ContentPath("a/b")
	if err := os.MkdirAll(obstacle, 0o700); err != nil {
		t.Fatal(err)
	}
	p := plan.Plan{Root: "a", Steps: []plan.Step{
		fetchStep("a", url, "", body, ""),
		fetchStep("a/b", "https://example.com/b.yaml", "", "profiles: {}\n", ""),
	}}
	if err := Apply(p, Options{Store: rs}); err == nil {
		t.Fatal("expected child failure")
	}
	if _, legacy, err := config.ReadRemoteContent(rs, "a", config.RemoteRecord{URL: url}); err == nil || legacy {
		t.Fatal("interrupted migration became a legacy read")
	}
	if err := os.Remove(obstacle); err != nil {
		t.Fatal(err)
	}
	if err := Apply(p, Options{Store: rs}); err != nil {
		t.Fatal(err)
	}
	if _, legacy, err := config.ReadRemoteContent(rs, "a", config.RemoteRecord{URL: url}); err != nil || legacy {
		t.Fatal("retry did not publish the checksum")
	}
}

func TestApplySerializesCachePublication(t *testing.T) {
	rs := store.Remotes{Dir: t.TempDir()}
	p := plan.Plan{Root: "a", Steps: []plan.Step{fetchStep("a", "https://example.com/a.yaml", "v1", "profiles: {}\n", "first")}}
	done := make(chan error, 1)
	err := store.WithDirLock(rs.Root(), func() error {
		started := make(chan struct{})
		go func() { close(started); done <- Apply(p, Options{Store: rs}) }()
		<-started
		select {
		case err := <-done:
			t.Error("publication completed while another writer owned the store")
			done <- err
		case <-time.After(150 * time.Millisecond):
		}
		requireGone(t, rs.ContentPath("a"))
		requireGone(t, rs.StatePath("a"))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, legacy, err := config.ReadRemoteContent(rs, "a", config.RemoteRecord{URL: "https://example.com/a.yaml", Ref: "v1"}); err != nil || legacy {
		t.Fatal("unverified publication")
	}
}

type foldedTeam struct{ state plan.State }

func (s foldedTeam) State(string) (plan.State, bool)     { return s.state, true }
func (foldedTeam) Spelling(string) (bool, string)        { return false, "Team" }
func (foldedTeam) Content(string, string) ([]byte, bool) { return nil, false }
func (foldedTeam) Paths(string) []string                 { return nil }
func (foldedTeam) Hosts() []string                       { return nil }

func TestApplyRetryCaseRename(t *testing.T) {
	const url = "https://example.com/team.yaml"
	const body = "profiles: {}\n"
	for _, scenario := range []string{"retry", "before content", "competitor", "removed", "unrelated write"} {
		t.Run(scenario, func(t *testing.T) {
			rs := store.Remotes{Dir: t.TempDir()}
			opts := Options{Store: rs}
			publishTeam := func(name, content, commit string) {
				t.Helper()
				if err := Apply(plan.Plan{Root: name, Steps: []plan.Step{fetchStep(name, url, "", content, commit)}}, opts); err != nil {
					t.Fatal(err)
				}
			}
			publishTeam("Team", "# old\n"+body, "old")
			meta, err := config.ReadRemoteMetadata(rs, "Team")
			if err != nil {
				t.Fatal(err)
			}
			p, err := plan.Build("team", model.Record{URL: url}, plan.Options{
				Stored: foldedTeam{StoredState(meta)},
				Fetch:  func(string, bool) ([]byte, error) { return []byte(body), nil },
				Gate:   func([]byte, plan.GateOpts) ([]string, error) { return nil, nil },
			})
			if err != nil || p.RootState == nil || p.RootState.Commit != "old" || p.Steps[0].RenamedFrom != "Team" {
				t.Fatal("missing rename snapshot")
			}
			p.Steps[0].Commit = "new"
			// Stop between Apply's content and sidecar phases.
			if err := writeContent(rs, p.Steps[0], p.RootState); err != nil {
				t.Fatal(err)
			}
			requireGone(t, rs.StatePath("Team"))
			if !config.RemotePending(rs, "team") || readContent(t, rs, "team") != body {
				t.Fatal("missing partial publication")
			}
			switch scenario {
			case "competitor":
				publishTeam("team", "# competing\n"+body, "other")
				if Apply(p, opts) == nil || readContent(t, rs, "team") != "# competing\n"+body {
					t.Fatal("overwrote competing publication")
				}
				requireRemoteState(t, rs, "team", url, "", "other")
			case "removed", "unrelated write":
				if err := config.RemoveRemoteContent(rs, "team"); err != nil {
					t.Fatal(err)
				}
				if err := config.RemoveRemoteState(rs, "team"); err != nil {
					t.Fatal(err)
				}
				if scenario == "unrelated write" {
					if err := config.BeginRemoteWrite(rs, "team"); err != nil {
						t.Fatal(err)
					}
				}
				if Apply(p, opts) == nil {
					t.Fatal("recreated removed record")
				}
				requireGone(t, rs.ContentPath("team"))
			case "retry", "before content":
				if scenario == "before content" {
					if err := config.RemoveRemoteContent(rs, "team"); err != nil {
						t.Fatal(err)
					}
				} else if err := os.Chtimes(rs.ContentPath("team"), time.Unix(1600000000, 0), time.Unix(1600000000, 0)); err != nil {
					t.Fatal(err)
				}
				if err := Apply(p, opts); err != nil {
					t.Fatal(err)
				}
				requireRemoteState(t, rs, "team", url, "", "new")
				if scenario == "retry" {
					if fi, err := os.Stat(rs.ContentPath("team")); err != nil || fi.ModTime().Unix() != 1600000000 {
						t.Fatal("retry replaced unchanged content")
					}
				}
				if config.RemotePending(rs, "team") || readContent(t, rs, "team") != body {
					t.Fatal("incomplete retry")
				}
			}
		})
	}
}

func TestApplyRetryCaseRenameOwnership(t *testing.T) {
	const url = "https://example.com/team.yaml"
	const body = "profiles: {}\n"
	for _, scenario := range []string{"source", "source form", "commit", "snapshot", "old spelling", "destination", "kind", "content"} {
		t.Run(scenario, func(t *testing.T) {
			rs := store.Remotes{Dir: t.TempDir()}
			opts := Options{Store: rs}
			if err := Apply(plan.Plan{Root: "Team", Steps: []plan.Step{fetchStep("Team", url, "", body, "old")}}, opts); err != nil {
				t.Fatal(err)
			}
			meta, err := config.ReadRemoteMetadata(rs, "Team")
			if err != nil {
				t.Fatal(err)
			}
			build := func(name, raw, commit string) plan.Plan {
				t.Helper()
				p, err := plan.Build(name, model.Record{URL: raw, Ref: "v1"}, plan.Options{
					Stored: foldedTeam{StoredState(meta)},
					Fetch:  func(string, bool) ([]byte, error) { return []byte(body), nil },
					Gate:   func([]byte, plan.GateOpts) ([]string, error) { return nil, nil },
				})
				if err != nil || p.RootState == nil || p.RootState.Commit != "old" || p.Steps[0].RenamedFrom != "Team" {
					t.Fatal("missing rename snapshot")
				}
				p.Steps[0].Commit = commit
				return p
			}
			owner := build("team", url, "new")
			name, raw, revision := "team", url, "new"
			switch scenario {
			case "source":
				raw = "https://example.com/other.yaml"
			case "source form":
				raw = url + "@v1"
			case "commit":
				revision = "different"
			case "destination":
				name = "TEAM"
			}
			p := build(name, raw, revision)
			switch scenario {
			case "snapshot":
				p.RootState.Commit = "earlier"
			case "old spelling":
				p.Steps[0].RenamedFrom = "TeAm"
			case "kind":
				p.Steps[0].RefKind = "tag"
			case "content":
				p.Steps[0].Content = []byte("# other\n" + body)
			}
			if err := writeContent(rs, owner.Steps[0], owner.RootState); err != nil {
				t.Fatal(err)
			}
			path := rs.StatePath("team") + ".pending"
			marker, err := os.ReadFile(path)
			if err != nil || len(marker) != 64 {
				t.Fatal("expected an opaque rename digest")
			}
			// Expose the same marker through both spellings even on case-sensitive disks.
			if name == "TEAM" && !config.RemotePending(rs, name) {
				if err := rs.Write(rs.StatePath("TEAM")+".pending", marker); err != nil {
					t.Fatal(err)
				}
			}

			if Apply(p, opts) == nil {
				t.Fatal("accepted competing interrupted rename with identical bytes")
			}
			requireGone(t, rs.StatePath(p.Root))
			if got, err := os.ReadFile(path); err != nil || string(got) != string(marker) || readContent(t, rs, "team") != body {
				t.Fatal("competitor changed pending publication")
			}
			if err := Apply(owner, opts); err != nil {
				t.Fatal(err)
			}
			requireRemoteState(t, rs, "team", url, "v1", "new")
		})
	}
}

func TestApplyRepeatCaseRename(t *testing.T) {
	rs := store.Remotes{Dir: t.TempDir()}
	const url = "https://example.com/team.yaml"
	if err := config.WriteRemoteContent(rs, "Team", []byte("old")); err != nil {
		t.Fatal(err)
	}
	root := fetchStep("team", url, "v1", "remotes:\n  child:\n    url: https://example.com/child.yaml\n", "first")
	root.RenamedFrom = "Team"
	child := fetchStep("team/child", "https://example.com/child.yaml", "", "profiles: {}\n", "second")
	child.RenamedFrom = "Team/child"
	p := plan.Plan{Root: "team", Steps: []plan.Step{root, child}}
	if err := Apply(p, Options{Store: rs}); err != nil {
		t.Fatal(err)
	}
	past := time.Unix(1600000000, 0)
	files := []string{rs.ContentPath("team"), rs.StatePath("team"), rs.ContentPath("team/child"), rs.StatePath("team/child")}
	for _, file := range files {
		if err := os.Chtimes(file, past, past); err != nil {
			t.Fatal(err)
		}
	}
	if err := Apply(p, Options{Store: rs}); err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if fi, err := os.Stat(file); err != nil || !fi.ModTime().Equal(past) {
			t.Error("repeated rename touched " + file)
		}
	}
}

func TestApplyRefusesLinkedStoreBeforeCreation(t *testing.T) {
	dir := t.TempDir()
	target := t.TempDir()
	if err := os.Symlink(target, filepath.Join(dir, ".enver")); err != nil {
		t.Skip(err)
	}
	rs := store.FileRemotes(filepath.Join(dir, "team.yaml"))
	p := plan.Plan{Root: "a", Steps: []plan.Step{fetchStep("a", "https://example.com/a.yaml", "v1", "profiles: {}\n", "first")}}
	if err := Apply(p, Options{Store: rs}); err == nil {
		t.Fatal("accepted linked store parent")
	}
	requireGone(t, filepath.Join(target, "team.yaml"))
}

func TestApplyChecksRootAfterLock(t *testing.T) {
	rs := store.Remotes{Dir: t.TempDir()}
	p := plan.Plan{Root: "a", RootState: &plan.State{}, Steps: []plan.Step{fetchStep("a", "github:team/repo", "stable", "profiles: {}\n", "first")}}
	done := make(chan error, 1)
	err := store.WithDirLock(rs.Root(), func() error {
		started := make(chan struct{})
		go func() { close(started); done <- Apply(p, Options{Store: rs}) }()
		<-started
		select {
		case <-done:
			t.Fatal("published without waiting for store lock")
		case <-time.After(150 * time.Millisecond):
		}
		return rs.Write(rs.StatePath("a"), []byte("tag_url: https://raw.githubusercontent.com/team/repo/stable/enver.yaml\ntag_ref: stable\n"))
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil {
		t.Fatal("ignored concurrent pin")
	}
	requireGone(t, rs.ContentPath("a"))
	requireGone(t, rs.StatePath("a")+".pending")
	meta, err := config.ReadRemoteMetadata(rs, "a")
	if err != nil || meta.TagRef != "stable" {
		t.Fatal("lost tag selection")
	}
}

func TestRemoteConfigCollisionRenamedTree(t *testing.T) {
	rs := store.Remotes{Dir: t.TempDir()}
	path := filepath.Join(rs.Root(), "Team", "sub", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteRemotes(path, map[string]config.RemoteRecord{"original": {URL: "https://example.com/original.yaml"}}); err != nil {
		t.Fatal(err)
	}
	step := fetchStep("team", "https://example.com/team.yaml", "", "profiles: {}\n", "")
	step.RenamedFrom = "Team"
	opts := Options{Store: rs, Registration: &Registration{Path: path, Name: "team", Record: config.RemoteRecord{URL: step.Record.URL}}}
	err := Apply(plan.Plan{Root: "team", Steps: []plan.Step{step}}, opts)
	if err == nil || loadRemotes(t, path)["original"].URL == "" {
		t.Fatal("rename removed active configuration")
	}
}

func TestApplyRegistrationSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	rec := config.RemoteRecord{URL: "github:org/team", Ref: "HEAD"}
	if err := config.WriteRemotes(path, map[string]config.RemoteRecord{"other": rec}); err != nil {
		t.Fatal(err)
	}
	_, version, err := config.ReadDocument(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	reg := Registration{Path: path, Name: "added", Record: rec, TargetVersion: version}
	t.Run("before publication", func(t *testing.T) {
		rs := store.Remotes{Dir: filepath.Join(t.TempDir(), "cache")}
		p := plan.Plan{Root: "added", Steps: []plan.Step{fetchStep("added", rec.URL, rec.Ref, "profiles: {}\n", "")}}
		if err := Apply(p, Options{Store: rs, Registration: &reg}); err == nil {
			t.Fatal("accepted transient registration snapshot")
		}
		requireGone(t, rs.Root())
		requireGone(t, path)
	})

	next, _, pendingErr := reg.pending()
	if err := config.WriteRemotes(path, map[string]config.RemoteRecord{"other": rec}); err != nil {
		t.Fatal(err)
	}
	if _, restored, err := config.ReadDocument(path); err != nil || restored != version {
		t.Fatal("original config was not restored")
	}
	if pendingErr == nil || next != nil {
		t.Fatal("prepared replacement from a transient snapshot")
	}
}

func TestRemoteConfigCollisionNestedDirectory(t *testing.T) {
	rs := store.Remotes{Dir: filepath.Join(t.TempDir(), "cache")}
	p := plan.Plan{Root: "team", Steps: []plan.Step{
		fetchStep("team", "github:org/team", "HEAD", "profiles: {}\n", ""),
		fetchStep("team/sub", "github:org/sub", "HEAD", "profiles: {}\n", ""),
	}}
	if err := Apply(p, Options{Store: rs, ConfigPaths: []string{filepath.Join(rs.Root(), "team")}}); err == nil {
		t.Fatal("created directory at missing config path")
	}
	requireGone(t, rs.Root())
}

func TestCaseRenameTagNamespace(t *testing.T) {
	const url = "https://raw.githubusercontent.com/team/presets/stable/enver.yaml"
	for _, published := range []bool{false, true} {
		st := plan.State{TagSelections: source.TagSelections{TagURL: url, TagRef: "stable"}}
		if published {
			st = plan.State{URL: url, Ref: "stable", SourceForm: "github", RefKind: source.RefTag}
		}
		gone := errors.New("tag disappeared")
		_, err := plan.Build("team", model.Record{URL: "github:team/presets", Ref: "stable"}, plan.Options{
			Stored: foldedTeam{st},
			Gate:   func([]byte, plan.GateOpts) ([]string, error) { return nil, nil },
			ResolveGitHubRef: func(_, _, ref string) (source.RefKind, string, error) {
				if ref == "refs/tags/stable" {
					return "", "", gone
				}
				return source.RefBranch, "0123456789012345678901234567890123456789", nil
			},
			Fetch: func(string, bool) ([]byte, error) {
				t.Error("downloaded replacement branch")
				return []byte("profiles: {}\n"), nil
			},
		})
		if err == nil || !strings.Contains(err.Error(), gone.Error()) {
			t.Errorf("rename lost tag namespace (published=%t)", published)
		}
	}
}

type renamedTeam struct{ foldedTeam }

func (renamedTeam) Spelling(string) (bool, string) { return true, "" }

func TestCaseRenameTagRecovery(t *testing.T) {
	for _, spelling := range []string{"Team", "team"} {
		t.Run("metadata-"+spelling, func(t *testing.T) { testRenameRecovery(t, spelling) })
	}
}

func testRenameRecovery(t *testing.T, spelling string) {
	const url = "https://raw.githubusercontent.com/team/presets/stable/enver.yaml"
	const other = "https://raw.githubusercontent.com/other/presets/beta/enver.yaml"
	for _, scenario := range []string{"rebuild", "retry", "competitor"} {
		t.Run(scenario, func(t *testing.T) {
			rs := store.Remotes{Dir: t.TempDir()}
			meta := config.RemoteMetadata{
				RemoteState:   config.RemoteState{URL: url, Ref: "stable", SourceForm: "github", RefKind: source.RefTag},
				TagSelections: source.TagSelections{TagURL: other, TagRef: "beta"},
			}
			if err := config.WriteRemoteContent(rs, "Team", []byte("profiles: {}\n")); err != nil {
				t.Fatal(err)
			}
			if err := config.WriteRemoteMetadata(rs, spelling, meta); err != nil {
				t.Fatal(err)
			}
			build := func(stored plan.Stored) plan.Plan {
				t.Helper()
				p, err := plan.Build("team", model.Record{URL: "https://example.com/team.yaml"}, plan.Options{
					Stored: stored,
					Fetch:  func(string, bool) ([]byte, error) { return []byte("profiles: {}\n"), nil },
					Gate:   func([]byte, plan.GateOpts) ([]string, error) { return nil, nil },
				})
				if err != nil {
					t.Fatal(err)
				}
				return p
			}
			original := foldedTeam{StoredState(meta)}
			owner := build(original)
			if err := writeContent(rs, owner.Steps[0], owner.RootState); err != nil {
				t.Fatal(err)
			}
			marker, err := os.ReadFile(rs.StatePath("team") + ".pending")
			if err != nil || len(marker) != 64 {
				t.Fatal("expected opaque rename digest")
			}
			fresh, err := config.ReadRemoteMetadata(rs, "team")
			if err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "rebuild":
				owner = build(renamedTeam{foldedTeam{StoredState(fresh)}})
			case "competitor":
				competitor := build(original)
				competitor.Steps[0].Commit = "different"
				if Apply(competitor, Options{Store: rs}) == nil {
					t.Fatal("accepted competing rename")
				}
			}
			if err := Apply(owner, Options{Store: rs}); err != nil {
				t.Fatal(err)
			}
			got, err := config.ReadRemoteMetadata(rs, "team")
			if err != nil || !got.TagSelected(url, "stable") || !got.TagSelected(other, "beta") || config.RemotePending(rs, "team") {
				t.Fatal("lost tag namespaces during rename recovery")
			}
		})
	}
}

func TestCaseRenameTagInterruptedMove(t *testing.T) {
	const url = "https://raw.githubusercontent.com/team/presets/stable/enver.yaml"
	const other = "https://raw.githubusercontent.com/other/presets/beta/enver.yaml"
	for _, scenario := range []string{"retry", "rebuild"} {
		t.Run(scenario, func(t *testing.T) {
			rs := store.Remotes{Dir: t.TempDir()}
			meta := config.RemoteMetadata{
				RemoteState:   config.RemoteState{URL: url, Ref: "stable", SourceForm: "github", RefKind: source.RefTag},
				TagSelections: source.TagSelections{TagURL: other, TagRef: "beta"},
			}
			if err := config.WriteRemoteMetadata(rs, "previous", meta); err != nil {
				t.Fatal(err)
			}
			step := fetchStep("team", "https://example.com/team.yaml", "", "profiles: {}\n", "")
			step.RenamedFrom = "previous"
			snapshot := StoredState(meta)
			p := plan.Plan{Root: "team", RootState: &snapshot, Steps: []plan.Step{step}}
			// Block the move after the marker is written, even on folding volumes.
			if err := os.Mkdir(rs.StatePath("team"), 0o700); err != nil {
				t.Fatal(err)
			}
			if writeContent(rs, step, &snapshot) == nil || !config.RemotePending(rs, "team") {
				t.Fatal("expected interrupted rename")
			}
			if err := os.Remove(rs.StatePath("team")); err != nil {
				t.Fatal(err)
			}
			fresh, err := ReadRootMetadata(rs, "team", "previous")
			if err != nil || !fresh.TagSelected(url, "stable") || !fresh.TagSelected(other, "beta") {
				t.Fatal("interrupted rename lost pending selections")
			}
			competitor := step
			competitor.Commit = "different"
			opts := Options{Store: rs}
			if Apply(plan.Plan{Root: "team", RootState: &snapshot, Steps: []plan.Step{competitor}}, opts) == nil {
				t.Fatal("accepted competing rename before move")
			}
			if scenario == "rebuild" {
				snapshot = StoredState(fresh)
			}
			if err := Apply(p, opts); err != nil {
				t.Fatal(err)
			}
			requireGone(t, rs.StatePath("previous"))
			got, err := config.ReadRemoteMetadata(rs, "team")
			if err != nil || !got.TagSelected(url, "stable") || !got.TagSelected(other, "beta") || config.RemotePending(rs, "team") {
				t.Fatal("failed to recover tag selections")
			}
		})
	}
}

func TestCaseRenameTagDistinctPaths(t *testing.T) {
	const other = "https://raw.githubusercontent.com/other/presets/beta/enver.yaml"
	for _, scenario := range []string{"retry", "conflict", "hardlink", "stale", "protected"} {
		t.Run(scenario, func(t *testing.T) {
			rs := store.Remotes{Dir: t.TempDir()}
			meta := config.RemoteMetadata{TagSelections: source.TagSelections{TagURL: other, TagRef: "beta"}}
			if err := config.WriteRemoteMetadata(rs, "previous", meta); err != nil {
				t.Fatal(err)
			}
			step := fetchStep("team", "https://example.com/team.yaml", "", "profiles: {}\n", "")
			step.RenamedFrom = "previous"
			snapshot := StoredState(meta)
			p := plan.Plan{Root: "team", RootState: &snapshot, Steps: []plan.Step{step}}
			opts := Options{Store: rs}
			switch scenario {
			case "retry":
				for range 2 {
					if err := Apply(p, opts); err != nil {
						t.Fatal(err)
					}
				}
				got, err := config.ReadRemoteMetadata(rs, "team")
				if err != nil || !got.TagSelected(other, "beta") {
					t.Fatal("lost unrelated selection")
				}
				requireGone(t, rs.StatePath("previous"))
				return
			case "hardlink":
				if err := os.Link(rs.StatePath("previous"), rs.StatePath("team")); err != nil {
					t.Fatal(err)
				}
				if _, err := ReadRootMetadata(rs, "team", "previous"); err == nil {
					t.Error("planned over two distinct metadata entries")
				}
			case "conflict":
				if err := config.WriteRemoteMetadata(rs, "team", meta); err != nil {
					t.Fatal(err)
				}
			case "stale":
				snapshot = plan.State{}
			case "protected":
				opts.ConfigPaths = []string{rs.StatePath("previous")}
			}
			if Apply(p, opts) == nil {
				t.Fatal("overwrote unexpected rename state")
			}
			requireGone(t, rs.ContentPath("team"))
			got, err := config.ReadRemoteMetadata(rs, "previous")
			if err != nil || !got.TagSelected(other, "beta") {
				t.Fatal("changed old selection")
			}
		})
	}
}
