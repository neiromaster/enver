package main

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/store"
	"github.com/spf13/cobra"
)

func TestCompleteProfileForCryptAndDefault(t *testing.T) {
	en := newCLI()
	path := filepath.Join(t.TempDir(), "config.yaml")
	want := []string{"dev", "prod", "stage"}
	for _, p := range want {
		if err := config.UpsertProfile(path, p, config.Profile{Env: map[string]string{"A": "1"}}, false, false); err != nil {
			t.Fatal(err)
		}
	}

	// Completion reads the parsed root flags through the workspace, as a real
	// __complete run does.
	en.saveGlobalFlags(t)
	en.globalFlags.configPath = path
	en.globalFlags.global = true
	cmd := &cobra.Command{}

	for _, c := range []*cobra.Command{en.encryptCmd, en.decryptCmd, en.defaultCmd} {
		got, dir := c.ValidArgsFunction(cmd, nil, "")
		if dir != cobra.ShellCompDirectiveNoFileComp {
			t.Errorf("%s: directive=%v, want NoFileComp", c.Use, dir)
		}
		sort.Strings(got)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %v, want %v", c.Use, got, want)
		}
	}
}

// TestEncryptShortNamesSecretCandidates pins the Short wording: URL-embedded
// credentials joined the candidate set in v0.14, so the one-line help must not
// claim the mark is the only selector.
func TestEncryptShortNamesSecretCandidates(t *testing.T) {
	en := newCLI()
	if got, want := en.encryptCmd.Short, "Encrypt secret candidates in the config"; got != want {
		t.Fatalf("encryptCmd.Short = %q, want %q", got, want)
	}
}

// TestEncryptWithoutKeyNamesWhatItBlocked pins the fail-loudly row for the crypt
// commands: they reach app.ResolveKeyOrPrompt without resolve, so requireKey has
// to name the blocked keys itself, scoped to the profile the run rewrites.
func TestEncryptWithoutKeyNamesWhatItBlocked(t *testing.T) {
	en := newCLI()
	chdirTemp(t)
	en.saveGlobalFlags(t)
	// A fresh user config directory holds no key cache.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("ENVER_KEY", "")
	prevInteractive := en.interactive
	en.interactive = func() bool { return false }
	t.Cleanup(func() { en.interactive = prevInteractive })

	writeDoc(t, store.LocalPath(), fmt.Sprintf(
		"profiles:\n  work:\n    env:\n      TOKEN: %s\n      OTHER: %s\n  extra:\n    env:\n      HIDDEN: %s\n",
		ciphertext(t, "a"), ciphertext(t, "b"), ciphertext(t, "c")))

	cmd := &cobra.Command{}
	cmd.Flags().Bool("all", false, "")
	err := en.encryptCmd.RunE(cmd, []string{"work"})
	if !errors.Is(err, app.ErrNoKey) {
		t.Fatalf("want app.ErrNoKey, got %v", err)
	}
	if !strings.Contains(err.Error(), "encrypted: OTHER, TOKEN") {
		t.Fatalf("the failure must name the blocked keys sorted, got: %v", err)
	}

	// A run naming no profile writes the user config unless pinned; the
	// fixture lives in ./.enver.yaml.
	en.globalFlags.local = true
	if err := en.encryptCmd.RunE(cmd, nil); !strings.Contains(err.Error(), "HIDDEN, OTHER, TOKEN") {
		t.Fatalf("an all-profile run must name every blocked key, got: %v", err)
	}
}

// TestEncryptRefusalsCarryTheirNextStep: the refusals of encrypt about a key
// state the fact alone and carry the next step apart, as every refusal about
// a key does. With no key the next step is the one of a missing key; with a
// key that cannot seal it names the two ways to get one that can.
func TestEncryptRefusalsCarryTheirNextStep(t *testing.T) {
	en := newCLI()
	chdirTemp(t)
	en.saveGlobalFlags(t)
	// A fresh user config directory holds no key cache.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	prevInteractive := en.interactive
	en.interactive = func() bool { return false }
	t.Cleanup(func() { en.interactive = prevInteractive })
	en.globalFlags.local = true

	writeDoc(t, store.LocalPath(), fmt.Sprintf("profiles:\n  work:\n    env:\n      ~TOKEN: %s\n", ciphertext(t, "a")))
	cmd := &cobra.Command{}
	cmd.Flags().Bool("all", false, "")

	t.Setenv("ENVER_KEY", "")
	err := en.encryptCmd.RunE(cmd, []string{"work"})
	if got, want := err.Error(), "no key found (encrypted: TOKEN)"; got != want {
		t.Fatalf("without a key: the fact = %q, want %q", got, want)
	}
	var typed *apperr.Error
	if !errors.As(err, &typed) || typed.Hint.Text != app.NoKeyHint {
		t.Fatalf("without a key: the next step must be the one of a missing key, got %v", err)
	}

	// A key passed inline reads but cannot seal: it carries no salt.
	t.Setenv("ENVER_KEY", base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32)))
	err = en.encryptCmd.RunE(cmd, []string{"work"})
	if err == nil {
		t.Fatal("a key without salt must not seal")
	}
	if got, want := err.Error(), "ENVER_KEY carries no salt, so it cannot encrypt"; got != want {
		t.Fatalf("without salt: the fact = %q, want %q", got, want)
	}
	if !errors.As(err, &typed) || typed.Hint.Text != app.SaltlessKeyHint {
		t.Fatalf("without salt: the next step must be carried apart from the fact, got %v", err)
	}
}

func TestKeygenRandomIgnoresBrokenConfigs(t *testing.T) {
	en := newCLI()
	// --random is the non-interactive bootstrap path: with no key to overwrite
	// there is nothing to strand, so unreadable configs must not block it.
	dir := chdirTemp(t)
	en.saveGlobalFlags(t)
	en.globalFlags.configPath = filepath.Join(dir, "global.yaml")
	en.globalFlags.keyPath = filepath.Join(dir, "key")
	prev := en.keygenRandom
	en.keygenRandom = true
	t.Cleanup(func() { en.keygenRandom = prev })

	global := store.GlobalPath(en.globalFlags.configPath)
	if err := os.WriteFile(global, []byte("profiles:\n  p:\n    env:\n      TOKEN: enc:v2:YWJj\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.LocalPath(), []byte("[1, 2"), 0o644); err != nil {
		t.Fatal(err)
	}
	allowIfLocal(t, store.LocalPath())

	if err := en.keygenCmd.RunE(en.keygenCmd, nil); err != nil {
		t.Fatalf("keygen --random must not read configs when nothing can be stranded: %v", err)
	}
	if _, err := os.Stat(en.globalFlags.keyPath); err != nil {
		t.Fatalf("key not written: %v", err)
	}
}

func TestKeygenForceRejectsForeignEnc(t *testing.T) {
	// A forced overwrite cannot judge what it would strand while configs hold
	// values this build cannot read, so the risk-gating scan rejects them. A
	// value in the retired format counts: it was every encrypted value until
	// the current format, and the new key could never read it.
	for name, value := range map[string]string{
		"an older format":    "enc:v2:YWJj",
		"the retired format": retiredV3,
	} {
		en := newCLI()
		dir := chdirTemp(t)
		en.saveGlobalFlags(t)
		en.globalFlags.configPath = filepath.Join(dir, "global.yaml")
		en.globalFlags.keyPath = filepath.Join(dir, "key")
		prev := en.keygenRandom
		en.keygenRandom = true
		t.Cleanup(func() { en.keygenRandom = prev })

		if err := store.GenerateKey(en.globalFlags.keyPath, true); err != nil {
			t.Fatal(err)
		}
		if err := en.keygenCmd.Flags().Set("force", "true"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = en.keygenCmd.Flags().Set("force", "false") })

		global := store.GlobalPath(en.globalFlags.configPath)
		cfgContent := "profiles:\n  p:\n    env:\n      TOKEN: " + value + "\n"
		if err := os.WriteFile(global, []byte(cfgContent), 0o644); err != nil {
			t.Fatal(err)
		}

		if err := en.keygenCmd.RunE(en.keygenCmd, nil); err == nil || !strings.Contains(err.Error(), "unsupported encrypted value") {
			t.Fatalf("%s: forced keygen must reject config with values this build cannot read, got: %v", name, err)
		}
	}
}

// retiredV3 is a well-formed value in the format releases before enc:v4 wrote,
// which binds no key name: what a config encrypted until then still holds.
const retiredV3 = "enc:v3:argon2id:1:8:1:MDEyMzQ1Njc4OWFiY2RlZgAAAAAAAAAAAAAAAH2P1qzQWBVc8e0kGquSH9SP1VpTdBQ="

// TestKeygenOverwriteWarnsBeforeStranding pins the warning a forced overwrite
// prints when the config holds values the new key could never read: the fact
// on one line, then the next step on its own line. The step is a sentence, so
// it names the command without flags of the session, even when the run was
// started with a flag that names the config.
func TestKeygenOverwriteWarnsBeforeStranding(t *testing.T) {
	en := newCLI()
	dir := chdirTemp(t)
	en.saveGlobalFlags(t)
	t.Setenv("XDG_CONFIG_HOME", dir)
	en.globalFlags.configPath = filepath.Join(dir, "global.yaml")
	en.globalFlags.keyPath = filepath.Join(dir, "key")
	en.globalFlags.noLocal = true
	prev := en.keygenRandom
	en.keygenRandom = true
	t.Cleanup(func() { en.keygenRandom = prev })

	global := store.GlobalPath(en.globalFlags.configPath)
	writeDoc(t, global, "profiles:\n  p:\n    env:\n      ~TOKEN: plain\n")
	// A key and a value sealed with it: the overwrite has something to strand.
	if err := en.keygenCmd.RunE(en.keygenCmd, nil); err != nil {
		t.Fatalf("keygen: %v", err)
	}
	if err := en.encryptCmd.RunE(en.encryptCmd, []string{"p", "--all"}); err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if err := en.keygenCmd.Flags().Set("force", "true"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = en.keygenCmd.Flags().Set("force", "false") })

	var stderr bytes.Buffer
	en.keygenCmd.SetErr(&stderr)
	t.Cleanup(func() { en.keygenCmd.SetErr(nil) })
	if err := en.keygenCmd.RunE(en.keygenCmd, nil); err != nil {
		t.Fatalf("keygen --force: %v", err)
	}

	want := "warning: overwriting the key makes existing encrypted values unreadable\n" +
		"  hint: run enver decrypt with the old key first to migrate\n"
	if got := stderr.String(); got != want {
		t.Fatalf("stderr = %q, want %q", got, want)
	}
}

func TestKeygenForceRejectsCorruptConfig(t *testing.T) {
	en := newCLI()
	// An unreadable config is as bad as a foreign one for the stranding
	// judgment: the forced overwrite cannot know what it would strand, so the
	// risk-gating scan fails loudly instead of clearing the way.
	dir := chdirTemp(t)
	en.saveGlobalFlags(t)
	en.globalFlags.configPath = filepath.Join(dir, "global.yaml")
	en.globalFlags.keyPath = filepath.Join(dir, "key")
	prev := en.keygenRandom
	en.keygenRandom = true
	t.Cleanup(func() { en.keygenRandom = prev })

	if err := store.GenerateKey(en.globalFlags.keyPath, true); err != nil {
		t.Fatal(err)
	}
	if err := en.keygenCmd.Flags().Set("force", "true"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = en.keygenCmd.Flags().Set("force", "false") })

	global := store.GlobalPath(en.globalFlags.configPath)
	if err := os.WriteFile(global, []byte("profiles: [\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	err := en.keygenCmd.RunE(en.keygenCmd, nil)
	if err == nil || !strings.Contains(err.Error(), "cannot scan configs for encrypted values") {
		t.Fatalf("forced keygen must fail loudly on a corrupt config, got: %v", err)
	}
	if !strings.Contains(err.Error(), "parse") {
		t.Fatalf("scan error should carry the underlying parse failure, got: %v", err)
	}
}

func TestKeygenReusesParamsFromConfig(t *testing.T) {
	en := newCLI()
	dir := chdirTemp(t)
	en.saveGlobalFlags(t)
	en.globalFlags.configPath = filepath.Join(dir, "global.yaml")

	salt := make([]byte, crypto.SaltSize)
	custom := crypto.Argon2Params{Time: 2, Memory: 16 * 1024, Threads: 1}
	key, err := crypto.DeriveKey("correct-horse-battery", salt, custom)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := crypto.EncryptValue("secret", "TOKEN", key, salt, custom)
	if err != nil {
		t.Fatal(err)
	}

	global := store.GlobalPath(en.globalFlags.configPath)
	cfgContent := "profiles:\n  p:\n    env:\n      TOKEN: " + enc + "\n"
	if err := os.WriteFile(global, []byte(cfgContent), 0o644); err != nil {
		t.Fatal(err)
	}

	scan, err := en.wsOf(nil).CryptScan()
	if err != nil {
		t.Fatalf("CryptScan: %v", err)
	}
	if scan.Salt == nil {
		t.Fatal("scan should detect encrypted values")
	}
	if scan.Params != custom {
		t.Fatalf("params = %+v, want %+v", scan.Params, custom)
	}

	en.globalFlags.keyPath = filepath.Join(dir, "key")
	oldPassword := en.promptPassword
	oldInteractive := en.interactive
	en.promptPassword = func(prompt string) (string, error) { return "correct-horse-battery", nil }
	en.interactive = func() bool { return true }
	t.Cleanup(func() {
		en.promptPassword = oldPassword
		en.interactive = oldInteractive
	})

	if err := en.keygenCmd.RunE(en.keygenCmd, nil); err != nil {
		t.Fatalf("keygen passphrase failed: %v", err)
	}

	derivedKey, err := crypto.DeriveKey("correct-horse-battery", salt, custom)
	if err != nil {
		t.Fatalf("derive key with custom params: %v", err)
	}
	n, err := config.DecryptFile(global, derivedKey, "")
	if err != nil {
		t.Fatalf("decrypt with derived key: %v", err)
	}
	if n != 1 {
		t.Fatalf("decrypted %d values, want 1", n)
	}
}

func TestKeygenVerifiesPassphraseAgainstConfig(t *testing.T) {
	en := newCLI()
	dir := chdirTemp(t)
	en.saveGlobalFlags(t)
	en.globalFlags.configPath = filepath.Join(dir, "global.yaml")
	en.globalFlags.keyPath = filepath.Join(dir, "key")

	// Cheap params keep the derivation fast; the format is what matters.
	params := crypto.Argon2Params{Time: 2, Memory: 16 * 1024, Threads: 1}
	salt := []byte("0123456789abcdef")
	right, err := crypto.DeriveKey("correct-horse-battery", salt, params)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := crypto.EncryptValue("secret", "TOKEN", right, salt, params)
	if err != nil {
		t.Fatal(err)
	}
	global := store.GlobalPath(en.globalFlags.configPath)
	if err := os.WriteFile(global, []byte("profiles:\n  p:\n    env:\n      TOKEN: "+enc+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	oldPassword := en.promptPassword
	oldInteractive := en.interactive
	en.interactive = func() bool { return true }
	t.Cleanup(func() {
		en.promptPassword = oldPassword
		en.interactive = oldInteractive
	})

	// A mistyped passphrase derives the wrong key for the reused salt: keygen
	// must refuse instead of caching a key the values never open with.
	en.promptPassword = func(prompt string) (string, error) { return "wrong-horse-battery", nil }
	if err := en.keygenCmd.RunE(en.keygenCmd, nil); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("keygen with wrong passphrase: err=%v, want a mismatch error", err)
	}
	if _, err := os.Stat(en.globalFlags.keyPath); !os.IsNotExist(err) {
		t.Fatal("mismatched passphrase must not write a key file")
	}

	en.promptPassword = func(prompt string) (string, error) { return "correct-horse-battery", nil }
	if err := en.keygenCmd.RunE(en.keygenCmd, nil); err != nil {
		t.Fatalf("keygen with right passphrase: %v", err)
	}
	key, _, err := store.LoadKey(en.globalFlags.keyPath)
	if err != nil {
		t.Fatalf("load written key: %v", err)
	}
	plain, err := crypto.DecryptValue(enc, "TOKEN", key)
	if err != nil || plain != "secret" {
		t.Fatalf("decrypt with written key = (%q, %v), want (secret, nil)", plain, err)
	}
}

// TestKeygenDeclinedConfirmAbortsCleanly pins the abort contract: declining the
// stranding confirm is a choice, not a failure — keygen exits 0 with the shared
// abort notice and leaves the old key in place.
func TestKeygenDeclinedConfirmAbortsCleanly(t *testing.T) {
	en := newCLI()
	dir := chdirTemp(t)
	en.saveGlobalFlags(t)
	en.globalFlags.configPath = filepath.Join(dir, "global.yaml")
	en.globalFlags.keyPath = filepath.Join(dir, "key")

	params := crypto.Argon2Params{Time: 2, Memory: 16 * 1024, Threads: 1}
	salt := []byte("0123456789abcdef")
	right, err := crypto.DeriveKey("correct-horse-battery", salt, params)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := crypto.EncryptValue("secret", "TOKEN", right, salt, params)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.GlobalPath(en.globalFlags.configPath), []byte("profiles:\n  p:\n    env:\n      TOKEN: "+enc+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := store.GenerateKey(en.globalFlags.keyPath, true); err != nil {
		t.Fatal(err)
	}
	staleKey, _, err := store.LoadKey(en.globalFlags.keyPath)
	if err != nil {
		t.Fatal(err)
	}

	oldPassword, oldInteractive, oldConfirm := en.promptPassword, en.interactive, en.uiConfirm
	en.interactive = func() bool { return true }
	en.promptPassword = func(prompt string) (string, error) { return "wrong-horse-battery", nil }
	en.uiConfirm = func(string, bool) (bool, error) { return false, nil }
	t.Cleanup(func() {
		en.promptPassword, en.interactive, en.uiConfirm = oldPassword, oldInteractive, oldConfirm
	})
	if err := en.keygenCmd.Flags().Set("force", "true"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = en.keygenCmd.Flags().Set("force", "false") })

	var out bytes.Buffer
	en.keygenCmd.SetOut(&out)
	t.Cleanup(func() { en.keygenCmd.SetOut(nil) })

	if err := en.keygenCmd.RunE(en.keygenCmd, nil); err != nil {
		t.Fatalf("declined confirm must exit 0, got: %v", err)
	}
	if !strings.Contains(out.String(), "aborted") {
		t.Fatalf("output = %q, want the abort notice", out.String())
	}
	keptKey, _, err := store.LoadKey(en.globalFlags.keyPath)
	if err != nil || !bytes.Equal(staleKey, keptKey) {
		t.Fatal("declined confirm must leave the old key in place")
	}
}

func TestKeygenPath(t *testing.T) {
	en := newCLI()
	en.saveGlobalFlags(t)
	en.globalFlags.keyPath = ""
	if got, want := keygenPath(en.wsOf(nil)), store.KeyPath(); got != want {
		t.Fatalf("default keygen path = %q, want %q", got, want)
	}
	en.globalFlags.keyPath = "/custom/key"
	if got := keygenPath(en.wsOf(nil)); got != "/custom/key" {
		t.Fatalf("keygen path with --key = %q, want /custom/key", got)
	}
}

func TestKeygenForceMatchingPassphraseSkipsStrandingConfirm(t *testing.T) {
	en := newCLI()
	dir := chdirTemp(t)
	en.saveGlobalFlags(t)
	en.globalFlags.configPath = filepath.Join(dir, "global.yaml")
	en.globalFlags.keyPath = filepath.Join(dir, "key")

	params := crypto.Argon2Params{Time: 2, Memory: 16 * 1024, Threads: 1}
	salt := []byte("0123456789abcdef")
	right, err := crypto.DeriveKey("correct-horse-battery", salt, params)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := crypto.EncryptValue("secret", "TOKEN", right, salt, params)
	if err != nil {
		t.Fatal(err)
	}
	global := store.GlobalPath(en.globalFlags.configPath)
	if err := os.WriteFile(global, []byte("profiles:\n  p:\n    env:\n      TOKEN: "+enc+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A stale random key cache: force-overwriting it with the matching
	// passphrase key is recovery, not stranding.
	if err := store.GenerateKey(en.globalFlags.keyPath, true); err != nil {
		t.Fatal(err)
	}

	oldPassword, oldInteractive, oldConfirm := en.promptPassword, en.interactive, en.uiConfirm
	en.interactive = func() bool { return true }
	en.promptPassword = func(prompt string) (string, error) { return "correct-horse-battery", nil }
	en.uiConfirm = func(msg string, _ bool) (bool, error) {
		t.Errorf("matching passphrase must not be confirmed as stranding: %q", msg)
		return false, nil
	}
	t.Cleanup(func() {
		en.promptPassword, en.interactive, en.uiConfirm = oldPassword, oldInteractive, oldConfirm
	})
	if err := en.keygenCmd.Flags().Set("force", "true"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = en.keygenCmd.Flags().Set("force", "false") })

	if err := en.keygenCmd.RunE(en.keygenCmd, nil); err != nil {
		t.Fatalf("keygen --force with matching passphrase: %v", err)
	}
	key, _, err := store.LoadKey(en.globalFlags.keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if plain, derr := crypto.DecryptValue(enc, "TOKEN", key); derr != nil || plain != "secret" {
		t.Fatalf("decrypt with installed key = (%q, %v), want (secret, nil)", plain, derr)
	}
}

func TestKeygenForceWrongPassphraseConfirmsStranding(t *testing.T) {
	en := newCLI()
	dir := chdirTemp(t)
	en.saveGlobalFlags(t)
	en.globalFlags.configPath = filepath.Join(dir, "global.yaml")
	en.globalFlags.keyPath = filepath.Join(dir, "key")

	params := crypto.Argon2Params{Time: 2, Memory: 16 * 1024, Threads: 1}
	salt := []byte("0123456789abcdef")
	right, err := crypto.DeriveKey("correct-horse-battery", salt, params)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := crypto.EncryptValue("secret", "TOKEN", right, salt, params)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.GlobalPath(en.globalFlags.configPath), []byte("profiles:\n  p:\n    env:\n      TOKEN: "+enc+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := store.GenerateKey(en.globalFlags.keyPath, true); err != nil {
		t.Fatal(err)
	}

	confirmed := false
	oldPassword, oldInteractive, oldConfirm := en.promptPassword, en.interactive, en.uiConfirm
	en.interactive = func() bool { return true }
	en.promptPassword = func(prompt string) (string, error) { return "wrong-horse-battery", nil }
	en.uiConfirm = func(msg string, _ bool) (bool, error) {
		confirmed = true
		if !strings.Contains(msg, "strands") {
			t.Errorf("confirm prompt should say what overwriting does: %q", msg)
		}
		return true, nil
	}
	t.Cleanup(func() {
		en.promptPassword, en.interactive, en.uiConfirm = oldPassword, oldInteractive, oldConfirm
	})
	if err := en.keygenCmd.Flags().Set("force", "true"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = en.keygenCmd.Flags().Set("force", "false") })

	if err := en.keygenCmd.RunE(en.keygenCmd, nil); err != nil {
		t.Fatalf("accepted confirm must install the key: %v", err)
	}
	if !confirmed {
		t.Fatal("a wrong passphrase under --force really strands the values; it must go through the confirm gate")
	}
}

// TestCryptRefusesRemoteOnly pins encrypt and decrypt on a name only remote
// content provides: there is no user-layer copy to seal or open, so the commands
// point at the patch copy `add` creates instead of a bare not-found.
func TestCryptRefusesRemoteOnly(t *testing.T) {
	en := newCLI()
	en.remoteWriteFixture(t, "profiles:\n  ollama:\n    env:\n      MODEL: llama\n")
	const name = "llm/ollama"
	for _, tt := range []struct {
		verb string
		run  func(*cobra.Command, []string) error
	}{
		{"encrypt", en.encryptCmd.RunE},
		{"decrypt", en.decryptCmd.RunE},
	} {
		t.Run(tt.verb, func(t *testing.T) {
			err := tt.run(&cobra.Command{}, []string{name})
			if err == nil {
				t.Fatalf("%s on a remote-only name must refuse", tt.verb)
			}
			// The refusal names the remote in its fact and carries the add of
			// the patch copy as its next step, apart from the fact.
			for _, want := range []string{`remote "llm"`, "add a patch copy first"} {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("error = %q, want it to carry %q", err, want)
				}
			}
			step, ok := apperr.HintOf(err)
			if !ok || step.Run == nil || step.Run.Verb != "add" || !slices.Contains(step.Run.Args, name) {
				t.Fatalf("%s: next step = %+v, want the add of %s", tt.verb, step, name)
			}
		})
	}
}
