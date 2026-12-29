package update

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sigstore/sigstore-go/pkg/root"
)

// The fixtures are one real signed release: checksums.txt and the cosign
// bundle of the v0.0.0-rc.test test release, signed by this repository's
// Release workflow, and the Sigstore public-good trusted root they verified
// against.
const fixtureTag = "v0.0.0-rc.test"

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func fixtureTrustedRoot(t *testing.T) *root.TrustedRoot {
	t.Helper()
	tr, err := root.NewTrustedRootFromJSON(fixture(t, "trusted_root.json"))
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

func TestVerifySignedChecksums(t *testing.T) {
	err := verifySignedChecksums(fixtureTag,
		fixture(t, "checksums.txt"), fixture(t, "checksums.txt.sigstore.json"), fixtureTrustedRoot(t))
	if err != nil {
		t.Fatalf("verifySignedChecksums = %v, want nil", err)
	}
}

func TestVerifySignedChecksumsRejectsEditedChecksums(t *testing.T) {
	checksums := append([]byte(nil), fixture(t, "checksums.txt")...)
	checksums[0] ^= 0x01
	err := verifySignedChecksums(fixtureTag, checksums, fixture(t, "checksums.txt.sigstore.json"), fixtureTrustedRoot(t))
	if err == nil {
		t.Fatal("verifySignedChecksums accepted checksums.txt changed after signing")
	}
}

func TestVerifySignedChecksumsRejectsCorruptBundle(t *testing.T) {
	valid := fixture(t, "checksums.txt.sigstore.json")

	t.Run("not JSON", func(t *testing.T) {
		err := verifySignedChecksums(fixtureTag, fixture(t, "checksums.txt"), []byte("{"), fixtureTrustedRoot(t))
		if err == nil {
			t.Fatal("verifySignedChecksums accepted a bundle that is not JSON")
		}
	})

	t.Run("signature bytes altered", func(t *testing.T) {
		var doc map[string]json.RawMessage
		if err := json.Unmarshal(valid, &doc); err != nil {
			t.Fatal(err)
		}
		var sig map[string]json.RawMessage
		if err := json.Unmarshal(doc["messageSignature"], &sig); err != nil {
			t.Fatal(err)
		}
		var encoded string
		if err := json.Unmarshal(sig["signature"], &encoded); err != nil {
			t.Fatal(err)
		}
		raw, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			t.Fatal(err)
		}
		raw[0] ^= 0xff
		sig["signature"], _ = json.Marshal(base64.StdEncoding.EncodeToString(raw))
		doc["messageSignature"], _ = json.Marshal(sig)
		corrupt, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		err = verifySignedChecksums(fixtureTag, fixture(t, "checksums.txt"), corrupt, fixtureTrustedRoot(t))
		if err == nil {
			t.Fatal("verifySignedChecksums accepted a bundle whose signature was altered")
		}
	})
}

func TestVerifySignedChecksumsRejectsForeignIdentity(t *testing.T) {
	// The fixture bundle's certificate names the Release workflow running on
	// refs/tags/v0.0.0-rc.test; verified as any other tag it is signed by an
	// identity that must not be accepted.
	err := verifySignedChecksums("v0.21.0",
		fixture(t, "checksums.txt"), fixture(t, "checksums.txt.sigstore.json"), fixtureTrustedRoot(t))
	if err == nil || !strings.Contains(err.Error(), "no matching CertificateIdentity") {
		t.Fatalf("verifySignedChecksums for another tag = %v, want an identity mismatch", err)
	}
}

// TestVerifyReleaseMissingBundle pins the cutoff: a release before
// firstSignedVersion predates signing and goes unsigned; from
// firstSignedVersion on a missing bundle is a refusal.
func TestVerifyReleaseMissingBundle(t *testing.T) {
	cases := []struct {
		tag     string
		wantErr bool
	}{
		{"v0.21.0-beta.2", false},
		{"v0.21.0-beta.3", true},
		{"v0.21.0", true},
		{"v1.0.0", true},
	}
	for _, tc := range cases {
		hits := 0
		base := testServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits++
			http.NotFound(w, r)
		}))
		c := NewClient(base, base)
		c.trustedRoot = func() (*root.TrustedRoot, error) {
			t.Error("the trusted root is fetched although there is no bundle to verify")
			return nil, nil
		}
		signed, err := c.verifyRelease(tc.tag, fixture(t, "checksums.txt"))
		if hits != 1 {
			t.Errorf("%s: requests = %d, want 1: a missing bundle is not worth retrying", tc.tag, hits)
		}
		if tc.wantErr {
			if err == nil || !strings.Contains(err.Error(), "not signed") {
				t.Errorf("%s: verifyRelease = %v, %v; want a not-signed error", tc.tag, signed, err)
			}
			continue
		}
		if err != nil || signed {
			t.Errorf("%s: verifyRelease = %v, %v; want unsigned release accepted", tc.tag, signed, err)
		}
	}
}

func TestVerifyReleaseSigned(t *testing.T) {
	tag := fixtureTag
	base := testServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/neiromaster/enver/releases/download/"+tag+"/"+bundleAsset {
			_, _ = w.Write(fixture(t, "checksums.txt.sigstore.json"))
			return
		}
		http.NotFound(w, r)
	}))
	c := NewClient(base, base)
	c.trustedRoot = func() (*root.TrustedRoot, error) { return fixtureTrustedRoot(t), nil }
	signed, err := c.verifyRelease(tag, fixture(t, "checksums.txt"))
	if err != nil || !signed {
		t.Fatalf("verifyRelease = %v, %v; want a verified signed release", signed, err)
	}
}
