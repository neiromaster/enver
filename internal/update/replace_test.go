package update

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/sigstore/sigstore-go/pkg/root"
)

// fakeBinaryBody is the payload every platform's fakeArchive embeds.
const fakeBinaryBody = "new-enver-binary"

func TestArtifactName(t *testing.T) {
	ext := "tar.gz"
	if runtime.GOOS == "windows" {
		ext = "zip"
	}
	want := fmt.Sprintf("enver_0.9.1_%s_%s.%s", runtime.GOOS, runtime.GOARCH, ext)
	if got := artifactName("v0.9.1"); got != want {
		t.Errorf("artifactName = %q, want %q", got, want)
	}
}

// writeOldExe writes the binary a SelfReplace test starts from and returns
// its path.
func writeOldExe(t *testing.T) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "enver")
	if err := os.WriteFile(exe, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	return exe
}

func assertUntouched(t *testing.T, exe string) {
	t.Helper()
	if got, _ := os.ReadFile(exe); string(got) != "old" {
		t.Errorf("exe changed on refusal: %q", got)
	}
}

func TestSelfReplace(t *testing.T) {
	data := fakeArchive(t)
	sum := sha256Hex(data)
	// v0.9.1 predates release signing: the release has no bundle and goes
	// unsigned, which is the legacy path; verify_test.go covers signing.
	const tag = "v0.9.1"
	archive := artifactName(tag)
	base := testServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/neiromaster/enver/releases/download/v0.9.1/checksums.txt":
			_, _ = fmt.Fprintf(w, "%s  %s\n", sum, archive)
		case "/neiromaster/enver/releases/download/v0.9.1/" + archive:
			_, _ = w.Write(data)
		default:
			http.NotFound(w, r)
		}
	}))

	exe := writeOldExe(t)

	signed, err := SelfReplace(NewClient(base, base), exe, tag)
	if err != nil {
		t.Fatal(err)
	}
	if signed {
		t.Error("signed = true for a release without a signature bundle")
	}
	got, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != fakeBinaryBody {
		t.Errorf("replaced binary = %q, want %q", got, fakeBinaryBody)
	}
}

func TestSelfReplaceChecksumMismatch(t *testing.T) {
	data := fakeArchive(t)
	const tag = "v0.9.1"
	archive := artifactName(tag)
	base := testServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/neiromaster/enver/releases/download/v0.9.1/checksums.txt":
			_, _ = fmt.Fprintf(w, "deadbeef  %s\n", archive)
		case "/neiromaster/enver/releases/download/v0.9.1/" + archive:
			_, _ = w.Write(data)
		default:
			http.NotFound(w, r)
		}
	}))

	exe := writeOldExe(t)

	if _, err := SelfReplace(NewClient(base, base), exe, tag); err == nil {
		t.Fatal("want checksum mismatch error")
	}
	assertUntouched(t, exe)
}

func TestSelfReplaceChecksumsMissingEntry(t *testing.T) {
	base := testServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/neiromaster/enver/releases/download/v0.9.1/checksums.txt" {
			_, _ = fmt.Fprint(w, "abc123  some-other-file.tar.gz\n")
			return
		}
		http.NotFound(w, r)
	}))

	exe := writeOldExe(t)

	if _, err := SelfReplace(NewClient(base, base), exe, "v0.9.1"); err == nil {
		t.Fatal("want missing-entry error")
	}
}

func TestSelfReplaceRefusesUnsignedRelease(t *testing.T) {
	// v1.0.0 is firstSignedVersion or later: a release without its signature
	// bundle is refused before any archive is fetched.
	const tag = "v1.0.0"
	archive := artifactName(tag)
	base := testServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/neiromaster/enver/releases/download/v1.0.0/checksums.txt" {
			_, _ = fmt.Fprintf(w, "abc123  %s\n", archive)
			return
		}
		http.NotFound(w, r)
	}))

	exe := writeOldExe(t)

	_, err := SelfReplace(NewClient(base, base), exe, tag)
	if err == nil || !strings.Contains(err.Error(), "not signed") {
		t.Fatalf("SelfReplace = %v, want a not-signed refusal", err)
	}
	assertUntouched(t, exe)
}

func TestSelfReplaceRefusesSignatureOfAnotherTag(t *testing.T) {
	// The fixture bundle is a real signature by the Release workflow, but for
	// v0.0.0-rc.test; beside v1.0.0's checksums.txt it must not pass.
	const tag = "v1.0.0"
	archive := artifactName(tag)
	base := testServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/neiromaster/enver/releases/download/v1.0.0/checksums.txt":
			_, _ = fmt.Fprintf(w, "abc123  %s\n", archive)
		case "/neiromaster/enver/releases/download/v1.0.0/" + bundleAsset:
			_, _ = w.Write(fixture(t, "checksums.txt.sigstore.json"))
		default:
			http.NotFound(w, r)
		}
	}))

	c := NewClient(base, base)
	c.trustedRoot = func() (*root.TrustedRoot, error) { return fixtureTrustedRoot(t), nil }
	exe := writeOldExe(t)

	if _, err := SelfReplace(c, exe, tag); err == nil {
		t.Fatal("SelfReplace accepted a bundle signed for another tag")
	}
	assertUntouched(t, exe)
}

func TestSelfReplaceSignedReleaseProceedsToChecksum(t *testing.T) {
	// The fixture bundle verifies for its tag, so the update reaches the
	// archive; fake archive bytes do not match the signed checksum.
	tag := fixtureTag
	archive := artifactName(tag)
	base := testServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/neiromaster/enver/releases/download/" + tag + "/checksums.txt":
			_, _ = w.Write(fixture(t, "checksums.txt"))
		case "/neiromaster/enver/releases/download/" + tag + "/" + bundleAsset:
			_, _ = w.Write(fixture(t, "checksums.txt.sigstore.json"))
		case "/neiromaster/enver/releases/download/" + tag + "/" + archive:
			_, _ = w.Write(fakeArchive(t))
		default:
			http.NotFound(w, r)
		}
	}))

	c := NewClient(base, base)
	c.trustedRoot = func() (*root.TrustedRoot, error) { return fixtureTrustedRoot(t), nil }
	exe := writeOldExe(t)

	_, err := SelfReplace(c, exe, tag)
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch for "+archive) {
		t.Fatalf("SelfReplace = %v, want a checksum mismatch after the verified signature", err)
	}
	assertUntouched(t, exe)
}
