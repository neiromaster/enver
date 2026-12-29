package update

import (
	"crypto/sha256"
	"errors"
	"fmt"

	"github.com/sigstore/sigstore-go/pkg/bundle"
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/verify"
	"golang.org/x/mod/semver"
)

// bundleAsset is the cosign bundle of checksums.txt the release workflow
// publishes beside it.
const bundleAsset = "checksums.txt.sigstore.json"

// releaseIssuer is the OIDC issuer of the GitHub Actions token the release
// workflow signs with.
const releaseIssuer = "https://token.actions.githubusercontent.com"

// firstSignedVersion is the first release that publishes the signature
// bundle. Older releases were published before signing was introduced; from
// this version on a missing bundle means the release is broken or tampered.
const firstSignedVersion = "v0.21.0-beta.3"

// releaseIdentity is the certificate identity of the release workflow signing
// the tag: the workflow file on refs/tags/<tag>.
func releaseIdentity(tag string) string {
	return "https://github.com/" + repo + "/.github/workflows/release.yml@refs/tags/" + tag
}

// verifySignedChecksums verifies that bundleJSON is the release workflow's
// signature of checksums for tag, checked against the Sigstore trusted root.
func verifySignedChecksums(tag string, checksums, bundleJSON []byte, trusted root.TrustedMaterial) error {
	var b bundle.Bundle
	if err := b.UnmarshalJSON(bundleJSON); err != nil {
		return fmt.Errorf("parse %s: %w", bundleAsset, err)
	}
	identity, err := verify.NewShortCertificateIdentity(releaseIssuer, "", releaseIdentity(tag), "")
	if err != nil {
		return fmt.Errorf("certificate identity: %w", err)
	}
	verifier, err := verify.NewVerifier(trusted,
		verify.WithSignedCertificateTimestamps(1),
		verify.WithTransparencyLog(1),
		verify.WithIntegratedTimestamps(1),
	)
	if err != nil {
		return fmt.Errorf("build verifier: %w", err)
	}
	digest := sha256.Sum256(checksums)
	_, err = verifier.Verify(&b, verify.NewPolicy(
		verify.WithArtifactDigest("sha256", digest[:]),
		verify.WithCertificateIdentity(identity),
	))
	if err != nil {
		return fmt.Errorf("verify %s: %w", bundleAsset, err)
	}
	return nil
}

// verifyRelease downloads the release's signature bundle and checks it signs
// checksums. It reports whether the release is signed: a release older than
// firstSignedVersion has no bundle and goes unsigned; from firstSignedVersion
// on a missing bundle is an error.
func (c *Client) verifyRelease(tag string, checksums []byte) (bool, error) {
	bundleJSON, err := c.get(c.downloadURL(tag, bundleAsset), maxMetaBytes)
	if errors.Is(err, errNotFound) {
		if semver.Compare(canonicalVersion(tag), canonicalVersion(firstSignedVersion)) >= 0 {
			return false, fmt.Errorf("release %s is not signed: %s is missing", tag, bundleAsset)
		}
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("download %s: %w", bundleAsset, err)
	}
	trusted, err := c.trustedRoot()
	if err != nil {
		return false, fmt.Errorf("fetch the Sigstore trusted root: %w", err)
	}
	if err := verifySignedChecksums(tag, checksums, bundleJSON, trusted); err != nil {
		return false, err
	}
	return true, nil
}
