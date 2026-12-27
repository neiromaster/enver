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
		fetchStep("a/b", "github:someone/b", "v2", "profiles:\n  two:\n    env:\n      J: w\n", "beef"),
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
	requireRemoteState(t, rs, "a/b", "https://raw.githubusercontent.com/someone/b/v2/enver.yaml", "v2", "beef")

	requireGone(t, rs.ContentPath("a/c"))
	requireGone(t, rs.StatePath("a/c"))
	requireGone(t, filepath.Join(rs.Root(), "a", "c"))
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
