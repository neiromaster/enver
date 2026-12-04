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
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	if err := os.MkdirAll(filepath.Join(xdg, "enver"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(xdg, "enver", "config.yaml"), []byte("profiles:\n  ghost:\n    env:\n      G: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := store.RemotesDir
	store.RemotesDir = func() string { return storeDir }
	t.Cleanup(func() { store.RemotesDir = old })
	cfg, err := LoadStandalone(file)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Profiles["base"].Env["K"] != "v" || cfg.Profiles["r/default"].Env["R"] != "from-store" {
		t.Fatalf("profiles = %+v", cfg.Profiles)
	}
	if _, ok := cfg.Profiles["ghost"]; ok {
		t.Fatal("the global config leaked into a standalone load")
	}
	if cfg.ProfileLayer["base"] != LayerFile || cfg.ProfileLayer["r/default"] != "remote:r" {
		t.Fatalf("layers = %v", cfg.ProfileLayer)
	}
	empty, err := LoadStandalone(filepath.Join(dir, "missing.yaml"))
	if err != nil || len(empty.Profiles) != 0 {
		t.Fatalf("a missing file must load empty, got %+v, %v", empty.Profiles, err)
	}
}

func TestHintCommand(t *testing.T) {
	t.Cleanup(func() { HintFlags = "" })
	if got := HintCommand("default", "<profile>"); got != "enver default <profile>" {
		t.Fatalf("HintCommand with one arg = %q", got)
	}
	if got := HintCommand("decrypt"); got != "enver decrypt" {
		t.Fatalf("HintCommand with no args = %q", got)
	}
	if got := HintCommand("x", "p", "--", "cmd sub"); got != "enver x p -- cmd sub" {
		t.Fatalf("HintCommand with several args = %q", got)
	}
	HintFlags = "--file team.yaml"
	if got := HintCommand("default", "<profile>"); got != "enver default --file team.yaml <profile>" {
		t.Fatalf("HintCommand with flags = %q", got)
	}
	if got := HintCommand("encrypt", "p", "--all"); got != "enver encrypt --file team.yaml p --all" {
		t.Fatalf("HintCommand with flags and several args = %q", got)
	}
}

func TestPullCommand(t *testing.T) {
	t.Cleanup(func() { HintFlags = "" })
	if got := PullCommand("claude"); got != "enver pull claude" {
		t.Fatalf("PullCommand = %q", got)
	}
	HintFlags = "--file team.yaml"
	if got := PullCommand("--rm", "base"); got != "enver pull --file team.yaml --rm base" {
		t.Fatalf("PullCommand with flags = %q", got)
	}
}

// TestHintsSpellCommandsInBackticks fails on any format string that renders a
// suggested command with %q: on Windows %q doubles every path separator, the
// defect the backtick hint convention avoids.
func TestHintsSpellCommandsInBackticks(t *testing.T) {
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
				t.Errorf("%s:%d spells a suggested command with %%q; spell it in backticks with %%s", rel, i+1)
			}
		}
	}
}

func TestUnpulledRecords(t *testing.T) {
	dir := t.TempDir()
	old := store.RemotesDir
	store.RemotesDir = func() string { return dir }
	t.Cleanup(func() { store.RemotesDir = old })
	write := func(name, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(store.RemoteContentPath(name)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(store.RemoteContentPath(name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg := Config{Remotes: map[string]RemoteRecord{
		"a": {URL: "https://example.invalid/a.yaml"},
		"b": {URL: "https://example.invalid/b.yaml"},
	}}
	write("a", "profiles:\n  x:\n    env:\n      K: v\nremotes:\n  sub:\n    url: https://example.invalid/sub.yaml\n")

	if got := cfg.UnpulledRecords(); !slices.Equal(got, []string{"a/sub", "b"}) {
		t.Fatalf("UnpulledRecords() = %q, want the nested child before the missing top-level record", got)
	}
	write("a/sub", "profiles:\n  y:\n    env:\n      K: v\n")
	if got := cfg.UnpulledRecords(); !slices.Equal(got, []string{"b"}) {
		t.Fatalf("UnpulledRecords() = %q, want only b", got)
	}
	write("b", "profiles:\n  z:\n    env:\n      K: v\n")
	if got := cfg.UnpulledRecords(); len(got) != 0 {
		t.Fatalf("UnpulledRecords() = %q, want none", got)
	}
}
