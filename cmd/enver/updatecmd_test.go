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

func mockGitHub(t *testing.T, tag string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/neiromaster/enver/releases/latest" {
			if tag == "" {
				http.NotFound(w, r)
				return
			}
			_, _ = fmt.Fprintf(w, `{"tag_name":%q}`, tag)
			return
		}
		t.Errorf("unexpected request: %s", r.URL.Path)
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// pointClientAt routes the update client at the mock server and restores the
// real API base afterwards.
func (en *cli) pointClientAt(t *testing.T, base string) {
	t.Helper()
	old := en.newUpdateClient
	en.newUpdateClient = func() *update.Client { return update.NewClient(base) }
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

// Direct installs now require manual verification instead of replacing the running executable.
func TestRunUpdateManual(t *testing.T) {
	en := newCLI()
	old := version.Version
	version.Version = "0.0.1"
	t.Cleanup(func() { version.Version = old })
	exe := filepath.Join(t.TempDir(), "enver")
	if err := os.WriteFile(exe, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	en.execPath = func() (string, error) { return exe, nil }
	en.fakeUpdateSystem(t, update.System{})
	en.delegate = func(string, []string) error { t.Fatal("unexpected package manager"); return nil }
	en.pointClientAt(t, mockGitHub(t, "v1.2.3"))
	var err error
	out := captureStdout(t, func() { err = en.runUpdate(false) })
	var ce *codedError
	if !errors.As(err, &ce) || ce.code != 1 || !ce.silent {
		t.Fatalf("want silent update available, got %v", err)
	}
	for _, want := range []string{
		"https://github.com/neiromaster/enver/releases/tag/v1.2.3",
		"gh attestation verify " + update.ArtifactName("v1.2.3"),
		"-R neiromaster/enver",
		"--source-ref refs/tags/v1.2.3",
		"--signer-workflow neiromaster/enver/.github/workflows/release.yml",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %q", want, out)
		}
	}
	if strings.Contains(out, "updated to") {
		t.Error("claimed installation")
	}
	if b, e := os.ReadFile(exe); e != nil || string(b) != "old" {
		t.Fatal("executable changed")
	}
}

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

	en.pointClientAt(t, mockGitHub(t, "v0.9.1"))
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

	en.pointClientAt(t, mockGitHub(t, "v0.9.1"))
	if err := en.runUpdate(false); err != nil {
		t.Fatalf("runUpdate = %v, want nil", err)
	}
}

func TestRunUpdateCheckReportsAvailable(t *testing.T) {
	en := newCLI()
	oldVersion := version.Version
	version.Version = "0.0.1"
	t.Cleanup(func() { version.Version = oldVersion })

	en.pointClientAt(t, mockGitHub(t, "v0.9.1"))
	en.updateSystem = func() update.System { t.Fatal("--check probed package managers"); return update.System{} }
	var err error
	out := captureStdout(t, func() { err = en.runUpdate(true) })
	if out != "an update is available: 0.0.1 -> v0.9.1\n" {
		t.Errorf("--check output = %q", out)
	}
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
	en.pointClientAt(t, mockGitHub(t, "")) // server 404s the release call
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

	en.pointClientAt(t, mockGitHub(t, "v0.9.1"))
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

	en.pointClientAt(t, mockGitHub(t, "v0.9.1"))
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
