package tui

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/ui"
	"github.com/neiromaster/enver/internal/workspace"
)

// markNote flags a row whose value carries the secret mark but still sits in
// plaintext, so the encrypt step's output reads as a state and not as a
// failure.
const markNote = "~ marked, not encrypted"

// valueCrypter is the key and KDF era a write seals values under. One value
// carries one key, so both travel together and no caller can pair a key with an
// era it was not derived under.
type valueCrypter struct {
	Key    []byte
	Salt   []byte
	Params crypto.Argon2Params
}

// errSaltlessCrypter reports a crypter that can decrypt but not encrypt: the key
// came from ENVER_KEY, which carries no salt to seal new values under.
var errSaltlessCrypter = errors.New("this key cannot encrypt (ENVER_KEY carries no salt)")

// Seal seals plain as the value of key name under the crypter's key and era,
// which the save calls for every value that must be written encrypted. A key
// that carries no salt cannot seal, and the save reports its words as they are.
func (c *valueCrypter) Seal(name, plain string) (string, error) {
	if c.Salt == nil {
		return "", errSaltlessCrypter
	}
	return crypto.EncryptValue(plain, name, c.Key, c.Salt, c.Params)
}

// editCrypter resolves the crypter the editor writes with on first demand and
// remembers the answer. The key is loaded only when the session actually has
// something to seal or unseal: opening a profile that merely extends sealed
// content never prompts for a key, while a typed value replacing an inherited
// sealed row still gets the key it must be sealed under — the profile's own env
// is not what decides. An absent key, and a declined passphrase, which is the
// same absence, answer nil so the session carries on with the ciphertext in
// place; a wrong key is a misconfiguration and propagates.
type editCrypter struct {
	ws       *workspace.Workspace
	path     string
	resolved bool
	value    *valueCrypter
	err      error
}

func newEditCrypter(ws *workspace.Workspace, path string) *editCrypter {
	return &editCrypter{ws: ws, path: path}
}

// own answers the crypter a profile's own sealed values need to open for
// editing, or nil when the profile owns none.
func (c *editCrypter) own(prof config.Profile) (*valueCrypter, error) {
	if !slices.ContainsFunc(slices.Collect(maps.Values(prof.Env)), crypto.IsEncrypted) {
		return nil, nil
	}
	return c.resolve()
}

// sealing answers the crypter needed to seal keys, or nil when nothing has to be
// sealed. The keys come from the working copy, so a value typed over an inherited
// sealed row counts exactly as an own sealed value does.
func (c *editCrypter) sealing(keys []string) (*valueCrypter, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	return c.resolve()
}

func (c *editCrypter) resolve() (*valueCrypter, error) {
	if c.resolved {
		return c.value, c.err
	}
	c.resolved = true
	c.value, c.err = crypterFor(c.ws, c.path)
	if errors.Is(c.err, app.ErrNoKey) || errors.Is(c.err, ui.ErrCanceled) {
		c.value, c.err = nil, nil
	}
	return c.value, c.err
}

// crypterFor resolves the key and era for writing encrypted values in path. The
// era comes from the file itself: pairing CurrentParams with an existing salt
// would derive a different key and strand every value under it.
func crypterFor(ws *workspace.Workspace, path string) (*valueCrypter, error) {
	fileSalt, eraParams, sample, err := config.FirstSaltAndSample(path)
	if err != nil {
		return nil, err
	}
	key, salt, err := app.ResolveKeyOrPrompt(ws.Opts, func() ([]byte, crypto.Argon2Params, crypto.Sample, error) {
		return fileSalt, eraParams, sample, nil
	})
	if err != nil {
		return nil, err
	}
	params := eraParams
	if fileSalt == nil { // no encrypted value yet: nothing to match
		params = crypto.CurrentParams
	}
	return &valueCrypter{Key: key, Salt: salt, Params: params}, nil
}

// EncryptMarked runs the Secrets menu's Encrypt-now request against the file the
// Done commit just wrote: the commit put the mark into the file, and the mark is
// what ShouldEncrypt keys off. With no key at all and a terminal to ask on, the
// step offers to create one right there — the passphrase keygen — and goes on
// with the key it wrote. Any other key that cannot encrypt — a declined
// passphrase prompt or ENVER_KEY's saltless key — leaves the marks in place and
// only notes the plaintext, since the mark is a hint and never a condition for
// saving.
func EncryptMarked(ws *workspace.Workspace, path, profile string) error {
	return encryptMarked(ws, path, profile, ui.Confirm)
}

// encryptMarked is EncryptMarked with the question seam a test can answer.
func encryptMarked(ws *workspace.Workspace, path, profile string, confirm func(string, bool) (bool, error)) error {
	c, err := crypterFor(ws, path)
	switch {
	case errors.Is(err, app.ErrNoKey):
		c, err = offerKeygen(ws, path, confirm)
		if err == nil && c == nil {
			fmt.Printf("  %s — no key to encrypt with; the marks are saved\n", markNote)
			return nil
		}
	case errors.Is(err, ui.ErrCanceled):
		fmt.Printf("  %s — no key to encrypt with; the marks are saved\n", markNote)
		return nil
	}
	if err != nil {
		return err
	}
	if c.Salt == nil {
		fmt.Printf("  %s — ENVER_KEY carries no salt; the marks are saved\n", markNote)
		return nil
	}
	n, err := config.EncryptFile(path, c.Key, c.Salt, profile, false)
	if err != nil {
		return err
	}
	fmt.Printf("✓ encrypted %d value(s) in %s\n", n, path)
	return nil
}

// offerKeygen asks before creating the encryption key and answers the crypter
// the encrypt step goes on with, or nil when the offer was declined or could
// not be shown at all. It runs the same keygen `enver keygen` runs, with the
// session's key cache path, prompts and keychain, so a key created here is the
// very key the command would have written.
func offerKeygen(ws *workspace.Workspace, path string, confirm func(string, bool) (bool, error)) (*valueCrypter, error) {
	if ws.Opts.Interactive == nil || !ws.Opts.Interactive() || ws.Opts.Prompt == nil {
		return nil, nil
	}
	ok, err := confirm("No encryption key found. Create one now?", true)
	if err != nil || !ok {
		return nil, nil
	}
	res, err := app.Keygen(app.KeygenOptions{
		Path:        app.KeyCachePath(ws.Opts),
		Scan:        ws.CryptScan,
		Confirm:     confirm,
		Warn:        printKeygenWarning,
		Interactive: ws.Opts.Interactive,
		Prompt:      ws.Opts.Prompt,
		Choose:      ws.Opts.Choose,
		Keychain:    ws.Opts.Keychain,
	})
	if err != nil {
		return nil, err
	}
	fmt.Printf("✓ %s\n", res.Message())
	return crypterFor(ws, path)
}

// printKeygenWarning shows the warning keygen sends before a forced overwrite
// would strand encrypted values. The form never forces, so there is no such
// path here today; the seam exists so one added later cannot drop the warning.
func printKeygenWarning(w config.Warning) {
	fmt.Printf("  warning: %s\n", w.Text)
	if w.Hint.Text != "" {
		fmt.Printf("  hint: %s\n", w.Hint.Text)
	}
}
