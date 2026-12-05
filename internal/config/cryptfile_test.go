package config

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/crypto"
)

// writeMixedSaltConfig writes a config whose profile q holds a value encrypted
// under (keyT, saltT) while p is plaintext: the stranded-era layout the
// profile-scoped salt guard must let coexist with encrypting p.
func writeMixedSaltConfig(t *testing.T, keyT, saltT []byte) (path, encT string) {
	t.Helper()
	encT, err := crypto.EncryptValue("old", "K", keyT, saltT, crypto.CurrentParams)
	if err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(t.TempDir(), "config.yaml")
	cfg := "profiles:\n  q:\n    env:\n      OLD: " + encT + "\n  p:\n    env:\n      ~TOKEN: plain\n"
	if err := os.WriteFile(path, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	return path, encT
}

// writeEncryptedFixture writes a config whose profiles p and q each hold one
// enc:v3 value under the same salt: the single-era layout a salt scan reads.
func writeEncryptedFixture(t *testing.T) string {
	t.Helper()
	key := make([]byte, 32)
	salt := []byte("0123456789abcdef")
	encP, err := crypto.EncryptValue("one", "K", key, salt, crypto.CurrentParams)
	if err != nil {
		t.Fatal(err)
	}
	encQ, err := crypto.EncryptValue("two", "K", key, salt, crypto.CurrentParams)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	cfg := "profiles:\n  p:\n    env:\n      ONE: " + encP + "\n  q:\n    env:\n      TWO: " + encQ + "\n"
	if err := os.WriteFile(path, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestScanCryptCollectsFirstSalt(t *testing.T) {
	path := writeEncryptedFixture(t) // two enc:v3 values, one salt

	var salts crypto.SaltScan
	if err := ScanCrypt(path, &salts); err != nil {
		t.Fatalf("ScanCrypt: %v", err)
	}
	if !salts.Found() {
		t.Fatal("ScanCrypt found no salt in an encrypted fixture")
	}
	salt, params, sample := salts.Result()
	if len(salt) == 0 || sample.Value == "" || params.Time == 0 || params.Memory == 0 || params.Threads == 0 {
		t.Fatalf("Result = %v, %v, %q", salt, params, sample)
	}
}

func TestEncryptFileSaltGuardScopedToWrittenProfiles(t *testing.T) {
	keyT := make([]byte, 32)
	keyA := make([]byte, 32)
	keyA[0] = 1
	saltT := []byte("aaaaaaaaaaaaaaaa")
	saltA := []byte("bbbbbbbbbbbbbbbb")

	// Encrypting the plaintext profile beside a stranded one succeeds.
	path, encT := writeMixedSaltConfig(t, keyT, saltT)
	n, err := EncryptFile(path, keyA, saltA, "p", false)
	if err != nil || n != 1 {
		t.Fatalf("scoped encrypt: n=%d err=%v, want 1/nil", n, err)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), encT) {
		t.Fatal("stranded value in the unwritten profile must be left untouched")
	}
	dn, err := DecryptFile(path, keyA, "p")
	if err != nil || dn != 1 {
		t.Fatalf("decrypt p with the run key: n=%d err=%v, want 1/nil", dn, err)
	}
	data, _ = os.ReadFile(path)
	if !strings.Contains(string(data), encT) {
		t.Fatal("decrypting p must not touch the stranded profile")
	}

	// File-wide and stranded-profile runs still refuse the different salt.
	for _, profile := range []string{"", "q"} {
		path, _ = writeMixedSaltConfig(t, keyT, saltT)
		n, err = EncryptFile(path, keyA, saltA, profile, false)
		if err == nil || !strings.Contains(err.Error(), "different key") {
			t.Fatalf("encrypt profile %q over a different salt: err=%v, want refusal", profile, err)
		}
		if n != 0 {
			t.Fatalf("profile %q: n = %d, want 0 (nothing written on refusal)", profile, n)
		}
		data, _ = os.ReadFile(path)
		if strings.Count(string(data), "enc:v4:") != 1 {
			t.Fatalf("profile %q: refused run must leave the file untouched", profile)
		}
	}
}

func TestEncryptFileRejectsUnreadableOutsideWrittenProfile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	cfg := "profiles:\n  q:\n    env:\n      OLD: enc:v2:YWJj\n  p:\n    env:\n      TOKEN: plain\n"
	if err := os.WriteFile(path, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	salt := make([]byte, 16)
	n, err := EncryptFile(path, key, salt, "p", false)
	if err == nil || !strings.Contains(err.Error(), "unsupported encrypted value") {
		t.Fatalf("err = %v, want unsupported encrypted value (unreadable values fail file-wide)", err)
	}
	if n != 0 {
		t.Fatalf("n = %d, want 0", n)
	}
}

// TestEncryptFileJoinsFileWideSameSaltEra pins the era rule: when the written
// profile holds no encrypted values but the file carries same-salt values in
// another profile, new values join their KDF-parameter era. Same salt with
// different params derives a different key, so stamping CurrentParams beside
// an older era would leave a file no single passphrase recovers.
func TestEncryptFileJoinsFileWideSameSaltEra(t *testing.T) {
	key := make([]byte, 32)
	salt := []byte("aaaaaaaaaaaaaaaa")
	old := crypto.Argon2Params{Time: 2, Memory: 16 * 1024, Threads: 1}
	enc, err := crypto.EncryptValue("old", "K", key, salt, old)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	cfg := "profiles:\n  q:\n    env:\n      OLD: " + enc + "\n  p:\n    env:\n      ~TOKEN: plain\n"
	if err := os.WriteFile(path, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	if n, err := EncryptFile(path, key, salt, "p", false); err != nil || n != 1 {
		t.Fatalf("encrypt p: n=%d err=%v, want 1/nil", n, err)
	}
	prof, _, _, err := ReadProfile(path, "p")
	if err != nil {
		t.Fatal(err)
	}
	gotSalt, gotParams, err := crypto.SaltFromValue(prof.Env["TOKEN"])
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotSalt, salt) || gotParams != old {
		t.Fatalf("TOKEN era = %v (salt match %t), want the file's era %v", gotParams, bytes.Equal(gotSalt, salt), old)
	}
	if _, _, _, err := FirstSaltAndSample(path); err != nil {
		t.Fatalf("file must stay one era for passphrase recovery: %v", err)
	}
}

// TestDecryptFileTightensFileMode pins the plaintext-permission contract: the
// decrypted document holds live secrets, so the write that produces it must
// leave the file 0600 — os.WriteFile alone keeps whatever looser mode an
// existing file already carried.
func TestDecryptFileTightensFileMode(t *testing.T) {
	key := make([]byte, 32)
	salt := []byte("aaaaaaaaaaaaaaaa")
	enc, err := crypto.EncryptValue("v", "TOKEN", key, salt, crypto.CurrentParams)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("profiles:\n  p:\n    env:\n      TOKEN: "+enc+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if n, err := DecryptFile(path, key, ""); err != nil || n != 1 {
		t.Fatalf("decrypt: n=%d err=%v, want 1/nil", n, err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// Windows has no POSIX mode bits — Go maps chmod onto the read-only
	// attribute — so the 0600 contract is a unix-only assertion.
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode after decrypt = %v, want 0600", fi.Mode().Perm())
	}
}

// TestDecryptFileWrongKeyActionableError pins the pre-verify contract: a key
// that cannot read the target profile's values fails once, naming the
// recovery path, instead of a per-value wrong-key error mid-run. The advised
// remedy must be executable even when a stale key cache blocks plain decrypt —
// keygen --force with the original passphrase installs the matching key.
func TestDecryptFileWrongKeyActionableError(t *testing.T) {
	keyA := make([]byte, 32)
	keyB := make([]byte, 32)
	keyB[0] = 1
	salt := []byte("aaaaaaaaaaaaaaaa")
	enc, err := crypto.EncryptValue("v", "K", keyA, salt, crypto.CurrentParams)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("profiles:\n  p:\n    env:\n      TOKEN: "+enc+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = DecryptFile(path, keyB, "")
	if err == nil || !strings.Contains(err.Error(), "keygen --force") {
		t.Fatalf("err = %v, want wrong-key error naming the keygen --force remedy", err)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), enc) {
		t.Fatal("a refused decrypt must not rewrite the file")
	}
}

func TestCryptPathsRejectNonMappingProfiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("profiles: [a]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	salt := make([]byte, 16)
	if _, err := EncryptFile(path, key, salt, "", true); err == nil || !strings.Contains(err.Error(), "profiles is not a mapping") {
		t.Fatalf("encrypt: err=%v, want profiles-not-mapping", err)
	}
	if _, err := DecryptFile(path, key, ""); err == nil || !strings.Contains(err.Error(), "profiles is not a mapping") {
		t.Fatalf("decrypt: err=%v, want profiles-not-mapping", err)
	}
	if _, _, _, err := FirstSaltAndSample(path); err == nil || !strings.Contains(err.Error(), "cannot unmarshal") {
		t.Fatalf("salt scan: err=%v, want the load-based unmarshal error", err)
	}
}

func TestDecryptFileEmptyConfigYieldsZero(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	n, err := DecryptFile(path, []byte("irrelevant"), "")
	if err != nil || n != 0 {
		t.Fatalf("DecryptFile on empty config = %d, %v; want 0, nil", n, err)
	}
	assertFileUnwritten(t, path)
}

func TestEncryptFileEmptyConfigYieldsZero(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	n, err := EncryptFile(path, key, make([]byte, 16), "", true)
	if err != nil || n != 0 {
		t.Fatalf("EncryptFile on empty config = %d, %v; want 0, nil", n, err)
	}
	assertFileUnwritten(t, path)
}

// TestCryptPathsAbsentConfigYieldsZero pins the read-only no-op: crypt paths
// treat a missing config as empty and leave it missing rather than materialize
// an empty file as a side effect.
func TestCryptPathsAbsentConfigYieldsZero(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	key := make([]byte, 32)
	salt := make([]byte, 16)
	n, err := EncryptFile(path, key, salt, "", true)
	if err != nil || n != 0 {
		t.Fatalf("EncryptFile on absent config = %d, %v; want 0, nil", n, err)
	}
	n, err = DecryptFile(path, key, "")
	if err != nil || n != 0 {
		t.Fatalf("DecryptFile on absent config = %d, %v; want 0, nil", n, err)
	}
	if _, serr := os.Stat(path); !os.IsNotExist(serr) {
		t.Fatalf("absent config must stay absent, stat err = %v", serr)
	}
}

// TestCryptPathsNamedProfileOnProfilelessConfigErrors pins the loud typo
// guard on sources with no profiles at all: an absent or empty config cannot
// satisfy a named filter, so both crypt paths report it instead of returning
// a silent zero-value success.
func TestCryptPathsNamedProfileOnProfilelessConfigErrors(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content []byte
	}{
		{"absent", nil},
		{"empty", []byte("")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if tc.content != nil {
				if err := os.WriteFile(path, tc.content, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			key := make([]byte, 32)
			n, err := EncryptFile(path, key, make([]byte, 16), "a", false)
			if err == nil || !strings.Contains(err.Error(), `profile "a" not found`) {
				t.Fatalf("encrypt: n=%d err=%v, want not found", n, err)
			}
			n, err = DecryptFile(path, key, "a")
			if err == nil || !strings.Contains(err.Error(), `profile "a" not found`) {
				t.Fatalf("decrypt: n=%d err=%v, want not found", n, err)
			}
		})
	}
}

func assertFileUnwritten(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil || len(data) != 0 {
		t.Fatalf("config must stay empty after a zero-value pass, got %d bytes (read err %v)", len(data), err)
	}
}

func TestFirstSaltAndSampleEmptyConfigHasNoSalt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	salt, _, sample, err := FirstSaltAndSample(path)
	if err != nil || salt != nil || sample != (crypto.Sample{}) {
		t.Fatalf("FirstSaltAndSample on empty config = %v, %q, %v; want no salt, no error", salt, sample, err)
	}
}

func TestCryptPathsErrorOnMissingProfile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	cfg := "profiles:\n  a:\n    env:\n      K: v\n"
	if err := os.WriteFile(path, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	salt := make([]byte, 16)
	n, err := EncryptFile(path, key, salt, "nosuch", false)
	if err == nil || !strings.Contains(err.Error(), `profile "nosuch" not found`) {
		t.Fatalf("encrypt: n=%d err=%v, want not found", n, err)
	}
	n, err = DecryptFile(path, key, "nosuch")
	if err == nil || !strings.Contains(err.Error(), `profile "nosuch" not found`) {
		t.Fatalf("decrypt: n=%d err=%v, want not found", n, err)
	}
}

// legacyV3 is an enc:v3 value of "s3cret" under legacyTestKey: the older
// format binds no key name, so it reads under any.
const legacyV3 = "enc:v3:argon2id:1:8:1:MDEyMzQ1Njc4OWFiY2RlZgAAAAAAAAAAAAAAAH2P1qzQWBVc8e0kGquSH9SP1VpTdBQ="

func legacyTestKey() []byte {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	return key
}

func TestUpgradeFile(t *testing.T) {
	key := legacyTestKey()
	current, err := crypto.EncryptValue("kept", "NEW", key, []byte("0123456789abcdef"), crypto.Argon2Params{Time: 1, Memory: 8, Threads: 1})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	body := "profiles:\n  p:\n    env:\n      # why\n      ~DB_PASS: " + legacyV3 + "\n      NEW: " + current + "\n      PLAIN: x\n  q:\n    env:\n      OTHER: " + legacyV3 + "\n"
	if err := os.WriteFile(path, []byte(body), 0o640); err != nil {
		t.Fatal(err)
	}
	n, err := UpgradeFile(path, key, "p")
	if err != nil || n != 1 {
		t.Fatalf("upgrade p: n=%d err=%v, want 1/nil", n, err)
	}
	c, err := LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	up := c.Profiles["p"].Env["DB_PASS"]
	if crypto.IsLegacy(up) || !crypto.IsEncrypted(up) {
		t.Fatalf("DB_PASS = %.7s, want enc:v4", up)
	}
	if plain, err := crypto.DecryptValue(up, "DB_PASS", key); err != nil || plain != "s3cret" {
		t.Fatalf("upgraded DB_PASS decrypts to %q, %v", plain, err)
	}
	if c.Profiles["p"].Env["NEW"] != current || c.Profiles["p"].Env["PLAIN"] != "x" {
		t.Fatal("current and plaintext values must stay as they are")
	}
	if c.Profiles["q"].Env["OTHER"] != legacyV3 {
		t.Fatal("a profile outside the filter must stay as it is")
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "# why") || !strings.Contains(string(data), "~DB_PASS: enc:v4:") {
		t.Fatalf("the comment and the mark must survive:\n%s", data)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o640 {
			t.Fatalf("mode = %v, want 0640 kept", fi.Mode().Perm())
		}
	}
	if n, err := UpgradeFile(path, key, ""); err != nil || n != 1 {
		t.Fatalf("upgrade all: n=%d err=%v, want 1/nil", n, err)
	}
	if n, err := UpgradeFile(path, key, ""); err != nil || n != 0 {
		t.Fatalf("a second upgrade: n=%d err=%v, want 0/nil", n, err)
	}
	if _, err := UpgradeFile(path, key, "nope"); err == nil {
		t.Fatal("an unknown profile must fail")
	}
}

func TestUpgradeFileWrongKeyLeavesTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	body := "profiles:\n  p:\n    env:\n      DB_PASS: " + legacyV3 + "\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := UpgradeFile(path, make([]byte, 32), ""); err == nil || !strings.Contains(err.Error(), "DB_PASS") {
		t.Fatalf("a wrong key must fail naming the key: %v", err)
	}
	if data, _ := os.ReadFile(path); string(data) != body {
		t.Fatal("a failed upgrade must leave the file untouched")
	}
}

func TestLoadStackWarnsOnceAboutLegacyValues(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	path := filepath.Join(dir, "config.yaml")
	body := "profiles:\n  p:\n    env:\n      A: " + legacyV3 + "\n  q:\n    env:\n      B: " + legacyV3 + "\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	view, err := LoadStack(path, false, "")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, w := range view.Warnings {
		if strings.Contains(w, "enc:v3 values found") && strings.Contains(w, "enver encrypt --upgrade") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("want one upgrade warning, got %q", view.Warnings)
	}
}
