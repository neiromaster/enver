package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestReleaseConfigSignsChecksums pins the signing half of the supply chain:
// every release archive and checksums.txt carry a GitHub build-provenance
// attestation, checksums.txt is signed with cosign in keyless mode into a
// detached bundle, and the release job holds the two write permissions those
// need on top of publishing the release.
func TestReleaseConfigSignsChecksums(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repoRoot(), ".goreleaser.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Signs []struct {
			Cmd         string   `yaml:"cmd"`
			Artifacts   string   `yaml:"artifacts"`
			Args        []string `yaml:"args"`
			Signature   string   `yaml:"signature"`
			Certificate string   `yaml:"certificate"`
		} `yaml:"signs"`
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Signs) != 1 {
		t.Fatalf("signs has %d entries, want 1: checksums.txt is the one signed artifact", len(cfg.Signs))
	}
	sign := cfg.Signs[0]
	if sign.Cmd != "cosign" {
		t.Errorf("signs[0].cmd = %q, want cosign: goreleaser defaults to gpg, which cannot make a keyless bundle", sign.Cmd)
	}
	if sign.Artifacts != "checksum" {
		t.Errorf("signs[0].artifacts = %q, want checksum", sign.Artifacts)
	}
	args := strings.Join(sign.Args, " ")
	for _, want := range []string{"sign-blob", "--yes", "--bundle=${signature}", "${artifact}"} {
		if !strings.Contains(args, want) {
			t.Errorf("signs[0].args = %q, want it to contain %q", args, want)
		}
	}
	if !strings.Contains(sign.Signature, ".sigstore.json") {
		t.Errorf("signs[0].signature = %q, want the cosign bundle file name", sign.Signature)
	}
	if sign.Certificate != "" {
		t.Errorf("signs[0].certificate = %q, want empty: with a bundle the certificate travels inside it", sign.Certificate)
	}

	wfData, err := os.ReadFile(filepath.Join(repoRoot(), ".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]struct {
			Permissions map[string]string `yaml:"permissions"`
			Steps       []struct {
				Uses string            `yaml:"uses"`
				With map[string]string `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(wfData, &wf); err != nil {
		t.Fatal(err)
	}
	release, ok := wf.Jobs["release"]
	if !ok {
		t.Fatal("release.yml has no release job")
	}
	for perm, want := range map[string]string{"contents": "write", "id-token": "write", "attestations": "write"} {
		if got := release.Permissions[perm]; got != want {
			t.Errorf("release job permissions.%s = %q, want %q", perm, got, want)
		}
	}
	indexOf := func(prefix string) int {
		for i, step := range release.Steps {
			if strings.HasPrefix(step.Uses, prefix) {
				return i
			}
		}
		return -1
	}
	cosign := indexOf("sigstore/cosign-installer@")
	goreleaser := indexOf("goreleaser/goreleaser-action@")
	attest := indexOf("actions/attest-build-provenance@")
	if cosign < 0 {
		t.Fatal("release job has no sigstore/cosign-installer step: goreleaser needs cosign for the keyless signature")
	}
	if goreleaser < 0 {
		t.Fatal("release job has no goreleaser step")
	}
	if cosign > goreleaser {
		t.Error("cosign-installer must come before goreleaser")
	}
	if attest < 0 || attest < goreleaser {
		t.Fatal("release job must attest the release assets after goreleaser produced them")
	}
	var archiveAttest, checksumsAttest bool
	for _, step := range release.Steps {
		if !strings.HasPrefix(step.Uses, "actions/attest-build-provenance@") {
			continue
		}
		if step.With["subject-checksums"] == "dist/checksums.txt" {
			archiveAttest = true
		}
		if strings.Contains(step.With["subject-path"], "dist/checksums.txt") {
			checksumsAttest = true
		}
	}
	if !archiveAttest {
		t.Error("no attestation step names dist/checksums.txt as subject-checksums: every release archive must be attested")
	}
	if !checksumsAttest {
		t.Error("no attestation step names dist/checksums.txt as subject-path: the checksum file itself must be attested")
	}
}

// TestReleasingDocsTellHowToVerify pins the verification commands in the
// releasing guide: a reader must be able to check a downloaded release with
// the same two tools the signature and the attestations are made for.
func TestReleasingDocsTellHowToVerify(t *testing.T) {
	text := readFileString(t, filepath.Join(repoRoot(), "docs", "contributing.md"))
	for _, want := range []string{
		"gh attestation verify",
		"cosign verify-blob",
		"checksums.txt.sigstore.json",
		"https://github.com/neiromaster/enver/.github/workflows/release.yml@refs/tags/v",
		"https://token.actions.githubusercontent.com",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("docs/contributing.md lacks %q: the releasing guide must show how to verify a release", want)
		}
	}
}
