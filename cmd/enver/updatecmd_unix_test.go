//go:build unix

package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/update"
	"github.com/neiromaster/enver/internal/version"
)

func TestRunUpdateSelfReplacesDirectBinary(t *testing.T) {
	en := newCLI()
	dir := t.TempDir()
	exe := filepath.Join(dir, "enver")
	if err := os.WriteFile(exe, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}

	body := "new-enver-binary"
	data := tarGzBinary(t, "enver", body)
	archive := fmt.Sprintf("enver_0.9.1_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	sum := fmt.Sprintf("%x", sha256.Sum256(data))
	assets := map[string]string{
		"/neiromaster/enver/releases/download/v0.9.1/checksums.txt": fmt.Sprintf("%s  %s\n", sum, archive),
		"/neiromaster/enver/releases/download/v0.9.1/" + archive:    string(data),
	}

	oldPath, oldVersion := en.execPath, version.Version
	en.execPath = func() (string, error) { return exe, nil }
	version.Version = "0.0.1"
	t.Cleanup(func() { en.execPath, version.Version = oldPath, oldVersion })

	en.fakeUpdateSystem(t, update.System{})
	var stderr bytes.Buffer
	en.errorOut = &stderr

	en.pointClientAt(t, mockGitHub(t, "v0.9.1", assets))
	if err := en.runUpdate(false); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != body {
		t.Errorf("updated binary = %q, want %q", got, body)
	}
	if !strings.Contains(stderr.String(), "release is not signed (published before signing was introduced)") {
		t.Errorf("stderr = %q, want the unsigned-release warning for v0.9.1", stderr.String())
	}
}

func TestRunUpdateRefusesUnsignedNewRelease(t *testing.T) {
	en := newCLI()
	exe := filepath.Join(t.TempDir(), "enver")
	if err := os.WriteFile(exe, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	// v1.0.0 is from the signed era: without its bundle the update is refused.
	assets := map[string]string{
		"/neiromaster/enver/releases/download/v1.0.0/checksums.txt": "abc123  enver_1.0.0_other.tar.gz\n",
	}

	oldPath, oldVersion := en.execPath, version.Version
	en.execPath = func() (string, error) { return exe, nil }
	version.Version = "0.0.1"
	t.Cleanup(func() { en.execPath, version.Version = oldPath, oldVersion })
	en.fakeUpdateSystem(t, update.System{})

	en.pointClientAt(t, mockGitHub(t, "v1.0.0", assets))
	err := en.runUpdate(false)
	var ce *codedError
	if !errors.As(err, &ce) || ce.code != 2 {
		t.Fatalf("runUpdate err = %v, want an exit-2 codedError", err)
	}
	if !strings.Contains(err.Error(), "not signed") {
		t.Fatalf("err = %v, want the not-signed refusal", err)
	}
	if got, _ := os.ReadFile(exe); string(got) != "old" {
		t.Errorf("exe changed on refusal: %q", got)
	}
}

func tarGzBinary(t *testing.T, name, body string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
