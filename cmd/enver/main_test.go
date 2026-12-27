package main

import (
	"fmt"
	"os"
	"testing"

	"github.com/neiromaster/enver/internal/keys"
)

// TestMain points the user config and home directories at a scratch
// directory for the whole package, so no test can read or write the real
// ~/.config/enver — a test that forgets its own XDG_CONFIG_HOME still lands
// somewhere disposable. It also takes the OS keychain away from every test
// that does not hand the CLI its own: on a machine where the keychain exists,
// a default chain would reach the real store from an in-process test.
func TestMain(m *testing.M) {
	defaultKeychain = func() keys.Keychain { return &memKeychain{} }
	dir, err := os.MkdirTemp("", "enver-cmd-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	for _, k := range []string{"XDG_CONFIG_HOME", "HOME", "USERPROFILE"} {
		if err := os.Setenv(k, dir); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
