package e2e

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestPublishNpmDistTag pins the npm dist-tag a version publishes under: a
// stable version goes to latest, while a pre-release goes to the first
// identifier of its suffix. Every beta of every version then shares one moving
// beta channel (0.21.0-beta.1, 0.22.0-beta.1) instead of a tag per version.
func TestPublishNpmDistTag(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}
	script := filepath.ToSlash(filepath.Join(repoRoot(), "scripts", "publish-npm.sh"))
	cases := []struct{ version, want string }{
		{"0.20.0", "latest"},
		{"0.21.0-beta.1", "beta"},
		{"0.21.0-beta.12", "beta"},
		{"0.21.0-rc.1", "rc"},
		{"0.21.0-beta", "beta"},
		{"0.21.0-beta.1+build.7", "beta"},
		{"0.21.0-beta+build.7", "beta"},
	}
	for _, c := range cases {
		t.Run(c.version, func(t *testing.T) {
			cmd := exec.Command(bash, "-c", `source "$1"; dist_tag "$2"`, "_", script, c.version)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("bash: %v\n%s", err, out)
			}
			if got := strings.TrimSpace(string(out)); got != c.want {
				t.Errorf("dist_tag %s = %q, want %q", c.version, got, c.want)
			}
		})
	}
	text := readFileString(t, filepath.Join(repoRoot(), "scripts", "publish-npm.sh"))
	if !strings.Contains(text, `NPM_TAG="$(dist_tag "$VERSION")"`) {
		t.Error("publish-npm.sh must take its dist-tag from dist_tag")
	}
}

// TestPublishNpmPlaceholderVersion pins the guard that keeps a placeholder
// version off npm: 0.0.0 is what a from-source build carries, and a
// pre-release of it (0.0.0-rc.test) is a test tag rather than a release.
// Neither may ever be published, while the first real pre-release (0.1.0-rc.1)
// and any other version pass.
func TestPublishNpmPlaceholderVersion(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}
	script := filepath.ToSlash(filepath.Join(repoRoot(), "scripts", "publish-npm.sh"))
	cases := []struct {
		version string
		want    bool
	}{
		{"0.0.0", true},
		{"0.0.0-rc.test", true},
		{"0.0.0-rc.1", true},
		{"0.0.0+build.1", true},
		{"0.0.1", false},
		{"0.1.0-rc.1", false},
		{"0.21.0-beta.1", false},
	}
	for _, c := range cases {
		t.Run(c.version, func(t *testing.T) {
			cmd := exec.Command(bash, "-c", `source "$1"; if is_placeholder_version "$2"; then echo true; else echo false; fi`, "_", script, c.version)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("bash: %v\n%s", err, out)
			}
			want := "false"
			if c.want {
				want = "true"
			}
			if got := strings.TrimSpace(string(out)); got != want {
				t.Errorf("is_placeholder_version %s = %q, want %q", c.version, got, want)
			}
		})
	}
	text := readFileString(t, filepath.Join(repoRoot(), "scripts", "publish-npm.sh"))
	if !strings.Contains(text, `if is_placeholder_version "$VERSION"; then`) {
		t.Error("publish-npm.sh must refuse a placeholder version through is_placeholder_version")
	}
}
