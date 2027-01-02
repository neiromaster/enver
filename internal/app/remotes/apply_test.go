package remotes

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/remote/plan"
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
