package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/neiromaster/enver/internal/crypto"
)

// newKeyFile writes a key and its salt at path and returns the key.
func newKeyFile(t *testing.T, path string, seed byte) []byte {
	t.Helper()
	key := make([]byte, crypto.KeySize)
	salt := make([]byte, crypto.SaltSize)
	for i := range key {
		key[i] = seed + byte(i)
	}
	for i := range salt {
		salt[i] = seed + byte(i)
	}
	data, err := crypto.NewKeyCache(salt, key).Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return key
}

// TestKeyStatusFromFlagAndEnv pins the one-line status for the two sources a
// sandbox can guarantee without a key file or a keychain record: --key names
// the flag, ENVER_KEY names the environment and says it cannot encrypt.
func TestKeyStatusFromFlagAndEnv(t *testing.T) {
	s := newSandbox(t)
	keyFile := filepath.Join(t.TempDir(), "key")
	newKeyFile(t, keyFile, 1)

	r := s.run("key", "status", "--key", keyFile)
	if r.ExitCode != 0 || r.Stdout != "key: available (flag), can encrypt\n" || r.Stderr != "" {
		t.Fatalf("key status --key: exit %d, stdout %q, stderr %q", r.ExitCode, r.Stdout, r.Stderr)
	}

	s.env = append(s.env, "ENVER_KEY=AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=")
	r = s.run("key", "status")
	if r.ExitCode != 0 || r.Stdout != "key: available (env), decrypt only\n" || r.Stderr != "" {
		t.Fatalf("key status with ENVER_KEY: exit %d, stdout %q, stderr %q", r.ExitCode, r.Stdout, r.Stderr)
	}
}

// TestKeyExportRedirectedIsQuietAndImportReadsIt pins the pipe form: with
// stdout on a pipe and stderr a buffer, export prints the key file JSON with
// nothing on stderr, and import of that output into another file round-trips
// the key so the second file opens the first file's value.
func TestKeyExportRedirectedIsQuietAndImportReadsIt(t *testing.T) {
	s := newSandbox(t)
	first := filepath.Join(t.TempDir(), "first")
	key := newKeyFile(t, first, 3)

	r := s.run("key", "export", "--key", first)
	if r.ExitCode != 0 || r.Stderr != "" {
		t.Fatalf("key export: exit %d, stderr %q", r.ExitCode, r.Stderr)
	}
	var rec crypto.KeyCache
	if err := json.Unmarshal([]byte(r.Stdout), &rec); err != nil {
		t.Fatalf("export is not the key JSON: %v (%q)", err, r.Stdout)
	}
	if string(rec.Key) != string(key) {
		t.Fatalf("exported key differs from the file's")
	}

	exported := r.Stdout
	// Import onto an existing key refuses without --force.
	r = s.runWithStdin(exported, "key", "import", "--key", first)
	if r.ExitCode == 0 {
		t.Fatalf("import over an existing key must refuse; stdout %q stderr %q", r.Stdout, r.Stderr)
	}
	// Import into a fresh path succeeds when stdin carries the export.
	third := filepath.Join(t.TempDir(), "third")
	r = s.runWithStdin(exported, "key", "import", "--key", third)
	if r.ExitCode != 0 {
		t.Fatalf("key import --key fresh: exit %d, stderr %q", r.ExitCode, r.Stderr)
	}
	r = s.run("key", "status", "--key", third)
	if r.ExitCode != 0 || r.Stdout != "key: available (flag), can encrypt\n" {
		t.Fatalf("status of the imported key: exit %d, stdout %q", r.ExitCode, r.Stdout)
	}
}
