package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/keys"
	"github.com/neiromaster/enver/internal/store"
)

// memKeychain is the in-memory keychain the command tests hand the CLI, so
// keychain scenarios run hermetically on every platform without a real store.
type memKeychain struct {
	available bool
	record    string
	hasRecord bool
	getErr    error
	gets      int
	sets      int
	dels      int
}

func (c *memKeychain) Available() bool { return c.available }

func (c *memKeychain) Get() (string, error) {
	c.gets++
	if c.getErr != nil {
		return "", c.getErr
	}
	if !c.hasRecord {
		return "", keys.ErrNotFound
	}
	return c.record, nil
}

func (c *memKeychain) Set(record string) error {
	c.sets++
	c.record, c.hasRecord = record, true
	return nil
}

func (c *memKeychain) Delete() error {
	c.dels++
	c.record, c.hasRecord = "", false
	return nil
}

func keyRecord(t *testing.T, salt, key []byte) string {
	t.Helper()
	data, err := crypto.NewKeyCache(salt, key).Marshal()
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func keyPair(seed byte) (key, salt []byte) {
	return bytes.Repeat([]byte{seed}, crypto.KeySize), bytes.Repeat([]byte{seed + 1}, crypto.SaltSize)
}

// newKeyCLI isolates one machine: fresh config home, fresh cwd, no ENVER_KEY,
// and the given keychain.
func newKeyCLI(t *testing.T, chain keys.Keychain) (*cli, string) {
	t.Helper()
	en := newCLI()
	en.saveGlobalFlags(t)
	en.keychain = chain
	cfgHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	t.Setenv("ENVER_KEY", "")
	chdirTemp(t)
	return en, cfgHome
}

// runKey executes a command in-process with separate stdout, stderr and stdin.
func runKey(t *testing.T, en *cli, stdin string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	en.saveGlobalFlags(t)
	var out, errOut bytes.Buffer
	en.rootCmd.SetArgs(args)
	en.rootCmd.SetOut(&out)
	en.rootCmd.SetErr(&errOut)
	en.rootCmd.SetIn(strings.NewReader(stdin))
	t.Cleanup(func() {
		en.rootCmd.SetArgs(nil)
		en.rootCmd.SetOut(nil)
		en.rootCmd.SetErr(nil)
		en.rootCmd.SetIn(nil)
	})
	err = en.rootCmd.Execute()
	return out.String(), errOut.String(), err
}

// encryptedConfig writes a global config holding one value sealed under key.
func encryptedConfig(t *testing.T, key, salt []byte, value string) {
	t.Helper()
	enc, err := crypto.EncryptValue(value, "TOKEN", key, salt, crypto.CurrentParams)
	if err != nil {
		t.Fatal(err)
	}
	path := store.GlobalPath("")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("profiles:\n  p:\n    env:\n      TOKEN: "+enc+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertKeyFile(t *testing.T, path string, wantKey, wantSalt []byte) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("key file: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("key file mode = %04o, want 0600", info.Mode().Perm())
	}
	key, salt, err := store.LoadKey(path)
	if err != nil {
		t.Fatalf("load key file: %v", err)
	}
	if !bytes.Equal(key, wantKey) || !bytes.Equal(salt, wantSalt) {
		t.Fatal("key file has the wrong key or salt")
	}
}

// key status: no key anywhere.
func TestKeyStatusNone(t *testing.T) {
	en, _ := newKeyCLI(t, &memKeychain{})
	out, _, err := runKey(t, en, "", "key", "status")
	if err != nil {
		t.Fatalf("key status: %v", err)
	}
	if got, want := strings.TrimSpace(out), "key: none (run enver keygen)"; got != want {
		t.Fatalf("status = %q, want %q", got, want)
	}
}

// key status: the key file resolves and can encrypt.
func TestKeyStatusFile(t *testing.T) {
	en, _ := newKeyCLI(t, &memKeychain{})
	key, salt := keyPair(1)
	if err := store.WriteKeyCache(store.KeyPath(), crypto.NewKeyCache(salt, key)); err != nil {
		t.Fatal(err)
	}
	out, _, err := runKey(t, en, "", "key", "status")
	if err != nil {
		t.Fatalf("key status: %v", err)
	}
	if got, want := strings.TrimSpace(out), "key: available (file), can encrypt"; got != want {
		t.Fatalf("status = %q, want %q", got, want)
	}
}

// key status: ENVER_KEY resolves, decrypt only.
func TestKeyStatusEnv(t *testing.T) {
	en, _ := newKeyCLI(t, &memKeychain{})
	key, _ := keyPair(2)
	t.Setenv("ENVER_KEY", crypto.EncodeKey(key))
	out, _, err := runKey(t, en, "", "key", "status")
	if err != nil {
		t.Fatalf("key status: %v", err)
	}
	if got, want := strings.TrimSpace(out), "key: available (env), decrypt only"; got != want {
		t.Fatalf("status = %q, want %q", got, want)
	}
}

// key status with --key names the flag as the source.
func TestKeyStatusFlag(t *testing.T) {
	en, _ := newKeyCLI(t, &memKeychain{})
	key, salt := keyPair(3)
	path := filepath.Join(t.TempDir(), "custom-key")
	if err := store.WriteKeyCache(path, crypto.NewKeyCache(salt, key)); err != nil {
		t.Fatal(err)
	}
	out, _, err := runKey(t, en, "", "key", "status", "--key", path)
	if err != nil {
		t.Fatalf("key status: %v", err)
	}
	if got, want := strings.TrimSpace(out), "key: available (flag), can encrypt"; got != want {
		t.Fatalf("status = %q, want %q", got, want)
	}
}

// key status: a key in the keychain wins over the file, and the file is not
// read at all (it would fail to parse).
func TestKeyStatusKeychainWinsWithoutReadingFile(t *testing.T) {
	key, salt := keyPair(4)
	chain := &memKeychain{available: true, record: keyRecord(t, salt, key), hasRecord: true}
	en, _ := newKeyCLI(t, chain)
	if err := store.WriteKeyCache(store.KeyPath(), crypto.NewKeyCache(salt, key)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.KeyPath(), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, err := runKey(t, en, "", "key", "status")
	if err != nil {
		t.Fatalf("key status: %v", err)
	}
	if got, want := strings.TrimSpace(out), "key: available (keychain), can encrypt"; got != want {
		t.Fatalf("status = %q, want %q", got, want)
	}
}

// key move to an unavailable keychain is a key-class refusal, and the key
// file stays where it was.
func TestKeyMoveToUnavailableKeychain(t *testing.T) {
	key, salt := keyPair(5)
	en, _ := newKeyCLI(t, &memKeychain{available: false})
	if err := store.WriteKeyCache(store.KeyPath(), crypto.NewKeyCache(salt, key)); err != nil {
		t.Fatal(err)
	}
	_, _, err := runKey(t, en, "", "key", "move", "--to", "keychain")
	if err == nil {
		t.Fatal("moving to an unavailable keychain must fail")
	}
	if apperr.CodeOf(err) != apperr.Key {
		t.Fatalf("class = %d, want key", apperr.CodeOf(err))
	}
	if got, want := err.Error(), "the keychain is not available on this machine"; got != want {
		t.Fatalf("error = %q, want %q", got, want)
	}
	assertKeyFile(t, store.KeyPath(), key, salt)
}

// key move to the keychain and back: the key lives in one storage at a time,
// the file is 0600 when it returns, and the values still decrypt.
func TestKeyMoveRoundTrip(t *testing.T) {
	key, salt := keyPair(6)
	chain := &memKeychain{available: true}
	en, _ := newKeyCLI(t, chain)
	if err := store.WriteKeyCache(store.KeyPath(), crypto.NewKeyCache(salt, key)); err != nil {
		t.Fatal(err)
	}
	encryptedConfig(t, key, salt, "plain-secret")

	out, _, err := runKey(t, en, "", "key", "move", "--to", "keychain")
	if err != nil {
		t.Fatalf("move to keychain: %v", err)
	}
	if !strings.Contains(out, "keychain") {
		t.Fatalf("move output = %q, want it to name the keychain", out)
	}
	if _, err := os.Stat(store.KeyPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("after moving to the keychain the key file must be gone (stat: %v)", err)
	}
	if !chain.hasRecord {
		t.Fatal("the keychain must hold the moved key")
	}
	parsed, err := crypto.ParseKeyCache([]byte(chain.record))
	if err != nil || !bytes.Equal(parsed.Key, key) || !bytes.Equal(parsed.Salt, salt) {
		t.Fatalf("keychain record = %+v (%v), want the moved key", parsed, err)
	}

	if out, _, err := runKey(t, en, "", "show", "p", "--no-mask"); err != nil || !strings.Contains(out, "TOKEN=plain-secret") {
		t.Fatalf("show with the key in the keychain = %q (%v), want the plaintext", out, err)
	}

	out, _, err = runKey(t, en, "", "key", "move", "--to", "file")
	if err != nil {
		t.Fatalf("move to file: %v", err)
	}
	if !strings.Contains(out, store.KeyPath()) {
		t.Fatalf("move output = %q, want it to name the key file", out)
	}
	if chain.hasRecord {
		t.Fatal("after moving to the file the keychain record must be gone")
	}
	assertKeyFile(t, store.KeyPath(), key, salt)

	if out, _, err := runKey(t, en, "", "show", "p", "--no-mask"); err != nil || !strings.Contains(out, "TOKEN=plain-secret") {
		t.Fatalf("show with the key back in the file = %q (%v), want the plaintext", out, err)
	}
}

// key move --to file from the keychain writes the file 0600 and clears the
// keychain record.
func TestKeyMoveKeychainToFile(t *testing.T) {
	key, salt := keyPair(7)
	chain := &memKeychain{available: true, record: keyRecord(t, salt, key), hasRecord: true}
	en, _ := newKeyCLI(t, chain)

	if _, _, err := runKey(t, en, "", "key", "move", "--to", "file"); err != nil {
		t.Fatalf("move to file: %v", err)
	}
	if chain.hasRecord || chain.dels != 1 {
		t.Fatalf("keychain record must be deleted after the move (has=%v dels=%d)", chain.hasRecord, chain.dels)
	}
	assertKeyFile(t, store.KeyPath(), key, salt)
}

// key move --to file refuses to replace a different key already in the file,
// and --force replaces it and clears the keychain.
func TestKeyMoveRefusesToReplaceDifferentFileKey(t *testing.T) {
	chainKey, chainSalt := keyPair(8)
	fileKey, fileSalt := keyPair(10)
	chain := &memKeychain{available: true, record: keyRecord(t, chainSalt, chainKey), hasRecord: true}
	en, _ := newKeyCLI(t, chain)
	if err := store.WriteKeyCache(store.KeyPath(), crypto.NewKeyCache(fileSalt, fileKey)); err != nil {
		t.Fatal(err)
	}

	_, _, err := runKey(t, en, "", "key", "move", "--to", "file")
	if err == nil {
		t.Fatal("moving over a different key without --force must fail")
	}
	want := fmt.Sprintf("a different key is already stored at %s; pass --force to replace it", store.KeyPath())
	if err.Error() != want {
		t.Fatalf("error = %q, want %q", err.Error(), want)
	}
	if apperr.CodeOf(err) != apperr.Key {
		t.Fatalf("class = %d, want key", apperr.CodeOf(err))
	}
	assertKeyFile(t, store.KeyPath(), fileKey, fileSalt)
	if !chain.hasRecord {
		t.Fatal("a refused move must leave the keychain alone")
	}

	if _, _, err := runKey(t, en, "", "key", "move", "--to", "file", "--force"); err != nil {
		t.Fatalf("move --force: %v", err)
	}
	assertKeyFile(t, store.KeyPath(), chainKey, chainSalt)
	if chain.hasRecord {
		t.Fatal("--force move must clear the source keychain record")
	}
}

// key move with no key anywhere names the missing key.
func TestKeyMoveWithoutKeyFails(t *testing.T) {
	en, _ := newKeyCLI(t, &memKeychain{})
	_, _, err := runKey(t, en, "", "key", "move", "--to", "file")
	if err == nil || apperr.CodeOf(err) != apperr.Key || !strings.Contains(err.Error(), "no key found") {
		t.Fatalf("err = %v (class %d), want no key found in the key class", err, apperr.CodeOf(err))
	}
}

// key export prints the key file JSON; a redirected stdout gets no warning.
func TestKeyExportRedirectedIsQuiet(t *testing.T) {
	key, salt := keyPair(12)
	en, _ := newKeyCLI(t, &memKeychain{})
	en.writerIsTTY = func(io.Writer) bool { return false }
	if err := store.WriteKeyCache(store.KeyPath(), crypto.NewKeyCache(salt, key)); err != nil {
		t.Fatal(err)
	}
	out, errOut, err := runKey(t, en, "", "key", "export")
	if err != nil {
		t.Fatalf("key export: %v", err)
	}
	if errOut != "" {
		t.Fatalf("stderr = %q, want nothing when stdout is redirected", errOut)
	}
	var c crypto.KeyCache
	if err := json.Unmarshal([]byte(out), &c); err != nil {
		t.Fatalf("export is not the key JSON: %v (%q)", err, out)
	}
	if !bytes.Equal(c.Key, key) || !bytes.Equal(c.Salt, salt) || c.Version != 1 {
		t.Fatalf("export = %+v, want the key and salt", c)
	}
}

// key export on a terminal warns on stderr that the master key is about to be
// printed, and still prints the key on stdout.
func TestKeyExportOnTerminalWarns(t *testing.T) {
	key, salt := keyPair(13)
	en, _ := newKeyCLI(t, &memKeychain{})
	en.writerIsTTY = func(io.Writer) bool { return true }
	if err := store.WriteKeyCache(store.KeyPath(), crypto.NewKeyCache(salt, key)); err != nil {
		t.Fatal(err)
	}
	out, errOut, err := runKey(t, en, "", "key", "export")
	if err != nil {
		t.Fatalf("key export: %v", err)
	}
	want := "warning: this prints the master key; redirect it to a file or a pipe"
	if !strings.Contains(errOut, want) {
		t.Fatalf("stderr = %q, want %q", errOut, want)
	}
	var c crypto.KeyCache
	if err := json.Unmarshal([]byte(out), &c); err != nil || !bytes.Equal(c.Key, key) {
		t.Fatalf("stdout = %q (%v), want the key JSON", out, err)
	}
}

// key export | key import carries the key to a clean machine's file, where
// the original machine's values decrypt.
func TestKeyExportImportRoundTrip(t *testing.T) {
	key, salt := keyPair(14)
	first, _ := newKeyCLI(t, &memKeychain{})
	if err := store.WriteKeyCache(store.KeyPath(), crypto.NewKeyCache(salt, key)); err != nil {
		t.Fatal(err)
	}
	exported, _, err := runKey(t, first, "", "key", "export")
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	second, _ := newKeyCLI(t, &memKeychain{available: true})
	if _, _, err := runKey(t, second, exported, "key", "import"); err != nil {
		t.Fatalf("import: %v", err)
	}
	out, _, err := runKey(t, second, "", "key", "status")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if got, want := strings.TrimSpace(out), "key: available (file), can encrypt"; got != want {
		t.Fatalf("status on the second machine = %q, want %q", got, want)
	}
	assertKeyFile(t, store.KeyPath(), key, salt)
	encryptedConfig(t, key, salt, "moved-secret")
	out, _, err = runKey(t, second, "", "show", "p", "--no-mask")
	if err != nil || !strings.Contains(out, "TOKEN=moved-secret") {
		t.Fatalf("show on the second machine = %q (%v), want the plaintext", out, err)
	}
}

// key import refuses to replace an existing key file without --force, and
// --force replaces it.
func TestKeyImportRefusesExistingKey(t *testing.T) {
	oldKey, oldSalt := keyPair(16)
	newKey, newSalt := keyPair(18)
	en, _ := newKeyCLI(t, &memKeychain{})
	if err := store.WriteKeyCache(store.KeyPath(), crypto.NewKeyCache(oldSalt, oldKey)); err != nil {
		t.Fatal(err)
	}
	imported := keyRecord(t, newSalt, newKey)
	_, _, err := runKey(t, en, imported, "key", "import")
	if err == nil {
		t.Fatal("importing over an existing key without --force must fail")
	}
	want := fmt.Sprintf("key already exists at %s (use --force to overwrite)", store.KeyPath())
	if err.Error() != want {
		t.Fatalf("error = %q, want %q", err.Error(), want)
	}
	if apperr.CodeOf(err) != apperr.Key {
		t.Fatalf("class = %d, want key", apperr.CodeOf(err))
	}
	assertKeyFile(t, store.KeyPath(), oldKey, oldSalt)

	if _, _, err := runKey(t, en, imported, "key", "import", "--force"); err != nil {
		t.Fatalf("import --force: %v", err)
	}
	assertKeyFile(t, store.KeyPath(), newKey, newSalt)
}

// key import replaces a key in the keychain when that is where the key lives.
func TestKeyImportReplacesKeychainKey(t *testing.T) {
	oldKey, oldSalt := keyPair(20)
	newKey, newSalt := keyPair(22)
	chain := &memKeychain{available: true, record: keyRecord(t, oldSalt, oldKey), hasRecord: true}
	en, _ := newKeyCLI(t, chain)
	imported := keyRecord(t, newSalt, newKey)

	_, _, err := runKey(t, en, imported, "key", "import")
	if err == nil || apperr.CodeOf(err) != apperr.Key || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("err = %v (class %d), want an existing-key refusal", err, apperr.CodeOf(err))
	}
	if _, _, err := runKey(t, en, imported, "key", "import", "--force"); err != nil {
		t.Fatalf("import --force: %v", err)
	}
	if !chain.hasRecord {
		t.Fatal("the keychain must hold the imported key")
	}
	parsed, err := crypto.ParseKeyCache([]byte(chain.record))
	if err != nil || !bytes.Equal(parsed.Key, newKey) || !bytes.Equal(parsed.Salt, newSalt) {
		t.Fatalf("keychain record = %+v (%v), want the imported key", parsed, err)
	}
	if _, err := os.Stat(store.KeyPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("import must not also write the key file when the keychain takes it (stat: %v)", err)
	}
}

// key import rejects input that is not a key file.
func TestKeyImportRejectsGarbage(t *testing.T) {
	en, _ := newKeyCLI(t, &memKeychain{})
	_, _, err := runKey(t, en, "not a key", "key", "import")
	if err == nil || apperr.CodeOf(err) != apperr.Key {
		t.Fatalf("err = %v (class %d), want a key-class refusal", err, apperr.CodeOf(err))
	}
}

// key move and key export refuse a saltless ENVER_KEY: it can decrypt but
// there is no salt to store or carry, so the next step names the ways to get
// one.
func TestKeyMoveAndExportRefuseSaltlessEnvKey(t *testing.T) {
	en, _ := newKeyCLI(t, &memKeychain{available: true})
	key, _ := keyPair(24)
	t.Setenv("ENVER_KEY", crypto.EncodeKey(key))

	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"key", "move", "--to", "keychain"}, "ENVER_KEY carries no salt, so it cannot be moved"},
		{[]string{"key", "export"}, "ENVER_KEY carries no salt, so it cannot be exported"},
	} {
		_, _, err := runKey(t, en, "", tt.args...)
		if err == nil || err.Error() != tt.want {
			t.Fatalf("%v: err = %v, want %q", tt.args, err, tt.want)
		}
		if apperr.CodeOf(err) != apperr.Key {
			t.Fatalf("%v: class = %d, want key", tt.args, apperr.CodeOf(err))
		}
		h, ok := apperr.HintOf(err)
		if !ok || h.Text != "pass --key <file>, or run enver keygen" {
			t.Fatalf("%v: hint = %+v (%v), want the saltless-key hint", tt.args, h, ok)
		}
	}
}

// key move names a destination it does not know as a usage mistake, before
// touching any key store.
func TestKeyMoveUnknownDestinationIsUsage(t *testing.T) {
	en, _ := newKeyCLI(t, &memKeychain{})
	key, salt := keyPair(26)
	if err := store.WriteKeyCache(store.KeyPath(), crypto.NewKeyCache(salt, key)); err != nil {
		t.Fatal(err)
	}
	_, _, err := runKey(t, en, "", "key", "move", "--to", "cloud")
	if err == nil || apperr.CodeOf(err) != apperr.Usage {
		t.Fatalf("err = %v (class %d), want a usage refusal", err, apperr.CodeOf(err))
	}
	if got, want := err.Error(), `unsupported key destination "cloud" (use keychain or file)`; got != want {
		t.Fatalf("error = %q, want %q", got, want)
	}
	assertKeyFile(t, store.KeyPath(), key, salt)
}

// key move from a --key file to the keychain clears the flag file it read,
// not the default key file.
func TestKeyMoveFromFlagFileToKeychain(t *testing.T) {
	key, salt := keyPair(28)
	chain := &memKeychain{available: true}
	en, _ := newKeyCLI(t, chain)
	flagFile := filepath.Join(t.TempDir(), "backup-key")
	if err := store.WriteKeyCache(flagFile, crypto.NewKeyCache(salt, key)); err != nil {
		t.Fatal(err)
	}
	defaultKey, defaultSalt := keyPair(30)
	if err := store.WriteKeyCache(store.KeyPath(), crypto.NewKeyCache(defaultSalt, defaultKey)); err != nil {
		t.Fatal(err)
	}

	if _, _, err := runKey(t, en, "", "key", "move", "--to", "keychain", "--key", flagFile); err != nil {
		t.Fatalf("move: %v", err)
	}
	if _, err := os.Stat(flagFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the --key file the move read must be removed (stat: %v)", err)
	}
	parsed, err := crypto.ParseKeyCache([]byte(chain.record))
	if err != nil || !bytes.Equal(parsed.Key, key) || !bytes.Equal(parsed.Salt, salt) {
		t.Fatalf("keychain record = %+v (%v), want the --key file's key", parsed, err)
	}
	// The default key file was not read and stays as it was.
	assertKeyFile(t, store.KeyPath(), defaultKey, defaultSalt)
}

// A keychain that answers the availability check but refuses the read is a key
// problem (exit class 4), not "no key": the file after it is not consulted.
func TestKeyStatusKeychainRefusalIsKeyError(t *testing.T) {
	en, _ := newKeyCLI(t, &memKeychain{available: true, getErr: errors.New("access denied")})
	key, salt := keyPair(32)
	if err := store.WriteKeyCache(store.KeyPath(), crypto.NewKeyCache(salt, key)); err != nil {
		t.Fatal(err)
	}
	_, _, err := runKey(t, en, "", "key", "status")
	if err == nil || apperr.CodeOf(err) != apperr.Key {
		t.Fatalf("err = %v (class %d), want a key-class refusal", err, apperr.CodeOf(err))
	}
	if !strings.Contains(err.Error(), "access denied") {
		t.Fatalf("error = %q, want the refusal's own words", err)
	}
}

// askKeep reads one answer at a time: y and yes are true, n and no are false,
// an empty line or anything else takes the default, and the end of input
// takes it too.
func TestAskKeep(t *testing.T) {
	for _, tt := range []struct {
		in   string
		def  bool
		want bool
	}{
		{"y\n", false, true},
		{"Y\n", false, true},
		{"yes\n", false, true},
		{"n\n", true, false},
		{"no\n", true, false},
		{"\n", true, true},
		{"\n", false, false},
		{"maybe\n", true, true},
		{"maybe\n", false, false},
		{"", true, true},
		{"", false, false},
		{"y", false, true},
	} {
		en := newCLI()
		var out bytes.Buffer
		en.trustIn = strings.NewReader(tt.in)
		en.trustOut = &out
		got, err := en.askKeep("Keep the key so you are not asked again?", tt.def)
		if err != nil {
			t.Fatalf("%q: %v", tt.in, err)
		}
		if got != tt.want {
			t.Fatalf("%q (default %v) = %v, want %v", tt.in, tt.def, got, tt.want)
		}
		mark := "y/N"
		if tt.def {
			mark = "Y/n"
		}
		if want := "Keep the key so you are not asked again? [" + mark + "] "; out.String() != want {
			t.Fatalf("%q: prompt = %q, want %q", tt.in, out.String(), want)
		}
	}
}

// move to a keychain that already holds a different key is refused without
// --force, and --force replaces the record and then clears the source file.
// The source is a --key file, which outranks the keychain in the chain; a
// plain file would lose to the keychain's own key and the move would be a
// no-op.
func TestKeyMoveToKeychainRefusesDifferentKey(t *testing.T) {
	fileKey, fileSalt := keyPair(34)
	chainKey, chainSalt := keyPair(36)
	chain := &memKeychain{available: true, record: keyRecord(t, chainSalt, chainKey), hasRecord: true}
	en, _ := newKeyCLI(t, chain)
	flagFile := filepath.Join(t.TempDir(), "backup-key")
	if err := store.WriteKeyCache(flagFile, crypto.NewKeyCache(fileSalt, fileKey)); err != nil {
		t.Fatal(err)
	}

	_, _, err := runKey(t, en, "", "key", "move", "--to", "keychain", "--key", flagFile)
	if err == nil || apperr.CodeOf(err) != apperr.Key {
		t.Fatalf("err = %v (class %d), want a key-class refusal", err, apperr.CodeOf(err))
	}
	if got, want := err.Error(), "a different key is already stored in the keychain; pass --force to replace it"; got != want {
		t.Fatalf("error = %q, want %q", got, want)
	}
	if chain.sets != 0 {
		t.Fatalf("a refused move must not write the keychain (%d sets)", chain.sets)
	}
	assertKeyFile(t, flagFile, fileKey, fileSalt)

	if _, _, err := runKey(t, en, "", "key", "move", "--to", "keychain", "--key", flagFile, "--force"); err != nil {
		t.Fatalf("move --force: %v", err)
	}
	parsed, err := crypto.ParseKeyCache([]byte(chain.record))
	if err != nil || !bytes.Equal(parsed.Key, fileKey) || !bytes.Equal(parsed.Salt, fileSalt) {
		t.Fatalf("keychain record = %+v (%v), want the file's key", parsed, err)
	}
	if _, err := os.Stat(flagFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("--force move must remove the source file after verifying (stat: %v)", err)
	}
}

type moveKeychain struct {
	memKeychain
	afterSet     func()
	beforeDelete func()
}

func (c *moveKeychain) Set(record string) error {
	if err := c.memKeychain.Set(record); err != nil {
		return err
	}
	if c.afterSet != nil {
		c.afterSet()
	}
	return nil
}

func (c *moveKeychain) Delete() error {
	if c.beforeDelete != nil {
		c.beforeDelete()
	}
	return c.memKeychain.Delete()
}

func TestKeyMovePhysicalTarget(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix symlink traversal and permissions")
	}
	key, salt := keyPair(57)
	record := keyRecord(t, salt, key)
	for _, tc := range []string{"matching", "missing", "force"} {
		t.Run(tc, func(t *testing.T) {
			chain := &memKeychain{available: true, record: record, hasRecord: true}
			en, _ := newKeyCLI(t, chain)
			path := store.KeyPath()
			dir := filepath.Dir(path)
			physical := filepath.Join(dir, "real", "target")
			other := filepath.Join(dir, "target")
			if err := store.EnsureDir(filepath.Join(dir, "real", "child")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("real/child", filepath.Join(dir, "via")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("via/../target", path); err != nil {
				t.Fatal(err)
			}
			const sentinel = "unrelated"
			if err := store.Write(other, []byte(sentinel), store.Config); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(other, 0o400); err != nil {
				t.Fatal(err)
			}
			args := []string{"key", "move", "--to", "file"}
			before := record
			if tc == "force" {
				args = append(args, "--force")
				k, s := keyPair(61)
				before = keyRecord(t, s, k)
			}
			if tc != "missing" {
				if err := store.Write(physical, []byte(before), store.Secret); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(physical, 0o644); err != nil { //nolint:gosec // exercise permission repair
					t.Fatal(err)
				}
			}
			_, _, moveErr := runKey(t, en, "", args...)
			check := func(name, want string, mode os.FileMode) {
				t.Helper()
				got, err := os.ReadFile(name)
				if err != nil || string(got) != want {
					t.Errorf("unexpected contents at %s", name)
				}
				if info, err := os.Stat(name); err != nil || info.Mode().Perm() != mode {
					t.Errorf("unexpected mode at %s", name)
				}
			}
			check(other, sentinel, 0o400)
			if moveErr == nil {
				check(physical, record, 0o600)
				if chain.dels != 1 {
					t.Fatal("source not removed after verification")
				}
				return
			}
			if tc == "missing" {
				if _, err := os.Lstat(physical); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("created a file on refusal")
				}
			} else {
				check(physical, before, 0o644)
			}
			if apperr.CodeOf(moveErr) != apperr.Key || chain.dels != 0 || chain.record != record {
				t.Fatal("expected a key error with source intact")
			}
		})
	}
}

func TestKeyMoveVerifiesDestination(t *testing.T) {
	key, salt := keyPair(41)
	otherKey, otherSalt := keyPair(45)
	record := keyRecord(t, salt, key)
	other := keyRecord(t, otherSalt, otherKey)
	for _, tc := range []struct {
		name      string
		readErr   error
		wrongSalt bool
	}{
		{"unavailable", keys.ErrUnavailable, false},
		{"denied", os.ErrPermission, false},
		{"read after write", nil, false},
		{"salt changed after write", nil, true},
	} {
		for _, force := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/force=%t", tc.name, force), func(t *testing.T) {
				chain := &moveKeychain{memKeychain: memKeychain{available: true}}
				wantSets := 0
				if tc.readErr != nil {
					chain.record, chain.hasRecord, chain.getErr = other, true, tc.readErr
				} else {
					wantSets = 1
					chain.afterSet = func() {
						if tc.wrongSalt {
							chain.record = keyRecord(t, otherSalt, key)
						} else {
							chain.getErr = os.ErrPermission
						}
					}
				}
				en, _ := newKeyCLI(t, chain)
				path := filepath.Join(t.TempDir(), "source")
				if err := store.WriteKeyCache(path, crypto.NewKeyCache(salt, key)); err != nil {
					t.Fatal(err)
				}
				before, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				args := []string{"key", "move", "--key", path, "--to", "keychain"}
				if force {
					args = append(args, "--force")
				}
				_, _, err = runKey(t, en, "", args...)
				if err == nil || apperr.CodeOf(err) != apperr.Key {
					t.Fatal("expected key error")
				}
				if chain.gets < wantSets+1 || chain.sets != wantSets || chain.dels != 0 || (tc.readErr != nil && (!chain.hasRecord || chain.record != other)) {
					t.Fatal("unexpected keychain operations or replacement")
				}
				after, err := os.ReadFile(path)
				if err != nil || !bytes.Equal(before, after) {
					t.Fatal("source file not preserved")
				}
			})
		}
	}
	for _, source := range []string{"keychain", "file", "flag"} {
		t.Run(source, func(t *testing.T) {
			chain := &moveKeychain{memKeychain: memKeychain{available: true, record: record, hasRecord: true}}
			en, _ := newKeyCLI(t, chain)
			path := store.KeyPath()
			args := []string{"key", "move", "--to", "file"}
			wantDeletes := 0
			switch source {
			case "keychain":
				wantDeletes = 1
				chain.beforeDelete = func() { assertKeyFile(t, path, key, salt) }
			case "file":
				chain.hasRecord = false
			case "flag":
				path = filepath.Join(t.TempDir(), "source")
				args = append(args, "--key", path)
			}
			if err := store.WriteKeyCache(path, crypto.NewKeyCache(salt, key)); err != nil {
				t.Fatal(err)
			}
			if runtime.GOOS != "windows" {
				if err := os.Chmod(path, 0o644); err != nil { //nolint:gosec // the synthetic key file must start out readable by others
					t.Fatal(err)
				}
			}
			out, stderr, err := runKey(t, en, "", args...)
			if err != nil || chain.dels != wantDeletes {
				t.Fatal("move failed or wrong source removed")
			}
			assertKeyFile(t, path, key, salt)
			if runtime.GOOS == "windows" && (strings.Contains(out, "(mode ") || strings.Contains(stderr, "(mode ")) {
				t.Fatal("promised Unix permissions on Windows")
			}
		})
	}
	t.Run("private source stays in place", func(t *testing.T) {
		en, _ := newKeyCLI(t, &memKeychain{})
		path := store.KeyPath()
		if err := store.WriteKeyCache(path, crypto.NewKeyCache(salt, key)); err != nil {
			t.Fatal(err)
		}
		before, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := runKey(t, en, "", "key", "move", "--to", "file"); err != nil {
			t.Fatal("move failed")
		}
		after, err := os.Stat(path)
		if err != nil || !os.SameFile(before, after) {
			t.Fatal("replaced an already private source file")
		}
	})
	t.Run("directory", func(t *testing.T) {
		chain := &memKeychain{available: true, record: record, hasRecord: true}
		en, _ := newKeyCLI(t, chain)
		if err := os.MkdirAll(store.KeyPath(), 0o700); err != nil {
			t.Fatal(err)
		}
		_, _, err := runKey(t, en, "", "key", "move", "--to", "file", "--force")
		if err == nil || apperr.CodeOf(err) != apperr.Key || chain.dels != 0 || !chain.hasRecord || chain.record != record {
			t.Fatal("directory destination must fail and preserve source")
		}
	})
}

// lossyKeychain accepts a write but never returns what it was given: the
// move must fail its read-back check and leave the source key where it was.
type lossyKeychain struct {
	memKeychain
}

func (c *lossyKeychain) Get() (string, error) { return "", keys.ErrNotFound }

func TestKeyMoveKeepsSourceWhenKeychainReadBackFails(t *testing.T) {
	fileKey, fileSalt := keyPair(38)
	chain := &lossyKeychain{memKeychain: memKeychain{available: true}}
	en, _ := newKeyCLI(t, chain)
	if err := store.WriteKeyCache(store.KeyPath(), crypto.NewKeyCache(fileSalt, fileKey)); err != nil {
		t.Fatal(err)
	}
	_, _, err := runKey(t, en, "", "key", "move", "--to", "keychain")
	if err == nil || apperr.CodeOf(err) != apperr.Key {
		t.Fatalf("err = %v (class %d), want a key-class refusal", err, apperr.CodeOf(err))
	}
	if !strings.Contains(err.Error(), "could not be read back") {
		t.Fatalf("error = %q, want the read-back failure named", err)
	}
	assertKeyFile(t, store.KeyPath(), fileKey, fileSalt)
}

// Without --to, key move goes to the keychain: that is the direction a user
// running plain `enver key move` means.
func TestKeyMoveDefaultsToKeychain(t *testing.T) {
	key, salt := keyPair(40)
	chain := &memKeychain{available: true}
	en, _ := newKeyCLI(t, chain)
	if err := store.WriteKeyCache(store.KeyPath(), crypto.NewKeyCache(salt, key)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runKey(t, en, "", "key", "move"); err != nil {
		t.Fatalf("key move: %v", err)
	}
	if !chain.hasRecord {
		t.Fatal("key move without --to must move the key into the keychain")
	}
	if _, err := os.Stat(store.KeyPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("after the move the key file must be gone (stat: %v)", err)
	}
}
