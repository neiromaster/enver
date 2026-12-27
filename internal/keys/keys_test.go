package keys

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/store"
)

// memChain is an in-memory keychain that records what the chain asked of it.
type memChain struct {
	available bool
	record    string
	hasRecord bool
	getErr    error
	setErr    error
	gets      int
	sets      int
	dels      int
}

func (c *memChain) Available() bool { return c.available }

func (c *memChain) Get() (string, error) {
	c.gets++
	if c.getErr != nil {
		return "", c.getErr
	}
	if !c.hasRecord {
		return "", ErrNotFound
	}
	return c.record, nil
}

func (c *memChain) Set(record string) error {
	c.sets++
	if c.setErr != nil {
		return c.setErr
	}
	c.record, c.hasRecord = record, true
	return nil
}

func (c *memChain) Delete() error {
	c.dels++
	c.record, c.hasRecord = "", false
	return nil
}

func record(t *testing.T, salt, key []byte) string {
	t.Helper()
	data, err := crypto.NewKeyCache(salt, key).Marshal()
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func writeKey(t *testing.T, path string, salt, key []byte) {
	t.Helper()
	if err := store.WriteKeyCache(path, crypto.NewKeyCache(salt, key)); err != nil {
		t.Fatal(err)
	}
}

func noEnv(string) string { return "" }

// baseOptions is a chain with no key anywhere and no terminal.
func baseOptions(dir string) Options {
	return Options{
		CachePath: filepath.Join(dir, "key"),
		Env:       noEnv,
	}
}

func TestSourceString(t *testing.T) {
	for _, tt := range []struct {
		src  Source
		want string
	}{
		{FromFlag, "flag"},
		{FromEnv, "env"},
		{FromKeychain, "keychain"},
		{FromFile, "file"},
		{FromPassphrase, "passphrase"},
		{None, "none"},
	} {
		if got := tt.src.String(); got != tt.want {
			t.Errorf("Source(%d).String() = %q, want %q", tt.src, got, tt.want)
		}
	}
}

// A flag key wins and the stores below it are not consulted: neither the
// keychain nor a file that would fail to parse is read.
func TestResolveFlagWins(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	salt, key := make([]byte, crypto.SaltSize), make([]byte, crypto.KeySize)
	salt[0], key[0] = 1, 2
	flagPath := filepath.Join(dir, "flag")
	writeKey(t, flagPath, salt, key)

	o := baseOptions(dir)
	o.FlagPath = flagPath
	o.Env = func(string) string { return crypto.EncodeKey(bytes.Repeat([]byte{9}, crypto.KeySize)) }
	chain := &memChain{available: true, record: record(t, bytes.Repeat([]byte{11}, crypto.SaltSize), bytes.Repeat([]byte{8}, crypto.KeySize)), hasRecord: true}
	o.Chain = chain
	if err := os.WriteFile(o.CachePath, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := Resolve(o)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if got.Source != FromFlag || !bytes.Equal(got.Bytes, key) || !bytes.Equal(got.Salt, salt) {
		t.Fatalf("key from %s (%d bytes), salt %d bytes; want the flag key", got.Source, len(got.Bytes), len(got.Salt))
	}
	if !got.CanSeal() {
		t.Fatal("a key file carries a salt and must be able to seal")
	}
	if chain.gets != 0 {
		t.Fatalf("keychain read %d times, want 0", chain.gets)
	}
}

// ENVER_KEY wins over a file that would fail to parse, and carries no salt.
func TestResolveEnvWins(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	key := bytes.Repeat([]byte{7}, crypto.KeySize)
	o := baseOptions(dir)
	o.Env = func(string) string { return crypto.EncodeKey(key) }
	if err := os.WriteFile(o.CachePath, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := Resolve(o)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if got.Source != FromEnv || !bytes.Equal(got.Bytes, key) {
		t.Fatalf("source = %s, key = %x; want env", got.Source, got.Bytes)
	}
	if got.Salt != nil || got.CanSeal() {
		t.Fatalf("ENVER_KEY salt = %v, CanSeal = %v; want no salt and decrypt only", got.Salt, got.CanSeal())
	}
}

func TestResolveMalformedEnvFails(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	o := baseOptions(dir)
	o.Env = func(string) string { return "not base64!" }
	if _, err := Resolve(o); err == nil {
		t.Fatal("a malformed ENVER_KEY must be an error")
	}
}

// The keychain wins over a file that holds another key and the file stays
// unread.
func TestResolveKeychainWins(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	chainSalt, chainKey := bytes.Repeat([]byte{12}, crypto.SaltSize), bytes.Repeat([]byte{3}, crypto.KeySize)
	chain := &memChain{available: true, record: record(t, chainSalt, chainKey), hasRecord: true}
	o := baseOptions(dir)
	o.Chain = chain
	if err := os.WriteFile(o.CachePath, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := Resolve(o)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if got.Source != FromKeychain || !bytes.Equal(got.Bytes, chainKey) || !bytes.Equal(got.Salt, chainSalt) {
		t.Fatalf("source = %s, key = %x, salt = %x; want the keychain key", got.Source, got.Bytes, got.Salt)
	}
}

// An unavailable keychain is not an error and its record is never read: the
// chain goes on to the file.
func TestResolveKeychainUnavailableFallsToFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	fileSalt, fileKey := bytes.Repeat([]byte{13}, crypto.SaltSize), bytes.Repeat([]byte{4}, crypto.KeySize)
	o := baseOptions(dir)
	writeKey(t, o.CachePath, fileSalt, fileKey)
	chain := &memChain{available: false}
	o.Chain = chain

	got, err := Resolve(o)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if got.Source != FromFile || !bytes.Equal(got.Bytes, fileKey) || !bytes.Equal(got.Salt, fileSalt) {
		t.Fatalf("source = %s; want the file key", got.Source)
	}
	if chain.gets != 0 {
		t.Fatalf("keychain read %d times while unavailable, want 0", chain.gets)
	}
}

// An available keychain with no record lets the chain go on; with no file
// either and no terminal, there is simply no key.
func TestResolveKeychainNotFoundFallsToFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	fileSalt, fileKey := bytes.Repeat([]byte{14}, crypto.SaltSize), bytes.Repeat([]byte{5}, crypto.KeySize)
	o := baseOptions(dir)
	writeKey(t, o.CachePath, fileSalt, fileKey)
	o.Chain = &memChain{available: true}

	got, err := Resolve(o)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if got.Source != FromFile {
		t.Fatalf("source = %s, want file", got.Source)
	}

	o = baseOptions(t.TempDir())
	o.Chain = &memChain{available: true}
	if got, err := Resolve(o); err != nil || got.Source != None || got.Bytes != nil {
		t.Fatalf("no key anywhere = (%v, %v), want None, nil", got, err)
	}
}

// A keychain that is there but refuses the read is a failure of the key
// class, not a reason to try the file: the key exists and the user must hear
// about it.
func TestResolveKeychainRefusalIsKeyError(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	o := baseOptions(dir)
	o.Chain = &memChain{available: true, getErr: errors.New("access denied")}
	// The file is not read: if it were, its parse error would replace the
	// keychain refusal.
	if err := os.WriteFile(o.CachePath, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := Resolve(o)
	if err == nil {
		t.Fatal("a refused keychain read must fail")
	}
	if apperr.CodeOf(err) != apperr.Key {
		t.Fatalf("class = %d, want key (%d)", apperr.CodeOf(err), apperr.Key)
	}
	if !strings.Contains(err.Error(), "access denied") || strings.Contains(err.Error(), "key cache") {
		t.Fatalf("error = %q, want the keychain refusal without touching the file", err)
	}
}

// The store can vanish between the availability check and the read: a lost
// connection is "no storage", so the chain goes on to the file.
func TestResolveKeychainVanishedFallsToFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	fileSalt, fileKey := bytes.Repeat([]byte{15}, crypto.SaltSize), bytes.Repeat([]byte{6}, crypto.KeySize)
	o := baseOptions(dir)
	writeKey(t, o.CachePath, fileSalt, fileKey)
	o.Chain = &memChain{available: true, getErr: fmt.Errorf("%w: connection closed", ErrUnavailable)}

	got, err := Resolve(o)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if got.Source != FromFile || !bytes.Equal(got.Bytes, fileKey) {
		t.Fatalf("source = %s; want the file key", got.Source)
	}
}

// With no key anywhere and no prompt, the chain reports no key without an
// error: the caller decides whether that is a refusal.
func TestResolveNoneWithoutPrompt(t *testing.T) {
	t.Parallel()
	o := baseOptions(t.TempDir())
	got, err := Resolve(o)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if got.Source != None || got.Bytes != nil || got.Salt != nil || got.CanSeal() {
		t.Fatalf("got %+v, want the zero key with source None", got)
	}
}

// recoveryCase stands up one encrypted value sealed under a passphrase key,
// along with the recovery function and the passphrase that opens it.
func recoveryCase(t *testing.T) (recover func() ([]byte, crypto.Argon2Params, crypto.Sample, error), pass, key string) {
	t.Helper()
	salt := []byte("0123456789abcdef")
	params := crypto.Argon2Params{Time: 1, Memory: 8 * 1024, Threads: 1}
	derived, err := crypto.DeriveKey("correct horse", salt, params)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := crypto.EncryptValue("secret", "TOKEN", derived, salt, params)
	if err != nil {
		t.Fatal(err)
	}
	sample := crypto.Sample{Name: "TOKEN", Value: enc}
	return func() ([]byte, crypto.Argon2Params, crypto.Sample, error) {
		return salt, params, sample, nil
	}, "correct horse", string(derived)
}

// With no stored key, a terminal and the right passphrase, the chain hands
// back the derived key with its salt and can seal with it.
func TestResolvePassphrase(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	recoverFn, pass, wantKey := recoveryCase(t)
	o := baseOptions(dir)
	var prompted []string
	o.Recover = recoverFn
	o.Prompt = func(p string) (string, error) {
		prompted = append(prompted, p)
		return pass, nil
	}

	got, err := Resolve(o)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if got.Source != FromPassphrase || string(got.Bytes) != wantKey {
		t.Fatalf("source = %s, key = %x; want the passphrase key %x", got.Source, got.Bytes, wantKey)
	}
	if got.Salt == nil || !got.CanSeal() {
		t.Fatalf("salt = %x, CanSeal = %v; a recovered key must seal", got.Salt, got.CanSeal())
	}
	if len(prompted) != 1 || prompted[0] != "Enter passphrase:" {
		t.Fatalf("prompts = %q, want the passphrase prompt", prompted)
	}
}

// A wrong passphrase fails and nothing is written anywhere.
func TestResolvePassphraseWrongFails(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	recoverFn, _, _ := recoveryCase(t)
	chain := &memChain{available: true}
	o := baseOptions(dir)
	o.Chain = chain
	o.Recover = recoverFn
	o.Prompt = func(string) (string, error) { return "wrong", nil }
	asked := false
	o.Ask = func(string, bool) (bool, error) { asked = true; return true, nil }

	_, err := Resolve(o)
	if err == nil || !strings.Contains(err.Error(), "wrong passphrase") {
		t.Fatalf("err = %v, want wrong passphrase", err)
	}
	if asked {
		t.Fatal("the keep question must not be asked after a wrong passphrase")
	}
	if chain.sets != 0 {
		t.Fatal("a wrong passphrase must not write to the keychain")
	}
	if _, err := os.Stat(o.CachePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a wrong passphrase must not write the key file (stat error: %v)", err)
	}
}

// Asked whether to keep the recovered key and answering yes, the chain stores
// it in the keychain when there is one, else in the key file.
func TestResolvePassphraseKeptWhenAsked(t *testing.T) {
	t.Parallel()
	t.Run("keychain available", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		recoverFn, pass, wantKey := recoveryCase(t)
		chain := &memChain{available: true}
		o := baseOptions(dir)
		o.Chain = chain
		o.Recover = recoverFn
		o.Prompt = func(string) (string, error) { return pass, nil }
		var askMsg string
		var askDef bool
		o.Ask = func(msg string, def bool) (bool, error) {
			askMsg, askDef = msg, def
			return true, nil
		}
		var notices []string
		o.Notice = func(msg string) { notices = append(notices, msg) }

		got, err := Resolve(o)
		if err != nil {
			t.Fatalf("resolve: %v", err)
		}
		if got.Source != FromPassphrase {
			t.Fatalf("source = %s", got.Source)
		}
		if askMsg != "Keep the key so you are not asked again?" || !askDef {
			t.Fatalf("ask = (%q, %v), want the keep question defaulting to yes", askMsg, askDef)
		}
		if chain.sets != 1 {
			t.Fatalf("keychain written %d times, want 1", chain.sets)
		}
		parsed, err := crypto.ParseKeyCache([]byte(chain.record))
		if err != nil {
			t.Fatalf("stored record: %v", err)
		}
		if string(parsed.Key) != wantKey || parsed.Salt == nil {
			t.Fatalf("stored key/salt = %x/%x, want the recovered key with its salt", parsed.Key, parsed.Salt)
		}
		if _, err := os.Stat(o.CachePath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the key file must not be written when the keychain keeps the key (stat: %v)", err)
		}
		if len(notices) != 1 || !strings.Contains(notices[0], "keychain") {
			t.Fatalf("notices = %q, want one naming the keychain", notices)
		}
	})

	t.Run("keychain unavailable", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		recoverFn, pass, wantKey := recoveryCase(t)
		chain := &memChain{available: false}
		o := baseOptions(dir)
		o.Chain = chain
		o.Recover = recoverFn
		o.Prompt = func(string) (string, error) { return pass, nil }
		o.Ask = func(string, bool) (bool, error) { return true, nil }
		var notices []string
		o.Notice = func(msg string) { notices = append(notices, msg) }

		if _, err := Resolve(o); err != nil {
			t.Fatalf("resolve: %v", err)
		}
		if chain.sets != 0 {
			t.Fatal("an unavailable keychain must not be written")
		}
		data, err := os.ReadFile(o.CachePath)
		if err != nil {
			t.Fatalf("key file not written: %v", err)
		}
		parsed, err := crypto.ParseKeyCache(data)
		if err != nil {
			t.Fatalf("key file: %v", err)
		}
		if string(parsed.Key) != wantKey || parsed.Salt == nil {
			t.Fatal("the key file must hold the recovered key with its salt")
		}
		// Windows does not carry POSIX mode bits: a file created 0600 reads
		// back as writable by everyone.
		if info, err := os.Stat(o.CachePath); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
			t.Fatalf("key file mode = %v (%v), want 0600", info.Mode().Perm(), err)
		}
		if len(notices) != 1 || !strings.Contains(notices[0], o.CachePath) {
			t.Fatalf("notices = %q, want one naming the key file", notices)
		}
	})
}

// Answering no keeps the recovered key in memory only: nothing is written.
func TestResolvePassphraseNotKeptWhenDeclined(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	recoverFn, pass, wantKey := recoveryCase(t)
	chain := &memChain{available: true}
	o := baseOptions(dir)
	o.Chain = chain
	o.Recover = recoverFn
	o.Prompt = func(string) (string, error) { return pass, nil }
	o.Ask = func(string, bool) (bool, error) { return false, nil }

	got, err := Resolve(o)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if got.Source != FromPassphrase || string(got.Bytes) != wantKey {
		t.Fatalf("source = %s; the recovered key must still be usable", got.Source)
	}
	if chain.sets != 0 {
		t.Fatal("declining must not write the keychain")
	}
	if _, err := os.Stat(o.CachePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("declining must not write the key file (stat error: %v)", err)
	}
}

// The recovery source can report an error of its own, such as encrypted
// values disagreeing on the era; the chain passes it on without prompting.
// A refusal to store the kept key after a successful passphrase recovery is
// reported rather than swallowed, and says it was the store that failed.
func TestResolvePassphraseKeepFailsWhenKeychainRefuses(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	o := baseOptions(dir)
	recoverFn, pass, _ := recoveryCase(t)
	o.Recover = recoverFn
	o.Prompt = func(string) (string, error) { return pass, nil }
	o.Ask = func(string, bool) (bool, error) { return true, nil }
	o.Chain = &memChain{available: true, setErr: errors.New("access denied")}

	_, err := Resolve(o)
	if err == nil || !strings.Contains(err.Error(), "cannot store the key in the keychain: access denied") {
		t.Fatalf("err = %v, want the keychain write failure named", err)
	}
	if _, statErr := os.Stat(o.CachePath); statErr == nil {
		t.Fatal("a refused keychain write must not fall back to the key file")
	}
}

func TestResolvePassphraseRecoverError(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	o := baseOptions(dir)
	prompted := false
	o.Recover = func() ([]byte, crypto.Argon2Params, crypto.Sample, error) {
		return nil, crypto.Argon2Params{}, crypto.Sample{}, errors.New("encrypted values disagree on salt or KDF parameters; decrypt and re-encrypt with one key")
	}
	o.Prompt = func(string) (string, error) { prompted = true; return "", nil }

	_, err := Resolve(o)
	if err == nil || !strings.Contains(err.Error(), "disagree") {
		t.Fatalf("err = %v, want the era conflict", err)
	}
	if prompted {
		t.Fatal("a failed recovery scan must not prompt")
	}
}

// A recovery source with no encrypted value to read leaves the chain with no
// key and no prompt.
func TestResolvePassphraseNoSalt(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	o := baseOptions(dir)
	prompted := false
	o.Recover = func() ([]byte, crypto.Argon2Params, crypto.Sample, error) {
		return nil, crypto.Argon2Params{}, crypto.Sample{}, nil
	}
	o.Prompt = func(string) (string, error) { prompted = true; return "x", nil }

	got, err := Resolve(o)
	if err != nil || got.Source != None {
		t.Fatalf("got %s, %v; want None and no error", got.Source, err)
	}
	if prompted {
		t.Fatal("no salt means nothing to derive from: no prompt")
	}
}

// The recover source is the only way to know whether a passphrase can open
// anything: a chain that can prompt but was given no source to check against
// is a wiring mistake, not "no key", and must say so rather than report a
// missing key over a value a passphrase could open.
func TestResolvePassphraseWithoutRecoverIsAnError(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	o := baseOptions(dir)
	prompted := false
	o.Prompt = func(string) (string, error) { prompted = true; return "x", nil }

	_, err := Resolve(o)
	if err == nil || !strings.Contains(err.Error(), "passphrase recovery is not configured") {
		t.Fatalf("err = %v, want the misconfiguration named", err)
	}
	if prompted {
		t.Fatal("a missing source must fail before any prompt")
	}
}
