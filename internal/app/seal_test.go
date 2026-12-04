package app

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/store"
)

type sealFixture struct {
	dir    string
	source string
	opts   Options
}

// newSealFixture isolates the global config and points --file at team.yaml in
// a temp dir, with the file's own store redirected the way applyFile does.
func newSealFixture(t *testing.T, source string) *sealFixture {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	source0 := filepath.Join(dir, "team.yaml")
	if err := os.WriteFile(source0, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	old := store.RemotesDir
	store.RemotesDir = func() string { return store.FileStoreDir(source0) }
	t.Cleanup(func() { store.RemotesDir = old })
	oldFlags := config.HintFlags
	config.HintFlags = "--file team.yaml"
	t.Cleanup(func() { config.HintFlags = oldFlags })
	return &sealFixture{dir: dir, source: source0, opts: Options{FilePath: source0}}
}

func (f *sealFixture) store(t *testing.T, name, body string) {
	t.Helper()
	if err := config.WriteRemoteContent(name, []byte(body)); err != nil {
		t.Fatal(err)
	}
}

const sealLLM = "profiles:\n  base:\n    env:\n      OTHER: keep\n"

func TestSealRefusesUnpulledRecord(t *testing.T) {
	f := newSealFixture(t, "remotes:\n  llm:\n    url: https://example.invalid/llm.yaml\nprofiles:\n  team/base:\n    env:\n      K: v\n")
	_, err := Seal(f.opts, filepath.Join(f.dir, "sealed.yaml"), false)
	if err == nil || !strings.Contains(err.Error(), `no pulled content for "llm"`) || !strings.Contains(err.Error(), "enver pull --file team.yaml") {
		t.Fatalf("err = %v, want the unpulled refusal naming the pull", err)
	}
	f.store(t, "llm", sealLLM)
	if _, err := Seal(f.opts, filepath.Join(f.dir, "sealed.yaml"), false); err != nil {
		t.Fatalf("with the record pulled: %v", err)
	}
}

func TestSealRefusesExistingTargetWithoutForce(t *testing.T) {
	f := newSealFixture(t, "remotes:\n  llm:\n    url: https://example.invalid/llm.yaml\n")
	f.store(t, "llm", sealLLM)
	out := filepath.Join(f.dir, "sealed.yaml")
	if err := os.WriteFile(out, []byte("profiles: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Seal(f.opts, out, false)
	if err == nil || !strings.Contains(err.Error(), "sealed.yaml exists; pass --force to overwrite it, which discards hand edits") {
		t.Fatalf("err = %v, want the overwrite refusal", err)
	}
	if data, _ := os.ReadFile(out); string(data) != "profiles: {}\n" {
		t.Fatalf("the target was touched without --force:\n%s", data)
	}
	if _, err := Seal(f.opts, out, true); err != nil {
		t.Fatalf("--force must overwrite: %v", err)
	}
	if data, _ := os.ReadFile(out); !strings.Contains(string(data), "profiles:") || strings.Contains(string(data), "profiles: {}") {
		t.Fatalf("--force did not replace the target:\n%s", data)
	}
}

func TestSealRefusesOutEqualToSource(t *testing.T) {
	f := newSealFixture(t, "profiles:\n  p:\n    env:\n      K: v\n")
	if _, err := Seal(f.opts, f.source, true); err == nil || !strings.Contains(err.Error(), "--out must differ from --file") {
		t.Fatalf("err = %v, want the same-file refusal", err)
	}
	if _, err := Seal(f.opts, "", true); err == nil || !strings.Contains(err.Error(), "--out is required") {
		t.Fatalf("err = %v, want the missing --out refusal", err)
	}
	if _, err := Seal(Options{}, "x.yaml", true); err == nil || !strings.Contains(err.Error(), "seal works on one config file; pass --file") {
		t.Fatalf("err = %v, want the --file refusal", err)
	}
}

func TestSealRefusesSameFileUnderOtherNames(t *testing.T) {
	source := "remotes:\n  llm:\n    url: https://example.invalid/llm.yaml\nprofiles:\n  p:\n    env:\n      K: v\n"
	f := newSealFixture(t, source)
	f.store(t, "llm", sealLLM)
	t.Run("case variant", func(t *testing.T) {
		variant := filepath.Join(f.dir, strings.ToUpper(filepath.Base(f.source)))
		if _, err := os.Stat(variant); err != nil {
			t.Skip("case-sensitive filesystem")
		}
		if _, err := Seal(f.opts, variant, true); err == nil || !strings.Contains(err.Error(), "--out must differ from --file") {
			t.Fatalf("err = %v, want the same-file refusal", err)
		}
		if data, err := os.ReadFile(f.source); err != nil || string(data) != source {
			t.Fatalf("the source was overwritten:\n%s (%v)", data, err)
		}
	})
	t.Run("symlink", func(t *testing.T) {
		link := filepath.Join(f.dir, "linked.yaml")
		if err := os.Symlink(f.source, link); err != nil {
			t.Skipf("os.Symlink: %v", err)
		}
		if _, err := Seal(f.opts, link, true); err == nil || !strings.Contains(err.Error(), "--out must differ from --file") {
			t.Fatalf("err = %v, want the same-file refusal", err)
		}
		if data, err := os.ReadFile(f.source); err != nil || string(data) != source {
			t.Fatalf("the source was overwritten:\n%s (%v)", data, err)
		}
	})
}

func TestSealRefusesDirectoryTarget(t *testing.T) {
	f := newSealFixture(t, "remotes:\n  llm:\n    url: https://example.invalid/llm.yaml\nprofiles:\n  p:\n    env:\n      K: v\n")
	f.store(t, "llm", sealLLM)
	target := filepath.Join(f.dir, "sealed.yaml")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	before := dirNames(t, f.dir)
	for _, force := range []bool{false, true} {
		_, err := Seal(f.opts, target, force)
		if err == nil || !strings.Contains(err.Error(), "sealed.yaml is a directory; --out must name a file") {
			t.Fatalf("force=%v: err = %v, want the directory refusal", force, err)
		}
	}
	if fi, err := os.Stat(target); err != nil || !fi.IsDir() {
		t.Fatalf("target = %v, %v; want the directory left standing", fi, err)
	}
	if after := dirNames(t, f.dir); !slices.Equal(before, after) {
		t.Fatalf("dir listing changed: before %v, after %v", before, after)
	}
}

func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	slices.Sort(names)
	return names
}

func TestSealWritesHeaderAndSummary(t *testing.T) {
	f := newSealFixture(t, "remotes:\n  llm:\n    url: https://example.invalid/llm.yaml\n  plain:\n    url: https://example.invalid/plain.yaml\nprofiles:\n  team/base:\n    env:\n      K: v\n")
	f.store(t, "llm", sealLLM)
	f.store(t, "plain", "profiles:\n  solo:\n    env:\n      S: \"1\"\n")
	if err := config.WriteRemoteState("llm", config.RemoteState{URL: "https://example.invalid/llm.yaml", Commit: "abc123"}); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(f.dir, "sub", "sealed.yaml")
	line, err := Seal(f.opts, out, false)
	if err != nil {
		t.Fatal(err)
	}
	if want := "✓ sealed 3 profiles from " + f.source + " to " + out + "\n"; line != want {
		t.Fatalf("line = %q, want %q", line, want)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), "# sealed from team.yaml\n") {
		t.Fatalf("the header must open the file:\n%s", data)
	}
	for _, want := range []string{
		"# llm: https://example.invalid/llm.yaml (commit abc123)\n",
		"# plain: https://example.invalid/plain.yaml\n",
	} {
		if !strings.Contains(string(data), want) {
			t.Errorf("header lacks %q:\n%s", want, data)
		}
	}
}

func TestSealKeepsTargetModeAndSealsEmpty(t *testing.T) {
	f := newSealFixture(t, "profiles:\n  p:\n    env:\n      K: v\n")
	out := filepath.Join(f.dir, "sealed.yaml")
	if err := os.WriteFile(out, []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Seal(f.opts, out, true); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(out); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("mode = %v, %v; want the existing target's 0600 kept", fi.Mode().Perm(), err)
		}
	}
	empty := newSealFixture(t, "")
	line, err := Seal(empty.opts, filepath.Join(empty.dir, "sealed.yaml"), false)
	if err != nil || line != "✓ sealed 0 profiles from "+empty.source+" to "+filepath.Join(empty.dir, "sealed.yaml")+"\n" {
		t.Fatalf("empty view: line %q, err %v", line, err)
	}
}
