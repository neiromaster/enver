package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/keys"
	"github.com/neiromaster/enver/internal/store"
)

func TestKeygenSelectsStoreAfterRead(t *testing.T) {
	t.Run("service unavailable", func(t *testing.T) {
		chain := &memKeychain{available: true, getErr: keys.ErrUnavailable}
		en, _ := newKeyCLI(t, chain)
		out, _, err := runKey(t, en, "", "keygen", "--random")
		if err != nil || chain.sets != 0 || !strings.Contains(out, "key stored at "+store.KeyPath()) {
			t.Fatalf("expected file storage, got %d keychain writes", chain.sets)
		}
		data, err := os.ReadFile(store.KeyPath())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := crypto.ParseKeyCache(data); err != nil {
			t.Fatal("missing valid file record")
		}
	})
	t.Run("empty keychain", func(t *testing.T) {
		chain := &memKeychain{available: true, getErr: keys.ErrNotFound}
		en, _ := newKeyCLI(t, chain)
		out, _, err := runKey(t, en, "", "keygen", "--random")
		if err != nil || chain.sets != 1 || !strings.Contains(out, "key stored in the keychain") {
			t.Fatal("expected keychain storage")
		}
		if _, err := os.Stat(store.KeyPath()); !os.IsNotExist(err) {
			t.Fatal("unexpected key file")
		}
	})
	t.Run("read denied", func(t *testing.T) {
		chain := &memKeychain{available: true, getErr: os.ErrPermission}
		en, _ := newKeyCLI(t, chain)
		out, _, err := runKey(t, en, "", "keygen", "--random")
		if err == nil || apperr.CodeOf(err) != apperr.Key || chain.sets != 0 || out != "" {
			t.Fatal("expected key error without a write or success message")
		}
		if _, err := os.Stat(store.KeyPath()); !os.IsNotExist(err) {
			t.Fatal("unexpected key file")
		}
	})
}

// keygenTerminal arms the prompts keygen needs: the passphrase prompt answers
// pass (or the prompt stub set by the test) and the menu reads from in.
func keygenTerminal(t *testing.T, en *cli, pass string, in string) *bytes.Buffer {
	t.Helper()
	menu := &bytes.Buffer{}
	prevInteractive, prevPassword := en.interactive, en.promptPassword
	prevAskable, prevIn, prevOut := en.askable, en.trustIn, en.trustOut
	en.interactive = func() bool { return true }
	en.promptPassword = func(string) (string, error) { return pass, nil }
	en.askable = func() bool { return true }
	en.trustIn = strings.NewReader(in)
	en.trustOut = menu
	t.Cleanup(func() {
		en.interactive, en.promptPassword = prevInteractive, prevPassword
		en.askable, en.trustIn, en.trustOut = prevAskable, prevIn, prevOut
	})
	return menu
}

// TestKeygenRandomStoresInKeychain: a random keygen writes the keychain when
// the machine has one, at a terminal and outside it, and leaves no key file.
func TestKeygenRandomStoresInKeychain(t *testing.T) {
	for _, interactive := range []bool{false, true} {
		t.Run(map[bool]string{false: "outside a terminal", true: "at a terminal"}[interactive], func(t *testing.T) {
			chain := &memKeychain{available: true}
			en, _ := newKeyCLI(t, chain)
			en.interactive = func() bool { return interactive }

			out, _, err := runKey(t, en, "", "keygen", "--random")
			if err != nil {
				t.Fatalf("keygen --random: %v", err)
			}
			if want := "✓ key stored in the keychain\n"; out != want {
				t.Fatalf("output = %q, want %q", out, want)
			}
			if !chain.hasRecord {
				t.Fatal("the keychain received no record")
			}
			if _, err := crypto.ParseKeyCache([]byte(chain.record)); err != nil {
				t.Fatalf("keychain record: %v", err)
			}
			if _, err := os.Stat(store.KeyPath()); !os.IsNotExist(err) {
				t.Fatalf("keychain storage must not write the key file (stat: %v)", err)
			}
		})
	}
}

// TestKeygenRandomWritesFileWithoutKeychain: with no keychain the key file
// receives the key, 0600, and the output names the path.
func TestKeygenRandomWritesFileWithoutKeychain(t *testing.T) {
	en, _ := newKeyCLI(t, &memKeychain{available: false})
	en.interactive = func() bool { return false }

	out, _, err := runKey(t, en, "", "keygen", "--random")
	if err != nil {
		t.Fatalf("keygen --random: %v", err)
	}
	want := "✓ key stored at " + store.KeyPath() + " (mode 0600)\n" +
		"Keep this file private. Commit encrypted configs, never the key.\n"
	if out != want {
		t.Fatalf("output = %q, want %q", out, want)
	}
	info, err := os.Stat(store.KeyPath())
	if err != nil {
		t.Fatalf("key file: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("key file mode = %04o, want 0600", info.Mode().Perm())
	}
}

// TestKeygenWeakPassphraseRefused: a common passphrase fails the check with
// its reason and the hint that names --weak; nothing is written.
func TestKeygenWeakPassphraseRefused(t *testing.T) {
	chain := &memKeychain{available: true}
	en, _ := newKeyCLI(t, chain)
	menu := keygenTerminal(t, en, "qwerty123456", "\r")

	_, stderr, err := runKey(t, en, "", "keygen")
	if err == nil {
		t.Fatal("a common passphrase must be refused without --weak")
	}
	if got, want := err.Error(), "passphrase is in the list of common passphrases"; got != want {
		t.Fatalf("error = %q, want %q", got, want)
	}
	if code := apperr.CodeOf(err); code != apperr.Usage {
		t.Fatalf("code = %v, want usage", code)
	}
	if hint, ok := apperr.HintOf(err); !ok || hint.Text != app.WeakHint {
		t.Fatalf("hint = %+v, want %q", hint, app.WeakHint)
	}
	if chain.hasRecord {
		t.Fatal("a refused passphrase must not touch the keychain")
	}
	if _, serr := os.Stat(store.KeyPath()); !os.IsNotExist(serr) {
		t.Fatalf("a refused passphrase must not write a key file (stat: %v)", serr)
	}
	if strings.Contains(stderr, "warning: weak passphrase") {
		t.Fatalf("a refused passphrase must not warn: %q", stderr)
	}
	if !strings.Contains(menu.String(), "Choose [1]:") {
		t.Fatalf("the protection menu was not shown: %q", menu.String())
	}
}

// TestKeygenWeakPassphraseAcceptedWithWeak: --weak accepts the phrase after
// the warning, and the key is written.
func TestKeygenWeakPassphraseAcceptedWithWeak(t *testing.T) {
	en, _ := newKeyCLI(t, &memKeychain{available: false})
	keygenTerminal(t, en, "qwerty123456", "\r")

	out, stderr, err := runKey(t, en, "", "keygen", "--weak")
	if err != nil {
		t.Fatalf("keygen --weak: %v", err)
	}
	want := "warning: weak passphrase (in the list of common passphrases); anyone who gets the config can guess the key\n"
	if stderr != want {
		t.Fatalf("stderr = %q, want %q", stderr, want)
	}
	if !strings.Contains(out, "key stored at "+store.KeyPath()) {
		t.Fatalf("output = %q, want the stored line", out)
	}
	if _, err := os.Stat(store.KeyPath()); err != nil {
		t.Fatalf("key file not written: %v", err)
	}
}

// TestKeygenShortPassphraseRefused: a phrase under 12 characters is refused
// before the other rules.
func TestKeygenShortPassphraseRefused(t *testing.T) {
	en, _ := newKeyCLI(t, &memKeychain{available: false})
	keygenTerminal(t, en, "hunter2pass", "\r")

	_, _, err := runKey(t, en, "", "keygen")
	if err == nil || err.Error() != "passphrase must be at least 12 characters" {
		t.Fatalf("err = %v, want the length refusal", err)
	}
}

// TestKeygenAskProtectionMenu: an interactive keygen without --random shows
// the two options, and choosing Random writes a random key without asking for
// a passphrase.
func TestKeygenAskProtectionMenu(t *testing.T) {
	chain := &memKeychain{available: true}
	en, _ := newKeyCLI(t, chain)
	menu := keygenTerminal(t, en, "", "2\n")
	en.promptPassword = func(string) (string, error) {
		t.Error("the Random choice must not ask for a passphrase")
		return "", errors.New("unexpected prompt")
	}

	out, _, err := runKey(t, en, "", "keygen")
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	wantMenu := "How should the key be protected?\n" +
		"  1. Passphrase — recover it on any machine\n" +
		"  2. Random    — stronger, but you must keep the key yourself\n" +
		"Choose [1]: "
	if menu.String() != wantMenu {
		t.Fatalf("menu = %q, want %q", menu.String(), wantMenu)
	}
	if !strings.Contains(out, "key stored in the keychain") {
		t.Fatalf("output = %q, want the keychain line", out)
	}
	if !chain.hasRecord {
		t.Fatal("choosing Random must store a key in the keychain")
	}
}

// TestKeygenAskProtectionDefaultIsPassphrase: pressing Enter at the menu takes
// the passphrase, and the phrase is checked.
func TestKeygenAskProtectionDefaultIsPassphrase(t *testing.T) {
	en, _ := newKeyCLI(t, &memKeychain{available: false})
	keygenTerminal(t, en, "correct-horse-battery", "\r")

	out, _, err := runKey(t, en, "", "keygen")
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	if !strings.Contains(out, "key stored at "+store.KeyPath()) {
		t.Fatalf("output = %q, want the key file line", out)
	}
	if !strings.Contains(out, "Recovery:") {
		t.Fatalf("a passphrase key must name the recovery path: %q", out)
	}
	if _, err := os.Stat(store.KeyPath()); err != nil {
		t.Fatalf("key file not written: %v", err)
	}
}

// TestKeygenRefusesExistingKey: an existing key is refused without --force,
// in the keychain and in the file.
func TestKeygenRefusesExistingKey(t *testing.T) {
	t.Run("in the keychain", func(t *testing.T) {
		key, salt := keyPair(1)
		chain := &memKeychain{available: true, hasRecord: true, record: keyRecord(t, salt, key)}
		en, _ := newKeyCLI(t, chain)
		_, _, err := runKey(t, en, "", "keygen", "--random")
		if err == nil || err.Error() != "key already exists in the keychain (use --force to overwrite)" {
			t.Fatalf("err = %v, want the keychain refusal", err)
		}
	})
	t.Run("in the file", func(t *testing.T) {
		en, _ := newKeyCLI(t, &memKeychain{available: false})
		if err := store.GenerateKey(store.KeyPath(), true); err != nil {
			t.Fatal(err)
		}
		_, _, err := runKey(t, en, "", "keygen", "--random")
		want := "key already exists at " + store.KeyPath() + " (use --force to overwrite)"
		if err == nil || err.Error() != want {
			t.Fatalf("err = %v, want %q", err, want)
		}
	})
}

// TestKeygenExplicitKeyFileIgnoresKeychain: --key names the file keygen
// writes, even when the machine has a keychain.
func TestKeygenExplicitKeyFileIgnoresKeychain(t *testing.T) {
	chain := &memKeychain{available: true}
	en, _ := newKeyCLI(t, chain)
	keyPath := filepath.Join(t.TempDir(), "explicit-key")

	out, _, err := runKey(t, en, "", "keygen", "--random", "--key", keyPath)
	if err != nil {
		t.Fatalf("keygen --random --key: %v", err)
	}
	if chain.hasRecord {
		t.Fatal("an explicit --key must not write the keychain")
	}
	if !strings.Contains(out, "key stored at "+keyPath) {
		t.Fatalf("output = %q, want the explicit path", out)
	}
	if _, err := os.Stat(keyPath); err != nil {
		t.Fatalf("key file at --key: %v", err)
	}
}
