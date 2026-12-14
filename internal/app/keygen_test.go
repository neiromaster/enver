package app

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/store"
)

func TestKeygenRisk(t *testing.T) {
	dir := t.TempDir()

	keyA := make([]byte, 32)
	keyB := make([]byte, 32)
	keyB[0] = 1

	keyPath := filepath.Join(dir, "key")

	noEnc := func() (bool, error) { return false, nil }
	enc := func() (bool, error) { return true, nil }

	risk, err := keygenRisk(true, keyPath, keyA, noEnc)
	if err != nil {
		t.Fatalf("keygenRisk: %v", err)
	}
	if risk {
		t.Fatal("no existing key file must not be a risk")
	}
	if err := store.WriteKeyCache(keyPath, crypto.NewKeyCache(make([]byte, 16), keyA)); err != nil {
		t.Fatal(err)
	}
	if risk, err = keygenRisk(false, keyPath, keyA, enc); err != nil {
		t.Fatal(err)
	} else if risk {
		t.Fatal("without --force there is no overwrite")
	}
	if risk, err = keygenRisk(true, keyPath, keyA, enc); err != nil {
		t.Fatal(err)
	} else if risk {
		t.Fatal("rewriting the same key must be safe")
	}
	if risk, err = keygenRisk(true, keyPath, keyB, noEnc); err != nil {
		t.Fatal(err)
	} else if risk {
		t.Fatal("different key with no encrypted values must not warn")
	}
	if risk, err = keygenRisk(true, keyPath, nil, noEnc); err != nil {
		t.Fatal(err)
	} else if risk {
		t.Fatal("random key with no encrypted values must not warn")
	}
	if risk, err = keygenRisk(true, keyPath, keyB, enc); err != nil {
		t.Fatal(err)
	} else if !risk {
		t.Fatal("different key with encrypted values must warn")
	}
	if risk, err = keygenRisk(true, keyPath, keyA, enc); err != nil {
		t.Fatal(err)
	} else if risk {
		t.Fatal("same key must stay safe even with encrypted values")
	}
	if risk, err = keygenRisk(true, keyPath, nil, enc); err != nil {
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
	if _, err := keygenRisk(true, keyPath, nil, func() (bool, error) { return true, nil }); err == nil {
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

	h.prompt = func(string) (string, error) { return "right-pass", nil }
	h.interactive = true

	var scan crypto.SaltScan
	if err := config.ScanCrypt(fixture, &scan); err != nil {
		t.Fatalf("ScanCrypt: %v", err)
	}
	salt, params, sample := scan.Result()

	err = Keygen(h.keygen(KeygenOptions{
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
	err := Keygen(h.keygen(KeygenOptions{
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
			err := Keygen(KeygenOptions{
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
