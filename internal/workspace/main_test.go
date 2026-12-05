package workspace

import (
	"fmt"
	"os"
	"testing"
)

// TestMain points the user config and home directories at a scratch
// directory for the whole package, so no test can read or write the real
// ~/.config/enver — a test that forgets its own XDG_CONFIG_HOME still lands
// somewhere disposable.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "enver-workspace-test-")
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
