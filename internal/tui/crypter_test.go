package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/keys"
	"github.com/neiromaster/enver/internal/store"
	"github.com/neiromaster/enver/internal/ui"
	"github.com/neiromaster/enver/internal/workspace"
)

// promptLines answers the passphrase prompts in order, repeating the last one.
func promptLines(lines ...string) func(string) (string, error) {
	i := 0
	return func(string) (string, error) {
		if i >= len(lines) {
			return lines[len(lines)-1], nil
		}
		p := lines[i]
		i++
		return p, nil
	}
}

// keygenSession is a marked-plaintext profile and a session that can ask: the
// terminal is there, the passphrase prompt is the test's, the key cache lives
// in the test's directory and no key exists yet.
func keygenSession(t *testing.T, pass ...string) (ws *workspace.Workspace, path, keyPath string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("ENVER_KEY", "")
	// A fresh user config directory holds no key cache.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	// The key cache is the default one, under the fresh user config directory:
	// an explicit --key names a file that must exist, which no missing-key
	// session has.
	keyPath = store.KeyPath()
	ws = workspace.Describe(workspace.Flags{})
	ws.Opts.Interactive = func() bool { return true }
	ws.Opts.Prompt = promptLines(pass...)
	path = filepath.Join(dir, "config.yaml")
	if err := config.UpsertProfile(path, "p", config.Profile{
		Env:    map[string]string{"TOKEN": "plain-value"},
		Marked: map[string]bool{"TOKEN": true},
	}, false, false); err != nil {
		t.Fatal(err)
	}
	return ws, path, keyPath
}

// TestEncryptMarkedOffersToCreateTheKey pins the form's way out of the missing
// key: instead of only noting the plaintext, the step asks and runs the
// passphrase keygen, then seals the marked value under the key it wrote.
func TestEncryptMarkedOffersToCreateTheKey(t *testing.T) {
	ws, path, keyPath := keygenSession(t, "pass-phrase-1")
	var asked string
	confirm := func(q string, _ bool) (bool, error) {
		asked = q
		return true, nil
	}
	var err error
	out := captureStdout(t, func() { err = encryptMarked(ws, path, "p", confirm) })
	if err != nil {
		t.Fatalf("offer accepted: %v\n%s", err, out)
	}
	if want := "No encryption key found. Create one now?"; asked != want {
		t.Fatalf("offer = %q, want %q", asked, want)
	}
	if !strings.Contains(out, "✓ key stored at "+keyPath+" (mode 0600)") {
		t.Fatalf("the step must say where the key lives:\n%s", out)
	}
	if !strings.Contains(out, "✓ encrypted 1 value(s) in "+path) {
		t.Fatalf("the step must report the encryption:\n%s", out)
	}
	key, _, err := store.LoadKey(keyPath)
	if err != nil {
		t.Fatalf("key cache: %v", err)
	}
	got, _, _, err := config.ReadProfile(path, "p")
	if err != nil {
		t.Fatal(err)
	}
	if !crypto.IsEncrypted(got.Env["TOKEN"]) || !got.Marked["TOKEN"] {
		t.Fatalf("the marked value must be sealed with its mark kept: env=%#v marks=%#v", got.Env, got.Marked)
	}
	plain, err := crypto.DecryptValue(got.Env["TOKEN"], "TOKEN", key)
	if err != nil || plain != "plain-value" {
		t.Fatalf("round trip = %q, %v; want the saved plaintext", plain, err)
	}
}

// TestEncryptMarkedDeclinedKeygenKeepsMarks pins the declined and the
// abandoned offer: the marks stay saved, the value stays plaintext, no key
// file appears, and the step still succeeds with the plaintext note.
func TestEncryptMarkedDeclinedKeygenKeepsMarks(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"declined", nil},
		{"abandoned", ui.ErrCanceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws, path, keyPath := keygenSession(t, "pass-phrase-1")
			asked := false
			confirm := func(string, bool) (bool, error) {
				asked = true
				return false, tc.err
			}
			var err error
			out := captureStdout(t, func() { err = encryptMarked(ws, path, "p", confirm) })
			if err != nil {
				t.Fatalf("a declined offer must not fail the encrypt step: %v", err)
			}
			if !asked {
				t.Fatal("the offer was never shown")
			}
			if _, statErr := os.Stat(keyPath); !os.IsNotExist(statErr) {
				t.Fatalf("a declined offer must not write a key: stat err = %v", statErr)
			}
			if !strings.Contains(out, "no key to encrypt with; the marks are saved") {
				t.Fatalf("the plaintext note is missing:\n%s", out)
			}
			got, _, _, err := config.ReadProfile(path, "p")
			if err != nil {
				t.Fatal(err)
			}
			if got.Env["TOKEN"] != "plain-value" || !got.Marked["TOKEN"] {
				t.Fatalf("the mark must stay saved with the value plaintext: env=%#v marks=%#v", got.Env, got.Marked)
			}
		})
	}
}

// TestEncryptMarkedWithoutATerminalDoesNotOffer pins the non-interactive run:
// nothing can answer the question, so the step notes the plaintext exactly as
// before and never asks.
func TestEncryptMarkedWithoutATerminalDoesNotOffer(t *testing.T) {
	ws, path, keyPath := keygenSession(t, "pass-phrase-1")
	ws.Opts.Interactive = func() bool { return false }
	confirm := func(string, bool) (bool, error) {
		t.Fatal("a session without a terminal must not be asked")
		return false, nil
	}
	var err error
	out := captureStdout(t, func() { err = encryptMarked(ws, path, "p", confirm) })
	if err != nil {
		t.Fatalf("no terminal: %v", err)
	}
	if !strings.Contains(out, "no key to encrypt with; the marks are saved") {
		t.Fatalf("the plaintext note is missing:\n%s", out)
	}
	if _, statErr := os.Stat(keyPath); !os.IsNotExist(statErr) {
		t.Fatalf("no key must be written: stat err = %v", statErr)
	}
}

// TestEncryptMarkedKeygenMismatchReportsIt pins that a keygen the user
// interrupted with mismatched passphrases fails loudly: the mark stays, no key
// is cached, and the error names the cause.
func TestEncryptMarkedKeygenMismatchReportsIt(t *testing.T) {
	ws, path, keyPath := keygenSession(t, "correct-horse-battery", "battery-horse-correct")
	confirm := func(string, bool) (bool, error) { return true, nil }
	var err error
	captureStdout(t, func() { err = encryptMarked(ws, path, "p", confirm) })
	if err == nil || !strings.Contains(err.Error(), "passphrases do not match") {
		t.Fatalf("err = %v, want the passphrase mismatch", err)
	}
	if _, statErr := os.Stat(keyPath); !os.IsNotExist(statErr) {
		t.Fatalf("a mismatched keygen must not write a key: stat err = %v", statErr)
	}
	got, _, _, rerr := config.ReadProfile(path, "p")
	if rerr != nil {
		t.Fatal(rerr)
	}
	if got.Env["TOKEN"] != "plain-value" || !got.Marked["TOKEN"] {
		t.Fatalf("the mark must stay saved with the value plaintext: env=%#v marks=%#v", got.Env, got.Marked)
	}
}

type tuiKeychain struct {
	available bool
	record    string
	has       bool
}

func (c *tuiKeychain) Available() bool { return c.available }
func (c *tuiKeychain) Get() (string, error) {
	if !c.has {
		return "", keys.ErrNotFound
	}
	return c.record, nil
}
func (c *tuiKeychain) Set(record string) error { c.record, c.has = record, true; return nil }
func (c *tuiKeychain) Delete() error           { c.record, c.has = "", false; return nil }

// TestEncryptMarkedStoresTheNewKeyInTheKeychain pins the storage wiring of the
// editor's offer: a session with a keychain writes the new key there and says
// so, and no key file appears.
func TestEncryptMarkedStoresTheNewKeyInTheKeychain(t *testing.T) {
	ws, path, keyPath := keygenSession(t, "correct-horse-battery")
	chain := &tuiKeychain{available: true}
	ws.Opts.Keychain = chain
	confirm := func(string, bool) (bool, error) { return true, nil }
	var err error
	out := captureStdout(t, func() { err = encryptMarked(ws, path, "p", confirm) })
	if err != nil {
		t.Fatalf("offer accepted: %v\n%s", err, out)
	}
	if !strings.Contains(out, "✓ key stored in the keychain\n") {
		t.Fatalf("the step must say the key went to the keychain:\n%s", out)
	}
	if !chain.has {
		t.Fatal("the keychain received no record")
	}
	if _, serr := os.Stat(keyPath); !os.IsNotExist(serr) {
		t.Fatalf("keychain storage must not write the key file (stat: %v)", serr)
	}
}
