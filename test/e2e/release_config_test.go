package e2e

import (
	"os"
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestReleaseConfigGuardsPrereleases pins the two switches that keep a
// pre-release tag (v0.21.0-beta.1) away from stable users: the GitHub release
// is marked as a pre-release, so releases/latest — which `enver update` and
// the installers read — stays on the last stable release, and the Homebrew
// cask is not pushed for it.
func TestReleaseConfigGuardsPrereleases(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repoRoot(), ".goreleaser.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Release struct {
			Prerelease string `yaml:"prerelease"`
		} `yaml:"release"`
		HomebrewCasks []struct {
			SkipUpload string `yaml:"skip_upload"`
		} `yaml:"homebrew_casks"`
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Release.Prerelease != "auto" {
		t.Errorf("release.prerelease = %q, want \"auto\": a tag with a pre-release suffix must publish as a pre-release", cfg.Release.Prerelease)
	}
	if len(cfg.HomebrewCasks) != 1 {
		t.Fatalf("homebrew_casks has %d entries, want 1", len(cfg.HomebrewCasks))
	}
	if got := cfg.HomebrewCasks[0].SkipUpload; got != "auto" {
		t.Errorf("homebrew_casks skip_upload = %q, want \"auto\": a pre-release must not push the cask to the tap", got)
	}
}
