package main

import (
	"errors"
	"fmt"
	"slices"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/keys"
	"github.com/neiromaster/enver/internal/tui"
	"github.com/neiromaster/enver/internal/workspace"
	"github.com/spf13/cobra"
)

// sessionKeygen is the keygen a session runs from inside another command: the
// key cache path, prompts, protection question and keychain of the command. A
// --key flag names the key in use, so the keychain stays out of it, as for
// the keygen command itself. Random, Weak and Force stay the caller's to set.
func (en *cli) sessionKeygen(ws *workspace.Workspace, warn func(config.Warning)) app.KeygenOptions {
	var chain keys.Keychain
	if ws.Opts.KeyPath == "" {
		chain = ws.Opts.Keychain
	}
	return app.KeygenOptions{
		Path:        keygenPath(ws),
		Scan:        ws.CryptScan,
		Confirm:     en.uiConfirm,
		Warn:        warn,
		Interactive: ws.Opts.Interactive,
		Prompt:      ws.Opts.Prompt,
		Choose:      ws.Opts.Choose,
		Keychain:    chain,
	}
}

// createKey runs the keygen the offers share with the command, printing the
// same summary line. It answers whether a key was written: a declined keygen
// confirm, a path the offers never take, writes none.
func (en *cli) createKey(cmd *cobra.Command, ws *workspace.Workspace) (bool, error) {
	res, err := app.Keygen(en.sessionKeygen(ws, func(warning config.Warning) {
		en.renderWarnings(cmd.ErrOrStderr(), warning)
	}))
	if errors.Is(err, app.ErrAborted) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err := fmt.Fprintf(cmd.OutOrStdout(), "✓ %s\n", res.Message()); err != nil {
		return false, err
	}
	return true, nil
}

// encryptCanOffer reports whether the encrypt command can ask to create the
// key it found missing: only a terminal can answer the question.
func encryptCanOffer(ws *workspace.Workspace) bool {
	return ws.Opts.Interactive != nil && ws.Opts.Interactive() && ws.Opts.Prompt != nil
}

// offerEncryptKey asks before creating the key an encrypt run found missing
// and answers whether it was created: false when the offer was declined or
// cancelled.
func (en *cli) offerEncryptKey(cmd *cobra.Command, ws *workspace.Workspace) (bool, error) {
	ok, err := en.uiConfirm(app.NoKeyQuestion, true)
	if err != nil || !ok {
		return false, nil
	}
	return en.createKey(cmd, ws)
}

// markedPlaintextBefore lists the marked plaintext keys path holds for
// profile as the file stands before a session's save. A file that is not
// there yet, or cannot be read, holds none: the save is what reports a file
// it cannot write.
func markedPlaintextBefore(path, profile string, explicit bool) []string {
	cfg, err := config.LoadTarget(path, explicit)
	if err != nil {
		return nil
	}
	return config.MarkedPlaintextKeys(cfg, profile)
}

// saveEncryptQuestion asks whether to encrypt the marked plaintext values a
// save introduced; with no key at hand the creating of the key is folded into
// the same answer, so marking a value and saving is one step to sealed.
func saveEncryptQuestion(n int, keyAtHand bool) string {
	them := "them"
	if n == 1 {
		them = "it"
	}
	if keyAtHand {
		return fmt.Sprintf("%s. Encrypt %s now?", plaintextFact(n), them)
	}
	return fmt.Sprintf("%s. Create an encryption key and encrypt %s now?", plaintextFact(n), them)
}

// offerEncryptSaved offers to encrypt the marked plaintext values a save has
// just introduced into profile: one question that covers creating the key
// when none resolves, so marking a value and saving is the whole path to
// sealed. before names the marked plaintext keys the file held for the
// profile before the save; a save that introduces none offers nothing, so
// declining once is not asked again on every later save. A key that resolves
// but cannot seal makes no offer either: the encrypt step would only note the
// marks. Any failure here comes after the save and is the caller's to wrap.
func (en *cli) offerEncryptSaved(cmd *cobra.Command, ws *workspace.Workspace, path, profile string, before []string) error {
	explicit := ws.File != ""
	cfg, err := config.LoadTarget(path, explicit)
	if err != nil {
		return err
	}
	after := config.MarkedPlaintextKeys(cfg, profile)
	if !slices.ContainsFunc(after, func(k string) bool { return !slices.Contains(before, k) }) {
		return nil
	}
	k, err := app.KeyStatus(ws.Opts)
	if err != nil {
		// A key source that cannot load is no offer this step can answer; the
		// hint after the save names the step.
		return nil
	}
	create := k.Source == keys.None
	if !create && !k.CanSeal() {
		return nil
	}
	ok, cerr := en.uiConfirm(saveEncryptQuestion(len(after), !create), true)
	if cerr != nil || !ok {
		return nil
	}
	if create {
		created, kerr := en.createKey(cmd, ws)
		if kerr != nil || !created {
			return kerr
		}
	}
	return tui.EncryptMarked(ws, path, profile)
}
