package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func trustIn(t *testing.T) Trust {
	t.Helper()
	return Trust{Path: filepath.Join(t.TempDir(), "enver", "trust.json")}
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestTrustStates(t *testing.T) {
	tr := trustIn(t)
	path := filepath.Join(t.TempDir(), ".enver.yaml")
	writeFile(t, path, "a")
	if st, err := tr.Check(path, []byte("a")); err != nil || st != TrustUnknown {
		t.Fatalf("Check before allow = %v, %v; want unknown", st, err)
	}
	if err := tr.Allow(path, []byte("a")); err != nil {
		t.Fatal(err)
	}
	if st, err := tr.Check(path, []byte("a")); err != nil || st != Trusted {
		t.Fatalf("Check after allow = %v, %v; want trusted", st, err)
	}
	if st, err := tr.Check(path, []byte("b")); err != nil || st != TrustChanged {
		t.Fatalf("Check after a change = %v, %v; want changed", st, err)
	}
	removed, err := tr.Deny(path)
	if err != nil || !removed {
		t.Fatalf("Deny = %v, %v", removed, err)
	}
	if st, _ := tr.Check(path, []byte("a")); st != TrustUnknown {
		t.Fatalf("Check after deny = %v, want unknown", st)
	}
	if removed, err := tr.Deny(path); err != nil || removed {
		t.Fatalf("second Deny = %v, %v; want nothing to remove", removed, err)
	}
}

func TestTrustFileShape(t *testing.T) {
	tr := trustIn(t)
	path := filepath.Join(t.TempDir(), ".enver.yaml")
	writeFile(t, path, "a")
	if err := tr.Allow(path, []byte("a")); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(tr.Path)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		V       int `json:"v"`
		Entries map[string]struct {
			SHA256 string `json:"sha256"`
			At     string `json:"at"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	key, _ := TrustKey(path)
	e, ok := doc.Entries[key]
	if doc.V != 1 || !ok || e.SHA256 != "ca978112ca1bbdcafac231b39a23dc4da786eff8147c4e72b9807785afee48bb" || e.At == "" {
		t.Fatalf("trust.json = %s", data)
	}
	if runtime.GOOS != "windows" {
		if m := perm(t, tr.Path); m != 0o600 {
			t.Fatalf("trust.json mode = %o, want 600", m)
		}
	}
}

func TestTrustKeyFollowsSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "real.yaml")
	writeFile(t, target, "a")
	link := filepath.Join(dir, ".enver.yaml")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	got, err := TrustKey(link)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := filepath.EvalSymlinks(target)
	if got != want {
		t.Fatalf("TrustKey(link) = %q, want the target %q", got, want)
	}
	tr := trustIn(t)
	if err := tr.Allow(link, []byte("a")); err != nil {
		t.Fatal(err)
	}
	if st, _ := tr.Check(target, []byte("a")); st != Trusted {
		t.Fatalf("the target must be trusted through its link, got %v", st)
	}
}

func TestTrustPrune(t *testing.T) {
	tr := trustIn(t)
	dir := t.TempDir()
	keep, gone := filepath.Join(dir, "keep.yaml"), filepath.Join(dir, "gone.yaml")
	writeFile(t, keep, "a")
	writeFile(t, gone, "b")
	for _, p := range []string{keep, gone} {
		if err := tr.Allow(p, []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	goneKey, _ := TrustKey(gone)
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	pruned, err := tr.Prune()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(pruned, []string{goneKey}) {
		t.Fatalf("pruned = %v, want %v", pruned, []string{goneKey})
	}
	entries, err := tr.Entries()
	if err != nil {
		t.Fatal(err)
	}
	keepKey, _ := TrustKey(keep)
	if _, ok := entries[keepKey]; !ok || len(entries) != 1 {
		t.Fatalf("entries = %v, want only the existing file", entries)
	}
}

func TestTrustMissingStoreIsEmpty(t *testing.T) {
	entries, err := trustIn(t).Entries()
	if err != nil || len(entries) != 0 {
		t.Fatalf("Entries = %v, %v", entries, err)
	}
}

func TestTrustCorruptStoreIsAnError(t *testing.T) {
	tr := trustIn(t)
	if err := os.MkdirAll(filepath.Dir(tr.Path), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, tr.Path, "{not json")
	if _, err := tr.Entries(); err == nil {
		t.Fatal("a corrupt trust store must not read as empty")
	}
}
