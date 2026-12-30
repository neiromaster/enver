package app

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/keys"
	"github.com/neiromaster/enver/internal/store"
)

// KeyDestination names a place a key can be moved to: the system keychain or
// the key file.
type KeyDestination string

const (
	KeyDestinationKeychain KeyDestination = "keychain"
	KeyDestinationFile     KeyDestination = "file"
)

// KeyStatus resolves the key the way a read does, without a terminal, so a
// caller can show where the key comes from and whether it can seal.
func KeyStatus(opts Options) (keys.Key, error) {
	return resolveKey(opts)
}

// KeyExport returns the key with its salt in the key file format, so another
// machine can import it and read the values sealed under it.
func KeyExport(opts Options) ([]byte, error) {
	k, err := resolveKey(opts)
	if err != nil {
		return nil, err
	}
	if k.Source == keys.None {
		return nil, ErrNoKey
	}
	if !k.CanSeal() {
		return nil, apperr.New(apperr.Key, "ENVER_KEY carries no salt, so it cannot be exported").WithHint(apperr.Hint{Text: SaltlessKeyHint})
	}
	return crypto.NewKeyCache(k.Salt, k.Bytes).Marshal()
}

// MoveKey moves the resolved key to dest: it writes the key there, reads it
// back and checks it, and only then removes it from the store it came from, so
// after a move the key lives in one place. A destination that already holds a
// different key is refused unless force is set. The returned line says where
// the key went.
func MoveKey(opts Options, dest KeyDestination, force bool) (string, error) {
	src, err := resolveKey(opts)
	if err != nil {
		return "", err
	}
	if src.Source == keys.None {
		return "", ErrNoKey
	}
	if !src.CanSeal() {
		return "", apperr.New(apperr.Key, "ENVER_KEY carries no salt, so it cannot be moved").WithHint(apperr.Hint{Text: SaltlessKeyHint})
	}
	switch dest {
	case KeyDestinationKeychain:
		return moveToKeychain(opts, src, force)
	case KeyDestinationFile:
		return moveToFile(opts, src, force)
	default:
		return "", apperr.New(apperr.Usage, fmt.Sprintf("unsupported key destination %q (use keychain or file)", dest))
	}
}

func moveToKeychain(opts Options, src keys.Key, force bool) (string, error) {
	if src.Source == keys.FromKeychain {
		return "the key is already in the keychain", nil
	}
	chain := opts.Keychain
	if chain == nil || !chain.Available() {
		return "", apperr.Wrap(keys.ErrUnavailable, apperr.Key, keys.ErrUnavailable.Error())
	}
	record, err := keychainRecord(src)
	if err != nil {
		return "", keyError(err)
	}
	existing, err := chain.Get()
	switch {
	case err == nil:
		rec, perr := crypto.ParseKeyCache([]byte(existing))
		if perr != nil || !sameKey(rec, src) {
			if !force {
				return "", apperr.New(apperr.Key, "a different key is already stored in the keychain; pass --force to replace it")
			}
			if err := chain.Set(record); err != nil {
				return "", keyErrorf("cannot store the key in the keychain: %v", err)
			}
		}
	case errors.Is(err, keys.ErrNotFound):
		if err := chain.Set(record); err != nil {
			return "", keyErrorf("cannot store the key in the keychain: %v", err)
		}
	default:
		return "", keyError(err)
	}
	if err := verifyKeychain(chain, src); err != nil {
		return "", err
	}
	if err := removeSource(opts, src); err != nil {
		return "", err
	}
	return "key moved to the keychain", nil
}

func moveToFile(opts Options, src keys.Key, force bool) (string, error) {
	target := KeyCachePath(opts)
	if err := ensureMoveFile(target, src, force); err != nil {
		return "", err
	}
	if err := verifyFile(target, src); err != nil {
		return "", err
	}
	location := target
	if runtime.GOOS != "windows" {
		info, err := os.Stat(target)
		if err != nil {
			return "", keyError(err)
		}
		if info.Mode().Perm()&0o077 != 0 {
			return "", keyErrorf("the key file at %s is not private", target)
		}
		location += fmt.Sprintf(" (mode %04o)", info.Mode().Perm())
	}
	if src.Source != keys.FromKeychain {
		return "the key is already at " + location, nil
	}
	if err := removeSource(opts, src); err != nil {
		return "", err
	}
	return "key moved to " + location, nil
}

func ensureMoveFile(target string, src keys.Key, force bool) error {
	path, err := moveFileWriteTarget(target, src, force)
	if err != nil || path == "" {
		return err
	}
	if err := store.WriteKeyCache(path, crypto.NewKeyCache(src.Salt, src.Bytes)); err != nil {
		return keyErrorf("cannot write the key to %s: %v", target, err)
	}
	return nil
}

// moveFileWriteTarget returns an empty path when the verified file already
// holds the key. Close it before a forced replacement, as Windows requires.
func moveFileWriteTarget(target string, src keys.Key, force bool) (string, error) {
	f, err := os.Open(target)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) || src.Source != keys.FromKeychain {
			return "", keyErrorf("cannot read %s: %v", target, err)
		}
		if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
			return "", keyErrorf("cannot confirm that %s is absent", target)
		}
		return target, nil
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(f)
	if err != nil {
		return "", keyErrorf("cannot read %s: %v", target, err)
	}
	rec, parseErr := crypto.ParseKeyCache(data)
	switch {
	case parseErr == nil && sameKey(rec, src):
		if err := store.TightenSecret(f); err != nil {
			return "", keyErrorf("cannot make %s private: %v", target, err)
		}
		return "", nil
	case src.Source != keys.FromKeychain:
		return "", keyErrorf("the source key file at %s changed during the move", target)
	case !force:
		return "", keyErrorf("a different key is already stored at %s; pass --force to replace it", target)
	}
	path, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", keyError(err)
	}
	opened, err := f.Stat()
	if err != nil {
		return "", keyError(err)
	}
	if dest, err := os.Stat(path); err != nil || !os.SameFile(opened, dest) {
		return "", keyErrorf("the destination at %s changed during the move", target)
	}
	return path, nil
}

// ImportKey stores the key read in the key file format. Without --key the
// keychain receives it only when it already holds a key (a replacement); a
// clean machine stores it in the key file, the place the user can find. A key
// that already exists is refused unless force is set. The returned line says
// where the key went.
func ImportKey(opts Options, data []byte, force bool) (string, error) {
	rec, err := crypto.ParseKeyCache(data)
	if err != nil {
		return "", keyError(err)
	}
	src := keys.Key{Bytes: rec.Key, Salt: rec.Salt}
	if opts.KeyPath == "" && opts.Keychain != nil && opts.Keychain.Available() {
		_, gerr := opts.Keychain.Get()
		switch {
		case gerr == nil:
			if !force {
				return "", apperr.New(apperr.Key, "a key already exists in the keychain (use --force to replace it)")
			}
			record, err := keychainRecord(src)
			if err != nil {
				return "", keyError(err)
			}
			if err := opts.Keychain.Set(record); err != nil {
				return "", keyErrorf("cannot store the key in the keychain: %v", err)
			}
			if err := verifyKeychain(opts.Keychain, src); err != nil {
				return "", err
			}
			return "key stored in the keychain", nil
		case errors.Is(gerr, keys.ErrNotFound) || errors.Is(gerr, keys.ErrUnavailable):
		default:
			return "", keyError(gerr)
		}
	}
	target := KeyCachePath(opts)
	if _, serr := os.Stat(target); serr == nil {
		if !force {
			return "", apperr.New(apperr.Key, fmt.Sprintf("key already exists at %s (use --force to overwrite)", target))
		}
	} else if !errors.Is(serr, os.ErrNotExist) {
		return "", keyError(serr)
	}
	if err := store.WriteKeyCache(target, rec); err != nil {
		return "", keyErrorf("cannot write the key to %s: %v", target, err)
	}
	if err := verifyFile(target, src); err != nil {
		return "", err
	}
	return fmt.Sprintf("key stored at %s (mode 0600)", target), nil
}

// keychainRecord is the key and its salt in the one format both stores share.
func keychainRecord(k keys.Key) (string, error) {
	data, err := crypto.NewKeyCache(k.Salt, k.Bytes).Marshal()
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func sameKey(rec crypto.KeyCache, k keys.Key) bool {
	return bytes.Equal(rec.Key, k.Bytes) && bytes.Equal(rec.Salt, k.Salt)
}

// verifyKeychain reads the keychain back and checks that it returns the key
// just written, before the source copy may be removed.
func verifyKeychain(chain keys.Keychain, k keys.Key) error {
	v, err := chain.Get()
	if err != nil {
		return keyErrorf("the key was written but could not be read back: %v", err)
	}
	rec, err := crypto.ParseKeyCache([]byte(v))
	if err != nil || !sameKey(rec, k) {
		return apperr.New(apperr.Key, "the key read back from the keychain does not match the key that was written")
	}
	return nil
}

// verifyFile reads the key file back and checks that it holds the key just
// written, before the source copy may be removed.
func verifyFile(path string, k keys.Key) error {
	key, salt, err := store.LoadKey(path)
	if err != nil {
		return keyErrorf("the key was written to %s but could not be read back: %v", path, err)
	}
	if !bytes.Equal(key, k.Bytes) || !bytes.Equal(salt, k.Salt) {
		return apperr.New(apperr.Key, fmt.Sprintf("the key read back from %s does not match the key that was written", path))
	}
	return nil
}

// removeSource deletes the key from the store it was read from, after the
// destination has been verified.
func removeSource(opts Options, src keys.Key) error {
	switch src.Source {
	case keys.FromKeychain:
		if opts.Keychain == nil {
			return apperr.New(apperr.Key, "the keychain that held the key is not available")
		}
		if err := opts.Keychain.Delete(); err != nil {
			return keyErrorf("cannot remove the key from the keychain: %v", err)
		}
		if _, err := opts.Keychain.Get(); err == nil {
			return apperr.New(apperr.Key, "the keychain still holds a key after it was removed")
		}
		return nil
	case keys.FromFlag:
		return removeKeyFile(opts.KeyPath)
	case keys.FromFile:
		return removeKeyFile(store.KeyPath())
	default:
		return nil
	}
}

func removeKeyFile(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return keyErrorf("cannot remove the key file %s: %v", path, err)
	}
	return nil
}

// keyError wraps a lower layer's failure in the key class, keeping its text.
func keyError(err error) error {
	return apperr.Wrap(err, apperr.Key, err.Error())
}

func keyErrorf(format string, args ...any) error {
	return apperr.New(apperr.Key, fmt.Sprintf(format, args...))
}
