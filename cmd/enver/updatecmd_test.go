package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/update"
	"github.com/neiromaster/enver/internal/version"
)

// mockGitHub serves the latest-release endpoint and any download paths
// supplied in assets, returning a base URL to point the client at.
func mockGitHub(t *testing.T, tag string, assets map[string]string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/neiromaster/enver/releases/latest" {
			_, _ = fmt.Fprintf(w, `{"tag_name":%q}`, tag)
			return
		}
		if body, ok := assets[r.URL.Path]; ok {
			_, _ = w.Write([]byte(body))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// pointClientAt routes the update client at the mock server and restores the
// real API bases afterwards.
func (en *cli) pointClientAt(t *testing.T, base string) {
	t.Helper()
	old := en.newUpdateClient
	en.newUpdateClient = func() *update.Client { return update.NewClient(base, base) }
	t.Cleanup(func() { en.newUpdateClient = old })
}

// fakeUpdateSystem makes install detection see a machine built from fns: a
// nil field finds or runs nothing.
func (en *cli) fakeUpdateSystem(t *testing.T, s update.System) {
	t.Helper()
	if s.LookPath == nil {
		s.LookPath = func(string) (string, error) { return "", os.ErrNotExist }
	}
	if s.Run == nil {
		s.Run = func(string, ...string) bool { return false }
	}
	if s.Output == nil {
		s.Output = func(string, ...string) (string, error) { return "", os.ErrNotExist }
	}
	if s.GoBinDir == nil {
		s.GoBinDir = func() (string, bool) { return "", false }
	}
	old := en.updateSystem
	en.updateSystem = func() update.System { return s }
	t.Cleanup(func() { en.updateSystem = old })
}

// TestRunUpdateRefusesUnknownVersion pins the from-source guard: a build
// whose version resolves to nothing (dev) must refuse rather than compare as
// v0.0.0 — always "update available" — and self-replace a locally built
// binary with the latest release.
func TestRunUpdateRefusesUnknownVersion(t *testing.T) {
	en := newCLI()
	oldVersion, oldPath := version.Version, en.execPath
	version.Version = "dev"
	exe := filepath.Join(t.TempDir(), "enver")
	if err := os.WriteFile(exe, []byte("stub"), 0o755); err != nil {
		t.Fatal(err)
	}
	en.execPath = func() (string, error) { return exe, nil }
	t.Cleanup(func() { version.Version, en.execPath = oldVersion, oldPath })

	en.pointClientAt(t, mockGitHub(t, "v0.9.1", nil))
	err := en.runUpdate(false)
	var ce *codedError
	if !errors.As(err, &ce) || ce.code != 2 {
		t.Fatalf("runUpdate err = %v, want an exit-2 codedError", err)
	}
	if !strings.Contains(err.Error(), "built from source") {
		t.Fatalf("err = %v, want the built-from-source refusal", err)
	}
}

func TestRunUpdateUpToDate(t *testing.T) {
	en := newCLI()
	oldVersion := version.Version
	version.Version = "9.9.9"
	t.Cleanup(func() { version.Version = oldVersion })

	en.pointClientAt(t, mockGitHub(t, "v0.9.1", nil))
	if err := en.runUpdate(false); err != nil {
		t.Fatalf("runUpdate = %v, want nil", err)
	}
}

func TestRunUpdateCheckReportsAvailable(t *testing.T) {
	en := newCLI()
	oldVersion := version.Version
	version.Version = "0.0.1"
	t.Cleanup(func() { version.Version = oldVersion })

	en.pointClientAt(t, mockGitHub(t, "v0.9.1", nil))
	err := en.runUpdate(true)
	var ce *codedError
	if !errors.As(err, &ce) {
		t.Fatalf("runUpdate err = %v, want codedError", err)
	}
	if ce.code != 1 {
		t.Errorf("exit code = %d, want 1", ce.code)
	}
	if !ce.silent {
		t.Error("--check exit must be silent")
	}
}

func TestRunUpdateCheckError(t *testing.T) {
	en := newCLI()
	en.pointClientAt(t, mockGitHub(t, "", nil)) // server 404s the release call
	err := en.runUpdate(true)
	var ce *codedError
	if !errors.As(err, &ce) {
		t.Fatalf("runUpdate err = %v, want codedError", err)
	}
	if ce.code != 2 {
		t.Errorf("exit code = %d, want 2", ce.code)
	}
}

func TestRunUpdateDelegatesToLocalNPM(t *testing.T) {
	en := newCLI()
	oldPath, oldVersion := en.execPath, version.Version
	exe := filepath.Join("work", "project", "node_modules", "@enver-go", "enver-darwin-arm64", "bin", "enver")
	en.execPath = func() (string, error) { return exe, nil }
	version.Version = "0.0.1"
	t.Cleanup(func() { en.execPath, version.Version = oldPath, oldVersion })

	en.fakeUpdateSystem(t, update.System{})

	var gotName string
	var gotArgs []string
	oldDelegate := en.delegate
	en.delegate = func(name string, args []string) error { gotName, gotArgs = name, args; return nil }
	t.Cleanup(func() { en.delegate = oldDelegate })

	en.pointClientAt(t, mockGitHub(t, "v0.9.1", nil))
	if err := en.runUpdate(false); err != nil {
		t.Fatal(err)
	}
	if gotName != "npm" || len(gotArgs) != 4 || gotArgs[0] != "update" {
		t.Errorf("delegate = %s %v, want npm update with --prefix", gotName, gotArgs)
	}
}

func TestRunUpdateDelegateFailureExits2(t *testing.T) {
	en := newCLI()
	oldPath, oldVersion := en.execPath, version.Version
	en.execPath = func() (string, error) { return "/usr/local/bin/enver", nil }
	version.Version = "0.0.1"
	t.Cleanup(func() { en.execPath, version.Version = oldPath, oldVersion })

	// Force brew detection so the update delegates to brew.
	en.fakeUpdateSystem(t, update.System{
		LookPath: func(string) (string, error) { return "/usr/local/bin/brew", nil },
		Run: func(name string, args ...string) bool {
			return name == "/usr/local/bin/brew" && len(args) == 2 &&
				args[0] == "list" && args[1] == "enver"
		},
		Output: func(name string, args ...string) (string, error) { return "/usr/local", nil },
	})

	var gotName string
	var gotArgs []string
	oldDelegate := en.delegate
	en.delegate = func(name string, args []string) error {
		gotName, gotArgs = name, args
		return errors.New("brew upgrade failed")
	}
	t.Cleanup(func() { en.delegate = oldDelegate })

	en.pointClientAt(t, mockGitHub(t, "v0.9.1", nil))
	err := en.runUpdate(false)
	var ce *codedError
	if !errors.As(err, &ce) {
		t.Fatalf("runUpdate err = %v, want codedError", err)
	}
	if ce.code != 2 {
		t.Errorf("exit code = %d, want 2", ce.code)
	}
	if gotName != "brew" || len(gotArgs) != 2 || gotArgs[0] != "upgrade" || gotArgs[1] != "enver" {
		t.Errorf("delegate = %s %v, want brew upgrade enver", gotName, gotArgs)
	}
}
