package update

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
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
	got, err := NewClient(base).LatestVersion()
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

	c := NewClient(base)
	c.Backoff = time.Millisecond
	if _, err := c.LatestVersion(); err == nil {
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
	if _, err := NewClient(base).LatestVersion(); err == nil {
		t.Fatal("want error when tag_name is absent")
	}
}

func TestGetRejectsOversizedBodies(t *testing.T) {
	big := strings.Repeat("x", 1<<20+1)
	hits := 0
	base := testServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		_, _ = fmt.Fprint(w, big)
	}))
	c := NewClient(base)
	if _, err := c.LatestVersion(); err == nil || !strings.Contains(err.Error(), "response exceeds 1 MiB") {
		t.Fatalf("LatestVersion err = %v, want the 1 MiB cap", err)
	}
	if hits != 1 {
		t.Errorf("an oversized body must not be retried, attempts = %d", hits)
	}
}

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
		got, err := NewClient(base).LatestVersion()
		if ok && err != nil {
			t.Errorf("tag %q: unexpected error %v", tag, err)
		}
		if !ok && (err == nil || !strings.Contains(err.Error(), "invalid tag_name")) {
			t.Errorf("tag %q: got %q, %v; want an invalid tag_name error", tag, got, err)
		}
	}
}

func TestArtifactName(t *testing.T) {
	ext := "tar.gz"
	if runtime.GOOS == "windows" {
		ext = "zip"
	}
	want := fmt.Sprintf("enver_0.9.1_%s_%s.%s", runtime.GOOS, runtime.GOARCH, ext)
	if got := ArtifactName("v0.9.1"); got != want {
		t.Errorf("ArtifactName = %q, want %q", got, want)
	}
}
