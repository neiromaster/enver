package app

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/keys"
	"github.com/neiromaster/enver/internal/store"
)

func TestKeygenPassphraseWithoutService(t *testing.T) {
	chain := &fakeKeychain{available: true, getErr: keys.ErrUnavailable}
	h := &testHooks{interactive: true, prompt: func(string) (string, error) { return strongPassphrase, nil }}
	path := filepath.Join(t.TempDir(), "key")
	res, err := Keygen(h.keygen(KeygenOptions{Path: path, Scan: noCryptScan, Keychain: chain}))
	if err != nil || res.Stored != KeyDestinationFile || res.Random || chain.has {
		t.Fatal("expected passphrase key in file only")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := crypto.ParseKeyCache(data); err != nil {
		t.Fatal("invalid passphrase key file")
	}
}

func TestKeygenServiceLostOnWrite(t *testing.T) {
	chain := &fakeKeychain{available: true, setErr: keys.ErrUnavailable}
	path := filepath.Join(t.TempDir(), "key")
	_, err := Keygen(KeygenOptions{Path: path, Random: true, Scan: noCryptScan, Keychain: chain})
	if err == nil || apperr.CodeOf(err) != apperr.Key || !strings.Contains(err.Error(), "cannot store the key in the keychain") {
		t.Fatal("expected keychain write error")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("late keychain error must not trigger file storage")
	}
}

func TestKeygenWithoutServicePreservesExistingFile(t *testing.T) {
	chain := &fakeKeychain{available: true, getErr: keys.ErrUnavailable}
	path := filepath.Join(t.TempDir(), "key")
	if err := store.GenerateKey(path, true); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Keygen(KeygenOptions{Path: path, Random: true, Scan: noCryptScan, Keychain: chain})
	if err == nil || !strings.Contains(err.Error(), "key already exists at "+path) || chain.has {
		t.Fatal("expected existing file refusal")
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
		t.Fatal("existing file changed")
	}
}

func TestKeygenRisk(t *testing.T) {
	dir := t.TempDir()

	keyA := make([]byte, 32)
	keyB := make([]byte, 32)
	keyB[0] = 1

	keyPath := filepath.Join(dir, "key")

	noEnc := func() (bool, error) { return false, nil }
	enc := func() (bool, error) { return true, nil }

	risk, err := keygenRisk(true, keygenStore{path: keyPath}, keyA, noEnc)
	if err != nil {
		t.Fatalf("keygenRisk: %v", err)
	}
	if risk {
		t.Fatal("no existing key file must not be a risk")
	}
	if err := store.WriteKeyCache(keyPath, crypto.NewKeyCache(make([]byte, 16), keyA)); err != nil {
		t.Fatal(err)
	}
	if risk, err = keygenRisk(false, keygenStore{path: keyPath}, keyA, enc); err != nil {
		t.Fatal(err)
	} else if risk {
		t.Fatal("without --force there is no overwrite")
	}
	if risk, err = keygenRisk(true, keygenStore{path: keyPath}, keyA, enc); err != nil {
		t.Fatal(err)
	} else if risk {
		t.Fatal("rewriting the same key must be safe")
	}
	if risk, err = keygenRisk(true, keygenStore{path: keyPath}, keyB, noEnc); err != nil {
		t.Fatal(err)
	} else if risk {
		t.Fatal("different key with no encrypted values must not warn")
	}
	if risk, err = keygenRisk(true, keygenStore{path: keyPath}, nil, noEnc); err != nil {
		t.Fatal(err)
	} else if risk {
		t.Fatal("random key with no encrypted values must not warn")
	}
	if risk, err = keygenRisk(true, keygenStore{path: keyPath}, keyB, enc); err != nil {
		t.Fatal(err)
	} else if !risk {
		t.Fatal("different key with encrypted values must warn")
	}
	if risk, err = keygenRisk(true, keygenStore{path: keyPath}, keyA, enc); err != nil {
		t.Fatal(err)
	} else if risk {
		t.Fatal("same key must stay safe even with encrypted values")
	}
	if risk, err = keygenRisk(true, keygenStore{path: keyPath}, nil, enc); err != nil {
		t.Fatal(err)
	} else if !risk {
		t.Fatal("random key with encrypted values must warn")
	}
}

func TestKeygenRiskCorruptKey(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "key")
	if err := os.WriteFile(keyPath, []byte("not a key cache"), 0o600); err != nil {
		t.Fatal(err)
	}
	// An existing-but-unreadable key may still protect encrypted values; forcing
	// a new key must refuse rather than overwrite silently.
	if _, err := keygenRisk(true, keygenStore{path: keyPath}, nil, func() (bool, error) { return true, nil }); err == nil {
		t.Fatal("corrupt key file must be an error")
	}
}

// TestKeygenDeclinedConfirmReturnsErrAborted pins the sentinel contract: a
// declined stranding confirm is reported as ErrAborted and the key file is
// left untouched.
func TestKeygenDeclinedConfirmReturnsErrAborted(t *testing.T) {
	h := &testHooks{}
	dir := t.TempDir()
	// Cheap params keep the derivation fast; the format is what matters.
	params := crypto.Argon2Params{Time: 2, Memory: 16 * 1024, Threads: 1}
	salt := []byte("0123456789abcdef")
	// The config values belong to a raw key no passphrase derives, so the
	// prompted passphrase cannot decrypt the sample and the stranding
	// confirm fires.
	cfgKey := make([]byte, 32)
	enc, err := crypto.EncryptValue("secret", "K", cfgKey, salt, params)
	if err != nil {
		t.Fatal(err)
	}
	fixture := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(fixture, []byte("profiles:\n  p:\n    env:\n      TOKEN: "+enc+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, "key")
	// A valid key cache must already sit at path: a corrupt one is refused in
	// the risk gate before the confirm is ever reached.
	if err := store.GenerateKey(keyPath, true); err != nil {
		t.Fatal(err)
	}
	staleKey, _, err := store.LoadKey(keyPath)
	if err != nil {
		t.Fatal(err)
	}

	h.prompt = func(string) (string, error) { return "correct-horse-battery", nil }
	h.interactive = true

	var scan crypto.SaltScan
	if err := config.ScanCrypt(fixture, &scan); err != nil {
		t.Fatalf("ScanCrypt: %v", err)
	}
	salt, params, sample := scan.Result()

	_, err = Keygen(h.keygen(KeygenOptions{
		Path:  keyPath,
		Force: true,
		Scan: func() (CryptScan, error) {
			return CryptScan{Salt: salt, Params: params, Sample: sample}, nil
		},
		Confirm: func(string, bool) (bool, error) { return false, nil },
	}))
	if !errors.Is(err, ErrAborted) {
		t.Fatalf("Keygen decline = %v, want ErrAborted", err)
	}
	keptKey, _, err := store.LoadKey(keyPath)
	if err != nil || !bytes.Equal(staleKey, keptKey) {
		t.Fatal("a declined keygen must not touch the key file")
	}
}

// TestKeygenScanErrorPropagatesWrapped pins the scan seam: a failing config
// scan aborts keygen with the scan context wrapping the source error, and the
// existing key file stays byte-identical.
func TestKeygenScanErrorPropagatesWrapped(t *testing.T) {
	h := &testHooks{}
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "key")
	sentinel := []byte("sentinel key bytes")
	if err := os.WriteFile(keyPath, sentinel, 0o600); err != nil {
		t.Fatal(err)
	}

	h.interactive = true

	stubErr := errors.New("boom")
	_, err := Keygen(h.keygen(KeygenOptions{
		Path:  keyPath,
		Force: true,
		Scan:  func() (CryptScan, error) { return CryptScan{}, stubErr },
	}))
	if err == nil || !strings.Contains(err.Error(), "cannot scan configs for encrypted values") {
		t.Fatalf("Keygen scan failure = %v, want the scan-context error", err)
	}
	if !errors.Is(err, stubErr) {
		t.Fatalf("Keygen scan failure = %v, want it to wrap the stub error", err)
	}
	kept, rerr := os.ReadFile(keyPath)
	if rerr != nil || !bytes.Equal(kept, sentinel) {
		t.Fatal("a failed scan must leave the key file byte-identical")
	}
}

// A forced overwrite that strands encrypted values warns before the write.
// The warning is the fact and the next step as data: the step is a sentence,
// because it asks for something first and names the command after; it is not
// a command line, so it carries no flags. An overwrite that strands nothing
// warns about nothing.
func TestKeygenWarnsBeforeStranding(t *testing.T) {
	value, err := crypto.EncryptValue("secret", "K", make([]byte, 32), []byte("0123456789abcdef"), crypto.Argon2Params{Time: 2, Memory: 16 * 1024, Threads: 1})
	if err != nil {
		t.Fatal(err)
	}
	sample := crypto.Sample{Name: "K", Value: value}
	tests := []struct {
		name   string
		strand bool
	}{
		{name: "values the new key cannot read", strand: true},
		{name: "no encrypted value", strand: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			keyPath := filepath.Join(t.TempDir(), "key")
			if err := store.GenerateKey(keyPath, true); err != nil {
				t.Fatal(err)
			}
			var scan CryptScan
			if tc.strand {
				scan = CryptScan{Salt: []byte("0123456789abcdef"), Sample: sample}
			}
			var warnings []config.Warning
			_, err := Keygen(KeygenOptions{
				Path:   keyPath,
				Random: true,
				Force:  true,
				Scan:   func() (CryptScan, error) { return scan, nil },
				Warn:   func(warning config.Warning) { warnings = append(warnings, warning) },
			})
			if err != nil {
				t.Fatalf("Keygen: %v", err)
			}
			if !tc.strand {
				if len(warnings) != 0 {
					t.Fatalf("warnings = %+v, want none for an overwrite that strands nothing", warnings)
				}
				return
			}
			if len(warnings) != 1 {
				t.Fatalf("warnings = %+v, want one", warnings)
			}
			want := config.Warning{
				Text: "overwriting the key makes existing encrypted values unreadable",
				Hint: apperr.Hint{Text: "run enver decrypt with the old key first to migrate"},
			}
			if warnings[0] != want {
				t.Fatalf("warning = %+v, want %+v", warnings[0], want)
			}
		})
	}
}

// fakeKeychain is the in-memory keychain the keygen tests hand the use case:
// one record, an availability switch, and injected read and write failures.
type fakeKeychain struct {
	available bool
	record    string
	has       bool
	getErr    error
	setErr    error
}

func (c *fakeKeychain) Available() bool { return c.available }
func (c *fakeKeychain) Get() (string, error) {
	if c.getErr != nil {
		return "", c.getErr
	}
	if !c.has {
		return "", keys.ErrNotFound
	}
	return c.record, nil
}
func (c *fakeKeychain) Set(record string) error {
	if c.setErr != nil {
		return c.setErr
	}
	c.record, c.has = record, true
	return nil
}
func (c *fakeKeychain) Delete() error {
	c.record, c.has = "", false
	return nil
}

func keygenRecord(t *testing.T, key, salt []byte) string {
	t.Helper()
	data, err := crypto.NewKeyCache(salt, key).Marshal()
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

const strongPassphrase = "correct-horse-battery"

func noCryptScan() (CryptScan, error) { return CryptScan{}, nil }

// TestKeygenWeakPassphraseRefused: without --weak a weak passphrase is refused
// with its reason and the hint that names the way out, before the confirm
// prompt and before anything is written.
func TestKeygenWeakPassphraseRefused(t *testing.T) {
	for _, tc := range []struct{ pass, reason string }{
		{"qwerty123456", "is in the list of common passphrases"},
		{"hunter2", "must be at least 12 characters"},
		{"abcdefghijklm", "is mostly a keyboard sequence"},
		{"abcabcabcabc", "repeats a short fragment"},
		{"20240101202401", "uses only digits"},
	} {
		t.Run(tc.pass, func(t *testing.T) {
			prompts := 0
			h := &testHooks{interactive: true, prompt: func(string) (string, error) {
				prompts++
				return tc.pass, nil
			}}
			keyPath := filepath.Join(t.TempDir(), "key")
			chain := &fakeKeychain{available: true}
			var warnings []config.Warning
			_, err := Keygen(h.keygen(KeygenOptions{
				Path:     keyPath,
				Scan:     noCryptScan,
				Keychain: chain,
				Warn:     func(w config.Warning) { warnings = append(warnings, w) },
			}))
			if err == nil {
				t.Fatalf("%q must be refused", tc.pass)
			}
			if got, want := err.Error(), "passphrase "+tc.reason; got != want {
				t.Fatalf("error = %q, want %q", got, want)
			}
			if code := apperr.CodeOf(err); code != apperr.Usage {
				t.Fatalf("code = %v, want usage", code)
			}
			hint, ok := apperr.HintOf(err)
			if !ok || hint.Text != "choose a longer or less common passphrase, or pass --weak to accept it" {
				t.Fatalf("hint = %+v, want the hint that names --weak", hint)
			}
			if prompts != 1 {
				t.Fatalf("prompted %d times, want the refusal right after the first entry", prompts)
			}
			if len(warnings) != 0 {
				t.Fatalf("a refused passphrase must not warn: %+v", warnings)
			}
			if chain.has {
				t.Fatal("a refused passphrase must not touch the keychain")
			}
			if _, serr := os.Stat(keyPath); !os.IsNotExist(serr) {
				t.Fatalf("a refused passphrase must not write a key file (stat: %v)", serr)
			}
		})
	}
}

// TestKeygenWeakPassphraseAcceptedAfterWarning: --weak accepts a weak phrase
// and warns with the reason, then writes the key.
func TestKeygenWeakPassphraseAcceptedAfterWarning(t *testing.T) {
	h := &testHooks{interactive: true, prompt: func(string) (string, error) { return "qwerty123456", nil }}
	keyPath := filepath.Join(t.TempDir(), "key")
	var warnings []config.Warning
	res, err := Keygen(h.keygen(KeygenOptions{
		Path: keyPath,
		Weak: true,
		Scan: noCryptScan,
		Warn: func(w config.Warning) { warnings = append(warnings, w) },
	}))
	if err != nil {
		t.Fatalf("--weak must accept the passphrase: %v", err)
	}
	if len(warnings) != 1 || warnings[0].Text != "weak passphrase (in the list of common passphrases); anyone who gets the config can guess the key" {
		t.Fatalf("warnings = %+v, want the weak-passphrase warning", warnings)
	}
	if res.Stored != KeyDestinationFile || res.Random {
		t.Fatalf("result = %+v, want a passphrase key in the file", res)
	}
	if res.Message() != "key stored at "+keyPath+" (mode 0600)" {
		t.Fatalf("message = %q", res.Message())
	}
	if _, err := os.Stat(keyPath); err != nil {
		t.Fatalf("key not written: %v", err)
	}
}

// TestKeygenChooseRandom: an interactive keygen asks which protection the key
// gets; a random answer writes a random key where the store decides, without
// ever asking for a passphrase.
func TestKeygenChooseRandom(t *testing.T) {
	chain := &fakeKeychain{available: true}
	h := &testHooks{interactive: true}
	keyPath := filepath.Join(t.TempDir(), "key")
	asked := false
	res, err := Keygen(h.keygen(KeygenOptions{
		Path: keyPath,
		Choose: func() (bool, error) {
			asked = true
			return true, nil
		},
		Scan:     noCryptScan,
		Keychain: chain,
	}))
	if err != nil {
		t.Fatalf("Keygen: %v", err)
	}
	if !asked {
		t.Fatal("the chooser was not asked")
	}
	if res.Stored != KeyDestinationKeychain || !res.Random {
		t.Fatalf("result = %+v, want a random key in the keychain", res)
	}
	if got, want := res.Message(), "key stored in the keychain"; got != want {
		t.Fatalf("message = %q, want %q", got, want)
	}
	if _, err := crypto.ParseKeyCache([]byte(chain.record)); err != nil || !chain.has {
		t.Fatalf("keychain record = %q (%v), want a random key cache", chain.record, err)
	}
	if _, serr := os.Stat(keyPath); !os.IsNotExist(serr) {
		t.Fatalf("a random key in the keychain must not write the key file (stat: %v)", serr)
	}
}

// TestKeygenChoosePassphrase: the passphrase answer runs the passphrase path,
// and the storage still follows availability: the keychain when there is one.
func TestKeygenChoosePassphrase(t *testing.T) {
	chain := &fakeKeychain{available: true}
	h := &testHooks{interactive: true, prompt: func(string) (string, error) { return strongPassphrase, nil }}
	keyPath := filepath.Join(t.TempDir(), "key")
	res, err := Keygen(h.keygen(KeygenOptions{
		Path:     keyPath,
		Choose:   func() (bool, error) { return false, nil },
		Scan:     noCryptScan,
		Keychain: chain,
	}))
	if err != nil {
		t.Fatalf("Keygen: %v", err)
	}
	if res.Stored != KeyDestinationKeychain || res.Random {
		t.Fatalf("result = %+v, want a passphrase key in the keychain", res)
	}
	rec, err := crypto.ParseKeyCache([]byte(chain.record))
	if err != nil {
		t.Fatalf("keychain record: %v", err)
	}
	want, err := crypto.DeriveKey(strongPassphrase, rec.Salt, crypto.CurrentParams)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(rec.Key, want) {
		t.Fatal("the keychain record does not hold the derived key")
	}
	if _, serr := os.Stat(keyPath); !os.IsNotExist(serr) {
		t.Fatalf("the keychain store must not write the key file (stat: %v)", serr)
	}
}

// TestKeygenRandomStoresInKeychainWhenAvailable: --random at a terminal and
// outside one both write the keychain when the machine has one.
func TestKeygenRandomStoresInKeychainWhenAvailable(t *testing.T) {
	for _, interactive := range []bool{false, true} {
		t.Run(map[bool]string{false: "outside a terminal", true: "at a terminal"}[interactive], func(t *testing.T) {
			chain := &fakeKeychain{available: true}
			keyPath := filepath.Join(t.TempDir(), "key")
			h := &testHooks{interactive: interactive}
			res, err := Keygen(h.keygen(KeygenOptions{
				Path:     keyPath,
				Random:   true,
				Scan:     noCryptScan,
				Keychain: chain,
			}))
			if err != nil {
				t.Fatalf("keygen --random: %v", err)
			}
			if res.Stored != KeyDestinationKeychain || !res.Random {
				t.Fatalf("result = %+v, want a random key in the keychain", res)
			}
			if got, want := res.Message(), "key stored in the keychain"; got != want {
				t.Fatalf("message = %q, want %q", got, want)
			}
			if _, err := crypto.ParseKeyCache([]byte(chain.record)); err != nil || !chain.has {
				t.Fatalf("keychain record missing or unreadable: %v", err)
			}
			if _, serr := os.Stat(keyPath); !os.IsNotExist(serr) {
				t.Fatalf("keychain storage must not write the key file (stat: %v)", serr)
			}
		})
	}
}

// TestKeygenRandomStoresInFileWhenKeychainUnavailable: with no keychain the
// key file receives the key, 0600, and the message names the path.
func TestKeygenRandomStoresInFileWhenKeychainUnavailable(t *testing.T) {
	keyPath := filepath.Join(t.TempDir(), "key")
	res, err := Keygen(KeygenOptions{
		Path:     keyPath,
		Random:   true,
		Scan:     noCryptScan,
		Keychain: &fakeKeychain{available: false},
	})
	if err != nil {
		t.Fatalf("keygen --random: %v", err)
	}
	if res.Stored != KeyDestinationFile || !res.Random {
		t.Fatalf("result = %+v, want a random key in the file", res)
	}
	if got, want := res.Message(), "key stored at "+keyPath+" (mode 0600)"; got != want {
		t.Fatalf("message = %q, want %q", got, want)
	}
	info, err := os.Stat(keyPath)
	if err != nil {
		t.Fatalf("key file: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("key file mode = %04o, want 0600", info.Mode().Perm())
	}
}

// TestKeygenRefusesExistingKeyWithoutForce: an existing key is refused unless
// --force is given, in the keychain or in the file, and the file key is not
// shadowed by a fresh keychain record either.
func TestKeygenRefusesExistingKeyWithoutForce(t *testing.T) {
	keyA := bytes.Repeat([]byte{1}, crypto.KeySize)
	salt := bytes.Repeat([]byte{2}, crypto.SaltSize)

	t.Run("in the keychain", func(t *testing.T) {
		chain := &fakeKeychain{available: true, has: true, record: keygenRecord(t, keyA, salt)}
		keyPath := filepath.Join(t.TempDir(), "key")
		_, err := Keygen(KeygenOptions{Path: keyPath, Random: true, Scan: noCryptScan, Keychain: chain})
		if err == nil || err.Error() != "key already exists in the keychain (use --force to overwrite)" {
			t.Fatalf("err = %v, want the keychain refusal", err)
		}
		if chain.record != keygenRecord(t, keyA, salt) {
			t.Fatal("a refused keygen must not touch the keychain record")
		}
	})

	t.Run("in the file beside an empty keychain", func(t *testing.T) {
		keyPath := filepath.Join(t.TempDir(), "key")
		if err := store.WriteKeyCache(keyPath, crypto.NewKeyCache(salt, keyA)); err != nil {
			t.Fatal(err)
		}
		chain := &fakeKeychain{available: true}
		_, err := Keygen(KeygenOptions{Path: keyPath, Random: true, Scan: noCryptScan, Keychain: chain})
		want := "key already exists at " + keyPath + " (use --force to overwrite)"
		if err == nil || err.Error() != want {
			t.Fatalf("err = %v, want %q", err, want)
		}
		if chain.has {
			t.Fatal("a refused keygen must not write a keychain record")
		}
	})
}

// TestKeygenRiskKeychain: the stranding judgment reads the existing key from
// the keychain when that is where it lives, and an unreadable record is an
// error rather than a silent overwrite.
func TestKeygenRiskKeychain(t *testing.T) {
	keyA := bytes.Repeat([]byte{1}, crypto.KeySize)
	keyB := bytes.Repeat([]byte{2}, crypto.KeySize)
	salt := bytes.Repeat([]byte{3}, crypto.SaltSize)
	noEnc := func() (bool, error) { return false, nil }
	enc := func() (bool, error) { return true, nil }

	chain := &fakeKeychain{available: true, has: true, record: keygenRecord(t, keyA, salt)}
	s := keygenStore{chain: chain}
	if risk, err := keygenRisk(false, s, keyA, enc); err != nil || risk {
		t.Fatalf("without --force: risk=%v err=%v, want false, nil", risk, err)
	}
	if risk, err := keygenRisk(true, s, keyA, enc); err != nil || risk {
		t.Fatalf("rewriting the same key: risk=%v err=%v, want false, nil", risk, err)
	}
	if risk, err := keygenRisk(true, s, keyB, noEnc); err != nil || risk {
		t.Fatalf("different key, no encrypted values: risk=%v err=%v, want false, nil", risk, err)
	}
	if risk, err := keygenRisk(true, s, keyB, enc); err != nil || !risk {
		t.Fatalf("different key with encrypted values: risk=%v err=%v, want true, nil", risk, err)
	}
	if risk, err := keygenRisk(true, s, nil, enc); err != nil || !risk {
		t.Fatalf("random key with encrypted values: risk=%v err=%v, want true, nil", risk, err)
	}

	chain.record = "not a key cache"
	_, err := keygenRisk(true, s, nil, enc)
	if err == nil || !strings.Contains(err.Error(), "unreadable") {
		t.Fatalf("an unreadable keychain record must be an error: %v", err)
	}
}

// TestKeygenRandomForceWarnsKeychainOverwrite: a forced random key over a
// keychain record with encrypted values in the configs warns and replaces it.
func TestKeygenRandomForceWarnsKeychainOverwrite(t *testing.T) {
	keyA := bytes.Repeat([]byte{1}, crypto.KeySize)
	salt := bytes.Repeat([]byte{2}, crypto.SaltSize)
	chain := &fakeKeychain{available: true, has: true, record: keygenRecord(t, keyA, salt)}
	keyPath := filepath.Join(t.TempDir(), "key")
	var warnings []config.Warning
	res, err := Keygen(KeygenOptions{
		Path:     keyPath,
		Random:   true,
		Force:    true,
		Keychain: chain,
		Scan: func() (CryptScan, error) {
			return CryptScan{Salt: salt, Sample: crypto.Sample{Name: "K", Value: "enc:v4:x"}}, nil
		},
		Warn: func(w config.Warning) { warnings = append(warnings, w) },
	})
	if err != nil {
		t.Fatalf("Keygen: %v", err)
	}
	if res.Stored != KeyDestinationKeychain {
		t.Fatalf("result = %+v, want the keychain", res)
	}
	if len(warnings) != 1 || warnings[0] != OverwriteWarning {
		t.Fatalf("warnings = %+v, want the overwrite warning", warnings)
	}
	if chain.record == keygenRecord(t, keyA, salt) {
		t.Fatal("a forced keygen must replace the keychain record")
	}
}

// TestKeygenKeychainWriteRefusal: a keychain that refuses the write fails in
// the key class and writes no key file.
func TestKeygenKeychainWriteRefusal(t *testing.T) {
	chain := &fakeKeychain{available: true, setErr: errors.New("access denied")}
	keyPath := filepath.Join(t.TempDir(), "key")
	_, err := Keygen(KeygenOptions{Path: keyPath, Random: true, Scan: noCryptScan, Keychain: chain})
	if err == nil || !strings.Contains(err.Error(), "cannot store the key in the keychain: access denied") {
		t.Fatalf("err = %v, want the keychain write refusal", err)
	}
	if code := apperr.CodeOf(err); code != apperr.Key {
		t.Fatalf("code = %v, want key", code)
	}
	if _, serr := os.Stat(keyPath); !os.IsNotExist(serr) {
		t.Fatal("a refused keychain write must not fall back to the key file")
	}
}

// TestKeygenKeychainReadRefusal: a keychain that refuses the read fails in the
// key class — without and with --force — instead of writing a key it could
// not see.
func TestKeygenKeychainReadRefusal(t *testing.T) {
	for _, force := range []bool{false, true} {
		chain := &fakeKeychain{available: true, getErr: errors.New("access denied")}
		keyPath := filepath.Join(t.TempDir(), "key")
		_, err := Keygen(KeygenOptions{Path: keyPath, Random: true, Force: force, Scan: noCryptScan, Keychain: chain})
		if err == nil || !strings.Contains(err.Error(), "cannot read the key from the keychain: access denied") {
			t.Fatalf("force=%v: err = %v, want the keychain read refusal", force, err)
		}
		if code := apperr.CodeOf(err); code != apperr.Key {
			t.Fatalf("force=%v: code = %v, want key", force, code)
		}
		if _, serr := os.Stat(keyPath); !os.IsNotExist(serr) {
			t.Fatalf("force=%v: an unreadable keychain must not write the key file (stat: %v)", force, serr)
		}
	}
}

// TestKeygenNonInteractiveRefusal: outside a terminal only --random works,
// and the refusal names the flag.
func TestKeygenNonInteractiveRefusal(t *testing.T) {
	_, err := Keygen(KeygenOptions{Path: filepath.Join(t.TempDir(), "key"), Scan: noCryptScan})
	if err == nil || err.Error() != "keygen is interactive; use --random" {
		t.Fatalf("err = %v, want the interactive refusal", err)
	}
	if code := apperr.CodeOf(err); code != apperr.Usage {
		t.Fatalf("code = %v, want usage", code)
	}
}

// TestKeygenChooseErrorPropagates: a cancelled chooser fails keygen and writes
// nothing.
func TestKeygenChooseErrorPropagates(t *testing.T) {
	h := &testHooks{interactive: true}
	keyPath := filepath.Join(t.TempDir(), "key")
	stop := errors.New("stopped")
	_, err := Keygen(h.keygen(KeygenOptions{
		Path:   keyPath,
		Choose: func() (bool, error) { return false, stop },
		Scan:   noCryptScan,
	}))
	if !errors.Is(err, stop) {
		t.Fatalf("err = %v, want the chooser error", err)
	}
	if _, serr := os.Stat(keyPath); !os.IsNotExist(serr) {
		t.Fatal("a cancelled chooser must not write a key")
	}
}
