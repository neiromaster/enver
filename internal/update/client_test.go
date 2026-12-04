package update

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// testServer spins up an httptest server rooted at the API-relative paths the
// Client calls and returns its base URL.
func testServer(t *testing.T, handler http.Handler) string {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestLatestVersion(t *testing.T) {
	base := testServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/neiromaster/enver/releases/latest" {
			http.NotFound(w, r)
			return
		}
		_, _ = fmt.Fprint(w, `{"tag_name":"v0.9.1"}`)
	}))
	got, err := NewClient(base, base).LatestVersion()
	if err != nil {
		t.Fatal(err)
	}
	if got != "v0.9.1" {
		t.Errorf("LatestVersion = %q, want v0.9.1", got)
	}
}

func TestLatestVersionRetriesThenFails(t *testing.T) {
	hits := 0
	base := testServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	old := retryBackoff
	retryBackoff = time.Millisecond
	t.Cleanup(func() { retryBackoff = old })

	if _, err := NewClient(base, base).LatestVersion(); err == nil {
		t.Fatal("want error after 3 failed attempts")
	}
	if hits != 3 {
		t.Errorf("attempts = %d, want 3", hits)
	}
}

func TestLatestVersionMissingTag(t *testing.T) {
	base := testServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `{}`)
	}))
	if _, err := NewClient(base, base).LatestVersion(); err == nil {
		t.Fatal("want error when tag_name is absent")
	}
}

func TestChecksumsAndDownload(t *testing.T) {
	const (
		tag     = "v0.9.1"
		archive = "enver_0.9.1_darwin_arm64.tar.gz"
	)
	base := testServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/neiromaster/enver/releases/download/v0.9.1/checksums.txt":
			_, _ = fmt.Fprintf(w, "abc123  %s\n", archive)
		case "/neiromaster/enver/releases/download/v0.9.1/" + archive:
			_, _ = fmt.Fprint(w, "binary-data")
		default:
			http.NotFound(w, r)
		}
	}))
	c := NewClient(base, base)

	sums, err := c.Checksums(tag)
	if err != nil {
		t.Fatal(err)
	}
	if sums[archive] != "abc123" {
		t.Errorf("Checksums[%s] = %q, want abc123", archive, sums[archive])
	}

	data, err := c.Download(tag, archive)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "binary-data" {
		t.Errorf("Download = %q, want binary-data", data)
	}
}

// TestGetRejectsOversizedBodies pins the response caps: release metadata and
// checksums.txt stop at 1 MiB, archives at maxArchiveBytes. A hostile or
// broken server cannot make enver buffer an unbounded body.
func TestGetRejectsOversizedBodies(t *testing.T) {
	big := strings.Repeat("x", 1<<20+1)
	hits := 0
	base := testServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		_, _ = fmt.Fprint(w, big)
	}))
	c := NewClient(base, base)
	if _, err := c.LatestVersion(); err == nil || !strings.Contains(err.Error(), "response exceeds 1 MiB") {
		t.Fatalf("LatestVersion err = %v, want the 1 MiB cap", err)
	}
	if hits != 1 {
		t.Errorf("an oversized body must not be retried, attempts = %d", hits)
	}
	if _, err := c.Checksums("v1.0.0"); err == nil || !strings.Contains(err.Error(), "response exceeds 1 MiB") {
		t.Fatalf("Checksums err = %v, want the 1 MiB cap", err)
	}

	old := maxArchiveBytes
	maxArchiveBytes = 1 << 20
	t.Cleanup(func() { maxArchiveBytes = old })
	if _, err := c.Download("v1.0.0", "a.tar.gz"); err == nil || !strings.Contains(err.Error(), "response exceeds 1 MiB") {
		t.Fatalf("Download err = %v, want the archive cap", err)
	}
	maxArchiveBytes = 2 << 20
	if b, err := c.Download("v1.0.0", "a.tar.gz"); err != nil || len(b) != len(big) {
		t.Fatalf("Download under the cap = %d bytes, %v", len(b), err)
	}
}

func TestArchiveCapIs64MiB(t *testing.T) {
	if maxArchiveBytes != 64<<20 {
		t.Fatalf("maxArchiveBytes = %d, want 64 MiB", maxArchiveBytes)
	}
}

// TestLatestVersionValidatesTag pins that the tag is checked before it is
// used to build download URLs: anything but a plain semver tag is refused
// instead of being quietly mapped to some version.
func TestLatestVersionValidatesTag(t *testing.T) {
	cases := map[string]bool{
		"v1.2.3":          true,
		"1.2.3":           true,
		"v1.2.3-rc.1":     true,
		"v1.2.3-beta-2.x": true,
		"../x":            false,
		"v1.2.3/../../":   false,
		"v1.2":            false,
		"v1.2.3\t":        false,
		"v1.2.3-":         false,
		"v1.2.3-rc/1":     false,
		"v1.2.3\nv9.9.9":  false,
		"v1.2.3+build.7":  false,
	}
	for tag, ok := range cases {
		base := testServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := json.Marshal(map[string]string{"tag_name": tag})
			_, _ = w.Write(b)
		}))
		got, err := NewClient(base, base).LatestVersion()
		if ok && err != nil {
			t.Errorf("tag %q: unexpected error %v", tag, err)
		}
		if !ok && (err == nil || !strings.Contains(err.Error(), "invalid tag_name")) {
			t.Errorf("tag %q: got %q, %v; want an invalid tag_name error", tag, got, err)
		}
	}
}
