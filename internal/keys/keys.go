// Package keys decides which decryption key a run uses: an explicit --key
// file, the ENVER_KEY variable, the system keychain, the key cache, or a
// passphrase typed on a terminal.
package keys

import (
	"errors"
	"fmt"
	"os"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/store"
)

// Source names where a key came from.
type Source int

const (
	FromFlag       Source = iota // --key <file>
	FromEnv                      // ENVER_KEY
	FromKeychain                 // the system keychain
	FromFile                     // ~/.config/enver/key
	FromPassphrase               // recovered from a passphrase on a terminal
	None                         // no key
)

// String is the name the CLI shows for the source.
func (s Source) String() string {
	switch s {
	case FromFlag:
		return "flag"
	case FromEnv:
		return "env"
	case FromKeychain:
		return "keychain"
	case FromFile:
		return "file"
	case FromPassphrase:
		return "passphrase"
	default:
		return "none"
	}
}

// Key is a resolved key.
type Key struct {
	Bytes  []byte
	Salt   []byte // nil for ENVER_KEY: such a key cannot encrypt
	Params crypto.Argon2Params
	Source Source
}

// CanSeal reports whether the key can encrypt: a key without a salt cannot.
func (k Key) CanSeal() bool { return k.Bytes != nil && k.Salt != nil }

// Options is what the chain knows about a run.
type Options struct {
	FlagPath  string                              // --key
	CachePath string                              // ~/.config/enver/key
	Env       func(string) string                 // read the environment; nil means none
	Chain     Keychain                            // nil: the keychain takes no part
	Prompt    func(prompt string) (string, error) // nil: not a terminal
	// Recover describes how to verify a key recovered from a passphrase: its
	// salt, the KDF parameters, and a sample encrypted value.
	Recover func() (salt []byte, params crypto.Argon2Params, sample crypto.Sample, err error)
	// Ask is called before storing a key recovered from a passphrase.
	Ask func(msg string, def bool) (bool, error)
	// Notice receives a one-line note about a key stored by the chain.
	Notice func(msg string)
}

// Resolve walks the chain and returns the first source that has a key: --key,
// ENVER_KEY, the keychain, the key file, a passphrase on a terminal. Sources
// after the one that answered are not consulted. A key source that cannot
// serve leaves with the key problem's exit class; an empty chain returns
// Source None and no error, and the caller decides whether that is a refusal.
func Resolve(o Options) (Key, error) {
	k, err := resolve(o)
	if err != nil {
		// A source that classifies its own failure keeps that class: the
		// recovery scan reports a config error, and wrapping it as a key
		// error would hide it.
		if apperr.CodeOf(err) != apperr.General {
			return Key{}, err
		}
		return Key{}, apperr.Wrap(err, apperr.Key, err.Error())
	}
	return k, nil
}

func resolve(o Options) (Key, error) {
	if o.FlagPath != "" {
		return loadKeyFile(o.FlagPath, FromFlag)
	}
	if o.Env != nil {
		if v := o.Env("ENVER_KEY"); v != "" {
			b, err := crypto.DecodeKey(v)
			if err != nil {
				return Key{}, err
			}
			return Key{Bytes: b, Source: FromEnv}, nil
		}
	}
	k, err := resolveKeychain(o)
	if err != nil || k.Source != None {
		return k, err
	}
	k, err = resolveFile(o)
	if err != nil || k.Source != None {
		return k, err
	}
	return resolvePassphrase(o)
}

func loadKeyFile(path string, src Source) (Key, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Key{}, err
	}
	return keyFromRecord(data, src)
}

func keyFromRecord(data []byte, src Source) (Key, error) {
	c, err := crypto.ParseKeyCache(data)
	if err != nil {
		return Key{}, err
	}
	return Key{Bytes: c.Key, Salt: c.Salt, Source: src}, nil
}

// resolveKeychain reads the keychain when it is available. An absent store
// and an absent record both send the chain on; a read the store refused is a
// failure, since the key exists and the user has to hear about it.
func resolveKeychain(o Options) (Key, error) {
	if o.Chain == nil || !o.Chain.Available() {
		return Key{Source: None}, nil
	}
	v, err := o.Chain.Get()
	if err != nil {
		if errors.Is(err, ErrNotFound) || errors.Is(err, ErrUnavailable) {
			return Key{Source: None}, nil
		}
		return Key{}, err
	}
	return keyFromRecord([]byte(v), FromKeychain)
}

func resolveFile(o Options) (Key, error) {
	// A cache that cannot be stat'ed counts as absent, as it always has.
	if _, err := os.Stat(o.CachePath); err != nil {
		return Key{Source: None}, nil
	}
	return loadKeyFile(o.CachePath, FromFile)
}

// resolvePassphrase recovers a key on a terminal: it derives the key from
// the passphrase and the era's salt, verifies it against a sample value, and
// offers to keep it for the next run.
func resolvePassphrase(o Options) (Key, error) {
	if o.Prompt == nil && o.Recover == nil {
		return Key{Source: None}, nil
	}
	if o.Recover == nil {
		return Key{}, fmt.Errorf("passphrase recovery is not configured")
	}
	salt, params, sample, err := o.Recover()
	if err != nil {
		return Key{}, err
	}
	if salt == nil || o.Prompt == nil {
		return Key{Source: None}, nil
	}
	pass, err := o.Prompt("Enter passphrase:")
	if err != nil {
		return Key{}, err
	}
	b, err := crypto.DeriveKey(pass, salt, params)
	if err != nil {
		return Key{}, err
	}
	if !sample.Opens(b) {
		return Key{}, fmt.Errorf("wrong passphrase")
	}
	k := Key{Bytes: b, Salt: salt, Params: params, Source: FromPassphrase}
	if err := offerToKeep(o, k); err != nil {
		return Key{}, err
	}
	return k, nil
}

// offerToKeep asks whether to store the recovered key and stores it where a
// new key would go: the keychain when it is available, else the key file.
// Nothing is stored when the answer is no, or when there is nobody to ask.
func offerToKeep(o Options, k Key) error {
	if o.Ask == nil {
		return nil
	}
	keep, err := o.Ask("Keep the key so you are not asked again?", true)
	if err != nil {
		return err
	}
	if !keep {
		return nil
	}
	record := crypto.NewKeyCache(k.Salt, k.Bytes)
	data, err := record.Marshal()
	if err != nil {
		return err
	}
	if o.Chain != nil && o.Chain.Available() {
		if err := o.Chain.Set(string(data)); err != nil {
			return fmt.Errorf("cannot store the key in the keychain: %w", err)
		}
		if o.Notice != nil {
			o.Notice("key stored in the keychain")
		}
		return nil
	}
	if err := store.WriteKeyCache(o.CachePath, record); err != nil {
		return err
	}
	if o.Notice != nil {
		o.Notice(fmt.Sprintf("key cached at %s (mode 0600); delete it to forget the key", o.CachePath))
	}
	return nil
}
