package app

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"os"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/keys"
	"github.com/neiromaster/enver/internal/keys/strength"
	"github.com/neiromaster/enver/internal/store"
)

// ErrAborted reports a declined destructive confirm. The CLI layer maps it to
// the shared aborted notice and a zero exit.
var ErrAborted = errors.New("aborted")

// CryptScan is what keygen needs to know about the configs' encrypted values:
// the salt of the encrypted values, their KDF parameters, and a sample value.
// Salt is nil when the configs hold no encrypted value; a mixed-era config
// errors at the source instead.
type CryptScan struct {
	Salt   []byte
	Params crypto.Argon2Params
	Sample crypto.Sample
}

// OverwriteWarning is what a forced overwrite says before it replaces a key
// that encrypted values still depend on. The step is a sentence: decrypt
// first, with the key that is about to go, so the values move to the new
// key. It names the command, so it is not a command line and carries no
// flags of the session.
var OverwriteWarning = config.Warning{
	Text: "overwriting the key makes existing encrypted values unreadable",
	Hint: apperr.Hint{Text: "run enver decrypt with the old key first to migrate"},
}

// WeakHint is the next step a refused weak passphrase carries.
const WeakHint = "choose a longer or less common passphrase, or pass --weak to accept it"

// NoKeyQuestion asks before the keygen an encrypt step runs when no key
// resolves: the encrypt command and the editor's Encrypt now ask it in the
// same words.
const NoKeyQuestion = "No encryption key found. Create one now?"

// KeygenResult says where a new key was stored and whether it was random.
type KeygenResult struct {
	// Stored is the store the key went to.
	Stored KeyDestination
	// Path is the key file path when Stored is KeyDestinationFile.
	Path string
	// Random reports that the key was generated, not derived from a
	// passphrase.
	Random bool
}

// Message is the one-line summary keygen prints: where the key went.
func (r KeygenResult) Message() string {
	if r.Stored == KeyDestinationKeychain {
		return "key stored in the keychain"
	}
	return fmt.Sprintf("key stored at %s (mode 0600)", r.Path)
}

// KeygenOptions carries the keygen knobs the CLI layer binds flags and TTY
// seams to. Scan is consulted only on overwrite paths that can strand values;
// Confirm asks before a stranding overwrite and maps to the ui layer.
type KeygenOptions struct {
	Path   string
	Random bool
	// Weak accepts a weak passphrase after a warning instead of refusing it.
	Weak    bool
	Force   bool
	Scan    func() (CryptScan, error)
	Confirm func(msg string, def bool) (bool, error)
	// Warn receives the overwrite warning and the weak-passphrase warning as
	// data: the fact, and its next step when it has one.
	Warn func(warning config.Warning)
	// Interactive and Prompt are the terminal, as in Options.
	Interactive func() bool
	Prompt      func(prompt string) (string, error)
	// Choose asks which protection a new key gets: true for a random key,
	// false for a passphrase. nil goes straight to the passphrase.
	Choose func() (random bool, err error)
	// Keychain is the machine's keychain. keygen writes there when it is
	// available and falls back to Path otherwise; nil sends the key to Path.
	Keychain keys.Keychain
}

// keygenStore is where a new key is written: the keychain when the machine has
// one, else the key file at path. Where to store follows what storage is
// available, not whether the run is interactive.
type keygenStore struct {
	chain keys.Keychain // nil: the key file at path is the store
	path  string
}

// keygenStoreFor picks the store: the keychain when it is available, else the
// key file.
func keygenStoreFor(o KeygenOptions) keygenStore {
	if o.Keychain != nil && o.Keychain.Available() {
		return keygenStore{chain: o.Keychain, path: o.Path}
	}
	return keygenStore{path: o.Path}
}

// present reports whether a key already stands in the way of a write, and
// names where it was found: "in the keychain" or "at <path>". The keychain
// outranks the file, so a record there answers; with no record the file is
// checked too, since a new keychain record would shadow it.
// If the read reveals an unavailable service, it also selects the file for writing.
func (s *keygenStore) present() (place string, exists bool, err error) {
	if s.chain != nil {
		_, gerr := s.chain.Get()
		switch {
		case gerr == nil:
			return "in the keychain", true, nil
		case errors.Is(gerr, keys.ErrUnavailable):
			s.chain = nil
		case !errors.Is(gerr, keys.ErrNotFound):
			return "", false, keyErrorf("cannot read the key from the keychain: %v", gerr)
		}
	}
	if _, serr := os.Stat(s.path); serr == nil {
		return "at " + s.path, true, nil
	} else if !errors.Is(serr, os.ErrNotExist) {
		return "", false, serr
	}
	return "", false, nil
}

// existing reads the stored key a new write would replace or shadow: the
// keychain record when there is one, else the key file. A stored key that
// cannot be parsed is an unreadable error, since overwriting it cannot be
// judged safe.
func (s keygenStore) existing() (key []byte, found bool, err error) {
	if s.chain != nil {
		v, gerr := s.chain.Get()
		switch {
		case gerr == nil:
			rec, perr := crypto.ParseKeyCache([]byte(v))
			if perr != nil {
				return nil, false, fmt.Errorf("existing key in the keychain is unreadable: %w; fix or remove it before forcing a new key", perr)
			}
			return rec.Key, true, nil
		case errors.Is(gerr, keys.ErrNotFound), errors.Is(gerr, keys.ErrUnavailable):
		default:
			return nil, false, keyErrorf("cannot read the key from the keychain: %v", gerr)
		}
	}
	key, _, lerr := store.LoadKey(s.path)
	if lerr != nil {
		if errors.Is(lerr, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("existing key at %s is unreadable: %w; fix or remove it before forcing a new key", s.path, lerr)
	}
	return key, true, nil
}

// write stores the key and returns where it went.
func (s keygenStore) write(rec crypto.KeyCache, random bool) (KeygenResult, error) {
	if s.chain != nil {
		data, err := rec.Marshal()
		if err != nil {
			return KeygenResult{}, err
		}
		if err := s.chain.Set(string(data)); err != nil {
			return KeygenResult{}, keyErrorf("cannot store the key in the keychain: %v", err)
		}
		return KeygenResult{Stored: KeyDestinationKeychain, Random: random}, nil
	}
	if err := store.WriteKeyCache(s.path, rec); err != nil {
		return KeygenResult{}, err
	}
	return KeygenResult{Stored: KeyDestinationFile, Path: s.path, Random: random}, nil
}

// Keygen writes a new key: a random one under Random, else one derived from an
// interactive passphrase and verified against the configs' encrypted values.
// An interactive run without Random first asks which protection the key gets.
// Prompts go through opts.Prompt; declining the stranding confirm returns
// ErrAborted. The result says where the key went.
func Keygen(opts KeygenOptions) (KeygenResult, error) {
	// scanConfigs is opts.Scan wrapped with the context the CLI scan helper
	// used to add at the seam.
	scanConfigs := func() (CryptScan, error) {
		scan, err := opts.Scan()
		if err != nil {
			return CryptScan{}, fmt.Errorf("cannot scan configs for encrypted values: %w", err)
		}
		return scan, nil
	}
	random := opts.Random
	if !random {
		if opts.Interactive == nil || !opts.Interactive() || opts.Prompt == nil {
			return KeygenResult{}, apperr.New(apperr.Usage, "keygen is interactive; use --random")
		}
		if opts.Choose != nil {
			r, err := opts.Choose()
			if err != nil {
				return KeygenResult{}, err
			}
			random = r
		}
	}
	if random {
		return keygenRandom(opts, scanConfigs)
	}
	return keygenPassphrase(opts, scanConfigs)
}

func keygenRandom(opts KeygenOptions, scanConfigs func() (CryptScan, error)) (KeygenResult, error) {
	s := keygenStoreFor(opts)
	if !opts.Force {
		place, exists, err := s.present()
		if err != nil {
			return KeygenResult{}, err
		}
		if exists {
			return KeygenResult{}, fmt.Errorf("key already exists %s (use --force to overwrite)", place)
		}
	}
	risk, err := keygenRisk(opts.Force, s, nil, func() (bool, error) {
		scan, err := scanConfigs()
		if err != nil {
			return false, err
		}
		return scan.Salt != nil, nil
	})
	if err != nil {
		return KeygenResult{}, err
	}
	if risk {
		opts.Warn(OverwriteWarning)
	}
	c, err := crypto.NewRandomKeyCache()
	if err != nil {
		return KeygenResult{}, err
	}
	return s.write(c, true)
}

func keygenPassphrase(opts KeygenOptions, scanConfigs func() (CryptScan, error)) (KeygenResult, error) {
	s := keygenStoreFor(opts)
	if !opts.Force {
		place, exists, err := s.present()
		if err != nil {
			return KeygenResult{}, err
		}
		if exists {
			return KeygenResult{}, fmt.Errorf("key already exists %s (use --force to overwrite)", place)
		}
	}
	scan, err := scanConfigs()
	if err != nil {
		return KeygenResult{}, err
	}
	pass, err := opts.Prompt("Enter passphrase:")
	if err != nil {
		return KeygenResult{}, err
	}
	if reason := strength.Reason(pass); reason != "" {
		if !opts.Weak {
			return KeygenResult{}, apperr.New(apperr.Usage, "passphrase "+reason).WithHint(apperr.Hint{Text: WeakHint})
		}
		opts.Warn(config.Warning{Text: fmt.Sprintf("weak passphrase (%s); anyone who gets the config can guess the key", strength.Parenthetical(reason))})
	}
	confirm, err := opts.Prompt("Confirm passphrase:")
	if err != nil {
		return KeygenResult{}, err
	}
	if pass != confirm {
		return KeygenResult{}, fmt.Errorf("passphrases do not match")
	}
	salt := scan.Salt
	params := scan.Params
	if salt == nil {
		salt = make([]byte, crypto.SaltSize)
		if _, err := rand.Read(salt); err != nil {
			return KeygenResult{}, err
		}
		params = crypto.CurrentParams
	}
	key, err := crypto.DeriveKey(pass, salt, params)
	if err != nil {
		return KeygenResult{}, err
	}
	// The key reuses the configs' salt, so a passphrase that cannot decrypt
	// the sample is not the one the existing values were encrypted with.
	// Verified before the risk gate: a passphrase that decrypts the sample
	// strands nothing, so it is never warned about as stranding — it is the
	// recovery path for a lost or rotated key cache. Every non-force path
	// must refuse rather than cache a key no value in the configs opens with.
	matches := false
	if scan.Salt != nil {
		matches = scan.Sample.Opens(key)
	}
	risk, err := keygenRisk(opts.Force, s, key, func() (bool, error) { return scan.Salt != nil && !matches, nil })
	if err != nil {
		return KeygenResult{}, err
	}
	if scan.Salt != nil && !matches && !risk {
		return KeygenResult{}, fmt.Errorf("passphrase does not match the encrypted values in the configs; they stay tied to the passphrase that encrypted them — use it, or remove those values first")
	}
	if risk {
		ok, cerr := opts.Confirm(
			"This passphrase derives a key different from the current one. Overwriting strands existing encrypted values (recover them first with the key that encrypted them). Overwrite anyway?",
			false)
		if cerr != nil {
			return KeygenResult{}, cerr
		}
		if !ok {
			return KeygenResult{}, ErrAborted
		}
	}
	return s.write(crypto.NewKeyCache(salt, key), false)
}

// keygenRisk reports whether force-overwriting the stored key with newKey
// would strand encrypted values: an existing key that differs plus values the
// replacement cannot read. newKey is nil when the key is not yet known
// (--random), in which case any existing key counts as different and any
// encrypted value counts as stranded. wouldStrand is called only when the
// overwrite is real, so paths that can strand nothing (--random or
// interactive keygen without --force) never read the configs: --random is the
// bootstrap path and must work beside unreadable or foreign-enc configs. A
// corrupt stored key is an error: overwriting it cannot be judged safe.
func keygenRisk(force bool, s keygenStore, newKey []byte, wouldStrand func() (bool, error)) (bool, error) {
	if !force {
		return false, nil
	}
	old, found, err := s.existing()
	if err != nil {
		return false, err
	}
	if !found || len(old) == 0 {
		return false, nil // no existing key: nothing to strand
	}
	if newKey != nil && bytes.Equal(old, newKey) {
		return false, nil // same key: safe to rewrite
	}
	return wouldStrand()
}
