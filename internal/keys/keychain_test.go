package keys

import (
	"errors"
	"net"
	"testing"

	"github.com/zalando/go-keyring"
)

// The keyring adapter stores one record under the fixed service and account,
// reports an absent record as ErrNotFound, and treats deleting an absent
// record as success.
func TestKeyringKeychainRoundTrip(t *testing.T) {
	keyring.MockInit()
	kc := &keyringKeychain{available: func() bool { return true }}
	if !kc.Available() {
		t.Fatal("the adapter must report its availability probe")
	}
	if _, err := kc.Get(); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get on an empty store = %v, want ErrNotFound", err)
	}
	const rec = `{"v":1,"salt":"AAAA","key":"BBBB"}`
	if err := kc.Set(rec); err != nil {
		t.Fatalf("Set: %v", err)
	}
	got, err := kc.Get()
	if err != nil || got != rec {
		t.Fatalf("Get = %q, %v; want the record back", got, err)
	}
	if err := kc.Delete(); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := kc.Get(); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after Delete = %v, want ErrNotFound", err)
	}
	if err := kc.Delete(); err != nil {
		t.Fatalf("Delete of an absent record must be a no-op: %v", err)
	}
}

// A refused read must not look like an absent record or an absent store: the
// chain has to stop and tell the user rather than fall through to the file.
func TestKeyringKeychainRefusalIsNotNotFound(t *testing.T) {
	keyring.MockInitWithError(errors.New("access denied"))
	kc := &keyringKeychain{available: func() bool { return true }}
	_, err := kc.Get()
	if err == nil {
		t.Fatal("a refused read must fail")
	}
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrUnavailable) {
		t.Fatalf("a refused read = %v; it must stay a refusal", err)
	}
	if err.Error() != "access denied" {
		t.Fatalf("err = %q, want the provider's refusal", err)
	}
}

// A connection error is the store being gone, not access being denied: the
// adapter reports it as unavailable so the chain can try the file.
func TestKeyringKeychainConnectionErrorIsUnavailable(t *testing.T) {
	keyring.MockInitWithError(&net.OpError{Op: "dial", Net: "unix", Err: errors.New("connection refused")})
	kc := &keyringKeychain{available: func() bool { return true }}
	_, err := kc.Get()
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("a connection error = %v, want ErrUnavailable", err)
	}
}

// A platform without a keychain reports it as unavailable, not as a failure.
func TestKeyringKeychainUnsupportedIsUnavailable(t *testing.T) {
	keyring.MockInitWithError(keyring.ErrUnsupportedPlatform)
	kc := &keyringKeychain{available: func() bool { return true }}
	if _, err := kc.Get(); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("unsupported platform Get = %v, want ErrUnavailable", err)
	}
	if err := kc.Set("x"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("unsupported platform Set = %v, want ErrUnavailable", err)
	}
	if err := kc.Delete(); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("unsupported platform Delete = %v, want ErrUnavailable", err)
	}
}

// ErrUnavailable carries the wording users see when the keychain cannot be
// used at all.
func TestErrUnavailableMessage(t *testing.T) {
	if got, want := ErrUnavailable.Error(), "the keychain is not available on this machine"; got != want {
		t.Fatalf("ErrUnavailable = %q, want %q", got, want)
	}
}
