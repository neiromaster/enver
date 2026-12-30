package store

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func perm(t *testing.T, path string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

func skipOnWindows(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits do not apply on Windows")
	}
}

func TestTightenSecretUsesOpenedFile(t *testing.T) {
	skipOnWindows(t)
	dir := t.TempDir()
	path, alias := filepath.Join(dir, "key"), filepath.Join(dir, "alias")
	if err := Write(path, nil, Secret); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil { //nolint:gosec // exercise permission repair
		t.Fatal(err)
	}
	if err := os.Link(path, alias); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := Write(path, nil, Config); err != nil {
		t.Fatal(err)
	}
	if err := TightenSecret(f); err != nil {
		t.Fatal(err)
	}
	if perm(t, alias) != 0o600 || perm(t, path) != 0o644 {
		t.Fatal("permission repair must affect the opened file, not its replacement")
	}
}

// TestWriteNewFilesArePrivate pins the creation modes: a new file is 0600 of
// either kind and a new directory 0700, since config files may carry
// plaintext secrets and the key cache always does.
func TestWriteNewFilesArePrivate(t *testing.T) {
	skipOnWindows(t)
	dir := t.TempDir()
	for _, kind := range []Kind{Config, Secret} {
		path := filepath.Join(dir, "sub", kind.String(), "f.yaml")
		if err := Write(path, []byte("x"), kind); err != nil {
			t.Fatal(err)
		}
		if got := perm(t, path); got != 0o600 {
			t.Errorf("%v: new file mode = %v, want 0600", kind, got)
		}
		if got := perm(t, filepath.Dir(path)); got != 0o700 {
			t.Errorf("%v: new dir mode = %v, want 0700", kind, got)
		}
	}
}

// TestWriteKeepsExistingModes pins that replacing content never changes a
// mode the user chose, except that a secret in a file others can read is
// tightened to 0600.
func TestWriteKeepsExistingModes(t *testing.T) {
	skipOnWindows(t)
	dir := t.TempDir()
	cases := []struct {
		kind       Kind
		start, end os.FileMode
	}{
		{Config, 0o644, 0o644},
		{Config, 0o640, 0o640},
		{Config, 0o600, 0o600},
		{Secret, 0o600, 0o600},
		{Secret, 0o400, 0o400},
		{Secret, 0o644, 0o600},
		{Secret, 0o660, 0o600},
	}
	for _, c := range cases {
		path := filepath.Join(dir, c.kind.String()+c.start.String())
		if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, c.start); err != nil {
			t.Fatal(err)
		}
		if err := Write(path, []byte("new"), c.kind); err != nil {
			t.Fatal(err)
		}
		if got := perm(t, path); got != c.end {
			t.Errorf("%v from %v: mode = %v, want %v", c.kind, c.start, got, c.end)
		}
		if data, _ := os.ReadFile(path); string(data) != "new" {
			t.Errorf("%v from %v: content = %q", c.kind, c.start, data)
		}
	}
}

// TestWriteThroughSymlink pins that a symlinked config (a dotfiles repo
// linking ~/.config/enver/config.yaml) is written at its target and the link
// itself stays a link.
func TestWriteThroughSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "dotfiles", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "config.yaml")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := Write(link, []byte("new"), Config); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the symlink was replaced by a regular file")
	}
	if data, _ := os.ReadFile(target); string(data) != "new" {
		t.Fatalf("target content = %q, want new", data)
	}
}

// TestWriteFailureLeavesOldContent pins atomicity: when the write cannot
// complete, the previous bytes stay and no temp file is left behind.
func TestWriteFailureLeavesOldContent(t *testing.T) {
	skipOnWindows(t)
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil { //nolint:gosec // a read-only dir makes the write fail
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) //nolint:gosec // restore so TempDir cleanup can remove it
	if err := Write(path, []byte("new"), Config); err == nil {
		t.Fatal("write into a read-only directory must fail")
	}
	if data, _ := os.ReadFile(path); string(data) != "old" {
		t.Fatalf("content after a failed write = %q, want old", data)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("a failed write left files behind: %v", entries)
	}
}

func TestWriteIfChangedLeavesEqualContentAlone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")
	if err := WriteIfChanged(path, []byte("same"), Config); err != nil {
		t.Fatal(err)
	}
	before, _ := os.Stat(path)
	if err := os.Chtimes(path, before.ModTime().Add(-3600e9), before.ModTime().Add(-3600e9)); err != nil {
		t.Fatal(err)
	}
	old, _ := os.Stat(path)
	if err := WriteIfChanged(path, []byte("same"), Config); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(path)
	if !after.ModTime().Equal(old.ModTime()) {
		t.Fatal("an unchanged write touched the file")
	}
	if err := WriteIfChanged(path, []byte("changed"), Config); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != "changed" {
		t.Fatalf("content = %q", data)
	}
}

func TestOthersCanRead(t *testing.T) {
	skipOnWindows(t)
	path := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, open := OthersCanRead(path); open {
		t.Fatal("0600 is private")
	}
	if err := os.Chmod(path, 0o644); err != nil { //nolint:gosec // the case under test is a file others can read
		t.Fatal(err)
	}
	if mode, open := OthersCanRead(path); !open || mode != 0o644 {
		t.Fatalf("0644 = %v, %v; want readable by others", mode, open)
	}
	if _, open := OthersCanRead(filepath.Join(t.TempDir(), "missing")); open {
		t.Fatal("a missing file is not readable")
	}
}

func TestPaths(t *testing.T) {
	cfg := t.TempDir() // absolute on every OS; xdg ignores a relative value
	t.Setenv("XDG_CONFIG_HOME", cfg)
	if got, want := GlobalPath(""), filepath.Join(cfg, "enver", "config.yaml"); got != want {
		t.Errorf("GlobalPath = %q, want %q", got, want)
	}
	if got := GlobalPath("x.yaml"); got != "x.yaml" {
		t.Errorf("GlobalPath override = %q", got)
	}
	rs := DefaultRemotes()
	if want := filepath.Join(cfg, "enver", "remotes"); rs.Dir != want || (Remotes{}).Root() != want {
		t.Errorf("DefaultRemotes = %q, zero Root = %q, want %q", rs.Dir, (Remotes{}).Root(), want)
	}
	if got, want := rs.ContentPath("ollama/claude"), filepath.Join(rs.Dir, "ollama", "claude.yaml"); got != want {
		t.Errorf("ContentPath = %q, want %q", got, want)
	}
	if got, want := rs.StatePath("acme"), filepath.Join(rs.Dir, "acme.meta"); got != want {
		t.Errorf("StatePath = %q, want %q", got, want)
	}
	if got := FileRemotes(filepath.Join(cfg, "team.yaml")).Dir; got != filepath.Join(cfg, ".enver", "team.yaml") {
		t.Errorf("FileRemotes = %q", got)
	}
	if got, want := FileStoreDir(filepath.Join("a", "team.yaml")), filepath.Join("a", ".enver", "team.yaml"); got != want {
		t.Errorf("FileStoreDir = %q, want %q", got, want)
	}
	if filepath.Base(LocalPath()) != LocalFilename {
		t.Errorf("LocalPath = %q", LocalPath())
	}
}

// TestRemoteWriteNeverFollowsLinks pins that fetched content cannot be
// steered out of the store by symlinks a cloned repository plants: a link at
// the file is replaced, and a link among the store's directories, or at the
// .enver directory around a per-file store, is refused.
func TestRemoteWriteNeverFollowsLinks(t *testing.T) {
	base := t.TempDir()
	victim := filepath.Join(base, "victim")
	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "proj", ".enver", "team.yaml")
	rs := Remotes{Dir: root}
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}

	link := filepath.Join(root, "llm.yaml")
	if err := os.Symlink(victim, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := rs.Write(link, []byte("fetched")); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(victim); string(data) != "keep" {
		t.Fatalf("remote write followed the link into %s", victim)
	}
	if fi, _ := os.Lstat(link); fi.Mode()&os.ModeSymlink != 0 {
		t.Fatal("the link at the target was not replaced")
	}

	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "acme")); err != nil {
		t.Fatal(err)
	}
	if err := rs.Write(filepath.Join(root, "acme", "x.yaml"), []byte("fetched")); err == nil {
		t.Fatal("a symlinked directory inside the store must be refused")
	}

	enverLinked := filepath.Join(base, "proj2", ".enver")
	if err := os.MkdirAll(filepath.Dir(enverLinked), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, enverLinked); err != nil {
		t.Fatal(err)
	}
	linked := Remotes{Dir: filepath.Join(enverLinked, "team.yaml")}
	if err := linked.Write(filepath.Join(enverLinked, "team.yaml", "r.yaml"), []byte("fetched")); err == nil {
		t.Fatal("a symlinked .enver directory must be refused")
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatalf("content landed outside the store: %v", entries)
	}
}
