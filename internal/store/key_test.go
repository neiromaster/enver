package store

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/neiromaster/enver/internal/crypto"
)

// TestLoadKeyRejectsInvalidCache pins that LoadKey refuses a file whose
// content does not parse as a key cache.
func TestLoadKeyRejectsInvalidCache(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	for _, data := range []string{"{}", `{"v":1`, `{"v":2}`} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := LoadKey(path); err == nil {
			t.Fatalf("LoadKey accepted %q", data)
		}
	}
}

func TestGenerateKeyRefusesOverwrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "key")
	if err := GenerateKey(path, false); err != nil {
		t.Fatalf("first keygen: %v", err)
	}
	if err := GenerateKey(path, false); err == nil {
		t.Fatal("second keygen without --force should fail")
	}
	if err := GenerateKey(path, true); err != nil {
		t.Fatalf("keygen --force: %v", err)
	}
}

func TestGenerateKeyPermissions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "key")
	if err := GenerateKey(path, false); err != nil {
		t.Fatalf("keygen: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// Windows has no Unix permission bits; os.WriteFile's mode is not preserved.
	if runtime.GOOS != "windows" {
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("key file perm = %o, want 0600", perm)
		}
	}
}

func TestLoadKeyRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "key")
	if err := GenerateKey(path, false); err != nil {
		t.Fatal(err)
	}
	loaded, salt, err := LoadKey(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded) != crypto.KeySize {
		t.Fatalf("loaded key len = %d, want %d", len(loaded), crypto.KeySize)
	}
	if len(salt) != crypto.SaltSize {
		t.Fatalf("loaded salt len = %d, want %d", len(salt), crypto.SaltSize)
	}
	enc, err := crypto.EncryptValue("secret", "K", loaded, salt, crypto.CurrentParams)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := crypto.DecryptValue(enc, "K", loaded); err != nil {
		t.Fatalf("round-trip via loaded key: %v", err)
	}
}

// TestWriteKeyCacheTightensExistingMode pins the key-cache permission
// contract: the cache holds a live AES key, so overwriting an existing file
// must end at 0600 — os.WriteFile applies its mode only at creation and would
// leave a looser pre-existing mode in place.
func TestWriteKeyCacheTightensExistingMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(path, []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	salt := []byte("0123456789abcdef")
	key := make([]byte, crypto.KeySize)
	if err := WriteKeyCache(path, crypto.NewKeyCache(salt, key)); err != nil {
		t.Fatalf("write cache: %v", err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// Windows has no POSIX mode bits — Go maps chmod onto the read-only
	// attribute — so the 0600 contract is a unix-only assertion.
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("key cache mode = %v, want 0600 over a looser existing file", fi.Mode().Perm())
	}
}

func TestKeyCacheRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "key")
	salt := []byte("0123456789abcdef")
	key := make([]byte, crypto.KeySize)
	if err := WriteKeyCache(path, crypto.NewKeyCache(salt, key)); err != nil {
		t.Fatalf("write cache: %v", err)
	}
	got, gotSalt, err := LoadKey(path)
	if err != nil {
		t.Fatalf("load cache: %v", err)
	}
	if !bytes.Equal(got, key) || !bytes.Equal(gotSalt, salt) {
		t.Fatal("cache round-trip mismatch")
	}
}

func TestLoadKeyReadsOldCacheFormat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	old := `{"v":1,"kdf":"argon2id","t":3,"m":65536,"p":4,"salt":"` +
		base64.StdEncoding.EncodeToString(make([]byte, crypto.SaltSize)) +
		`","key":"` + base64.StdEncoding.EncodeToString(make([]byte, crypto.KeySize)) + `"}`
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadKey(path); err != nil {
		t.Fatalf("old cache must load: %v", err)
	}
}

func TestLoadKeyRejectsRawKeyFile(t *testing.T) {
	// Raw base64 key files were the enc:v1 era format; only JSON caches load now.
	rawPath := filepath.Join(t.TempDir(), "raw")
	key := make([]byte, crypto.KeySize)
	if err := os.WriteFile(rawPath, []byte(base64.StdEncoding.EncodeToString(key)), 0o600); err != nil {
		t.Fatalf("write raw: %v", err)
	}
	if _, _, err := LoadKey(rawPath); err == nil {
		t.Fatal("raw base64 key file must not load; want an invalid key cache error")
	}
}
