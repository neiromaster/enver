//go:build unix

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTrustStoreIsPrivate(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal(trustLocal)
	if m := modeOf(t, filepath.Join(s.home, ".config", "enver", "trust.json")); m != 0o600 {
		t.Fatalf("trust.json mode = %o, want 600", m)
	}
}

// A symlinked ./.enver.yaml is recorded under the real path of its target,
// so trust follows the content wherever the link points.
func TestTrustRecordsTheSymlinkTarget(t *testing.T) {
	s := newSandbox(t)
	target := filepath.Join(s.home, "dotfiles", "project.yaml")
	s.writeFile(target, trustLocal)
	if err := os.Symlink(target, s.localPath()); err != nil {
		t.Fatal(err)
	}
	if r := s.run("allow"); r.ExitCode != 0 {
		t.Fatalf("allow: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	real, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}
	if store := s.readFile(filepath.Join(s.home, ".config", "enver", "trust.json")); !strings.Contains(store, real) {
		t.Fatalf("trust.json must key the target %s:\n%s", real, store)
	}
}
