package config

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/store"
)

func TestFileStoreDir(t *testing.T) {
	for _, c := range []struct{ file, want string }{
		{filepath.Join("repo", "team.yaml"), filepath.Join("repo", ".enver", "team.yaml")},
		{filepath.Join("repo", "a.yml"), filepath.Join("repo", ".enver", "a.yml")},
	} {
		if got := store.FileStoreDir(c.file); got != c.want {
			t.Errorf("store.FileStoreDir(%q) = %q, want %q", c.file, got, c.want)
		}
	}
}

func TestLoadStandalone(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "team.yaml")
	if err := os.WriteFile(file, []byte("profiles:\n  base:\n    env:\n      K: v\nremotes:\n  r:\n    url: https://example.invalid/r.yaml\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	storeDir := store.FileStoreDir(file)
	if err := os.MkdirAll(storeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(storeDir, "r.yaml"), []byte("profiles:\n  default:\n    env:\n      R: from-store\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteRemoteState(store.FileRemotes(file), "r", RemoteState{URL: "https://example.invalid/r.yaml"}); err != nil {
		t.Fatal(err)
	}
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	if err := os.MkdirAll(filepath.Join(xdg, "enver"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(xdg, "enver", "config.yaml"), []byte("profiles:\n  ghost:\n    env:\n      G: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadStack("", false, file)
	if err != nil {
		t.Fatal(err)
	}
	if flat(cfg).Profiles["base"].Env["K"] != "v" || flat(cfg).Profiles["r/default"].Env["R"] != "from-store" {
		t.Fatalf("profiles = %+v", flat(cfg).Profiles)
	}
	if _, ok := flat(cfg).Profiles["ghost"]; ok {
		t.Fatal("the global config leaked into a standalone load")
	}
	if cfg.Layer("base") != LayerFile || cfg.Layer("r/default") != "remote:r" {
		t.Fatalf("layers = %q, %q", cfg.Layer("base"), cfg.Layer("r/default"))
	}
	empty, err := LoadStack("", false, filepath.Join(dir, "missing.yaml"))
	if err != nil || len(empty.ProfileNames()) != 0 {
		t.Fatalf("a missing file must load empty, got %v, %v", empty.ProfileNames(), err)
	}
}

// TestAMessageDoesNotQuoteACommandWithPercentQ fails on any format string that
// renders a suggested command with %q: on Windows %q doubles every path
// separator, and the command copied from the message would name no file.
func TestAMessageDoesNotQuoteACommandWithPercentQ(t *testing.T) {
	_, thisFile, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(thisFile), "..", "..")
	for _, dir := range []string{"internal/config", "internal/app", "cmd/enver"} {
		files, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(dir), "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		var sources []string
		for _, f := range files {
			if !strings.HasSuffix(f, "_test.go") {
				sources = append(sources, f)
			}
		}
		if len(sources) == 0 {
			t.Fatalf("no Go sources found under %s", filepath.ToSlash(dir))
		}
		for _, f := range sources {
			data, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			for i, line := range strings.Split(string(data), "\n") {
				if !strings.Contains(line, `run %q`) {
					continue
				}
				rel, _ := filepath.Rel(root, f)
				t.Errorf("%s:%d spells a suggested command with %%q; the command is spelled with %%s", rel, i+1)
			}
		}
	}
}

func TestUnpulledRecords(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	rs := store.DefaultRemotes()
	if err := os.MkdirAll(rs.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(rs.ContentPath(name)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(rs.ContentPath(name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := WriteRemoteState(rs, name, RemoteState{URL: "https://example.invalid/" + filepath.Base(name) + ".yaml", SHA256: RemoteChecksum([]byte(body))}); err != nil {
			t.Fatal(err)
		}
	}
	file := store.GlobalPath("")
	if err := os.WriteFile(file, []byte("remotes:\n  a: {url: https://example.invalid/a.yaml}\n  b: {url: https://example.invalid/b.yaml}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	load := func() StackView {
		t.Helper()
		v, err := LoadStack("", false, "")
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	write("a", "profiles:\n  x:\n    env:\n      K: v\nremotes:\n  sub:\n    url: https://example.invalid/sub.yaml\n")

	cfg := load()
	if got := cfg.UnpulledRecords(); !slices.Equal(got, []string{"a/sub", "b"}) {
		t.Fatalf("UnpulledRecords() = %q, want the nested child before the missing top-level record", got)
	}
	write("a/sub", "profiles:\n  y:\n    env:\n      K: v\n")
	// A repair is visible only in the next view, not in the documents already composed.
	if got := cfg.UnpulledRecords(); !slices.Equal(got, []string{"a/sub", "b"}) {
		t.Error("a repaired child changed the previously composed view")
	}
	cfg = load()
	if got := cfg.UnpulledRecords(); !slices.Equal(got, []string{"b"}) {
		t.Fatalf("UnpulledRecords() = %q, want only b", got)
	}
	write("b", "profiles:\n  z:\n    env:\n      K: v\n")
	if got := cfg.UnpulledRecords(); !slices.Equal(got, []string{"b"}) {
		t.Error("a repaired root changed the previously composed view")
	}
	cfg = load()
	if got := cfg.UnpulledRecords(); len(got) != 0 {
		t.Fatalf("UnpulledRecords() = %q, want none", got)
	}
}
