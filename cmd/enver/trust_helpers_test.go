package main

import (
	"os"
	"testing"

	"github.com/neiromaster/enver/internal/store"
)

// allowIfLocal records path as allowed when it is the working directory's
// ./.enver.yaml: a fixture that writes the project file stands for a file the
// user wrote and allowed.
func allowIfLocal(t *testing.T, path string) {
	t.Helper()
	a, _ := store.TrustKey(path)
	b, _ := store.TrustKey(store.LocalPath())
	if a != b {
		return
	}
	allowFile(t, path)
}

// allowFile records path as allowed, for a fixture whose project file is not
// in the working directory yet (the command runs with --chdir).
func allowFile(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.DefaultTrust().Allow(path, data); err != nil {
		t.Fatal(err)
	}
}
