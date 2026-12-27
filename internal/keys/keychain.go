package keys

import (
	"errors"
	"fmt"
	"net"

	"github.com/zalando/go-keyring"
)

// The keychain holds one record per user, under these fixed names.
const (
	keychainService = "enver"
	keychainAccount = "key"
)

// ErrUnavailable reports that this machine has no keychain the chain can use.
var ErrUnavailable = errors.New("the keychain is not available on this machine")

// ErrNotFound reports that the keychain is available and holds no key.
var ErrNotFound = errors.New("no key in the keychain")

// Keychain is the system secret store. The record is the key file's JSON, so
// the key and its salt travel together in one entry.
//
// Get returns ErrNotFound when there is no record and ErrUnavailable when the
// store itself is gone; any other error is the store refusing the read, which
// the chain reports rather than hiding.
type Keychain interface {
	// Available reports whether this machine has a keychain to read at all.
	// A false answer sends the chain to the next source.
	Available() bool
	Get() (string, error)
	Set(record string) error
	Delete() error
}

// DefaultKeychain returns the keychain of this machine.
func DefaultKeychain() Keychain { return &keyringKeychain{} }

// keyringKeychain adapts go-keyring to the three outcomes the chain needs to
// tell apart. Platform knowledge lives in keychainAvailable and
// platformUnavailable.
type keyringKeychain struct {
	// available overrides the platform probe in tests.
	available func() bool
}

func (k *keyringKeychain) Available() bool {
	if k.available != nil {
		return k.available()
	}
	return keychainAvailable()
}

func (k *keyringKeychain) Get() (string, error) {
	v, err := keyring.Get(keychainService, keychainAccount)
	if err == nil {
		return v, nil
	}
	if errors.Is(err, keyring.ErrNotFound) {
		return "", ErrNotFound
	}
	return "", storeError(err)
}

func (k *keyringKeychain) Set(record string) error {
	return storeError(keyring.Set(keychainService, keychainAccount, record))
}

func (k *keyringKeychain) Delete() error {
	err := keyring.Delete(keychainService, keychainAccount)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return storeError(err)
}

// storeError names a failed operation. A platform without a keychain and a
// store that cannot be reached both mean "no storage", which the chain skips;
// everything else is a refusal.
func storeError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, keyring.ErrUnsupportedPlatform) || storeUnavailable(err) {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	return err
}

// storeUnavailable reports whether err means the store itself could not be
// reached: a connection that failed or was lost. It sorts by error type, not
// by message.
func storeUnavailable(err error) bool {
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	return platformUnavailable(err)
}
