package store

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestRemoteWriteRefusesJunction pins the Windows twin of the symlink guard:
// a directory junction inside the store redirects writes like a symlink, and
// Go reports it as an irregular file rather than a link.
func TestRemoteWriteRefusesJunction(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "proj", ".enver", "team.yaml")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	junction := filepath.Join(root, "acme")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", junction, outside).CombinedOutput(); err != nil {
		t.Skipf("cannot create a junction: %v: %s", err, out)
	}
	old := RemotesDir
	RemotesDir = func() string { return root }
	t.Cleanup(func() { RemotesDir = old })

	if err := Write(filepath.Join(junction, "x.yaml"), []byte("fetched"), Remote); err == nil {
		t.Fatal("a junction inside the store must be refused")
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatalf("content landed outside the store: %v", entries)
	}
}
