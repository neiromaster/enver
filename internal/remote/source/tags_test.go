package source

import "testing"

// LatestTag ranks the tags of a github repository by semver precedence, so a
// source registered without a ref pins to the highest one.
func TestLatestTag(t *testing.T) {
	tests := []struct {
		name  string
		names []string
		want  string
		ok    bool
	}{
		{name: "numeric parts compare as numbers", names: []string{"v1.2.0", "v1.10.0"}, want: "v1.10.0", ok: true},
		{name: "the v prefix is optional", names: []string{"1.2.0", "1.10.0"}, want: "1.10.0", ok: true},
		{name: "major beats minor and patch", names: []string{"v1.9.9", "v2.0.0", "v1.10.0"}, want: "v2.0.0", ok: true},
		{name: "a release outranks its prerelease", names: []string{"v1.2.0-rc.1", "v1.2.0"}, want: "v1.2.0", ok: true},
		{name: "prerelease identifiers compare field by field", names: []string{"v1.2.0-alpha", "v1.2.0-rc.1", "v1.2.0-beta"}, want: "v1.2.0-rc.1", ok: true},
		{name: "numeric prerelease identifiers compare as numbers", names: []string{"v1.2.0-rc.2", "v1.2.0-rc.10"}, want: "v1.2.0-rc.10", ok: true},
		{name: "a numeric identifier ranks below an alphanumeric one", names: []string{"v1.2.0-alpha", "v1.2.0-1"}, want: "v1.2.0-alpha", ok: true},
		{name: "a longer prerelease outranks its prefix", names: []string{"v1.2.0-alpha", "v1.2.0-alpha.1"}, want: "v1.2.0-alpha.1", ok: true},
		{name: "tags of another shape are ignored", names: []string{"latest", "v1.2", "release-5", "v1.2.3+build", "v1.2.3"}, want: "v1.2.3", ok: true},
		{name: "an empty prerelease identifier is not a tag enver ranks", names: []string{"v1.2.3-", "v1.2.3-rc."}, want: "", ok: false},
		{name: "no tag of the shape", names: []string{"latest", "nightly"}, want: "", ok: false},
		{name: "no tags at all", names: nil, want: "", ok: false},
		{name: "two spellings of one version tie the same way", names: []string{"1.2.0", "v1.2.0"}, want: "v1.2.0", ok: true},
		{name: "the tie does not depend on the list order", names: []string{"v1.2.0", "1.2.0"}, want: "v1.2.0", ok: true},
		{name: "a leading zero still reads as a number", names: []string{"v2.0.0-rc.02", "v2.0.0-rc.1"}, want: "v2.0.0-rc.02", ok: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := LatestTag(tc.names)
			if got != tc.want || ok != tc.ok {
				t.Fatalf("LatestTag(%v) = (%q, %v), want (%q, %v)", tc.names, got, ok, tc.want, tc.ok)
			}
		})
	}
}

// GitHubRepo names the repository a github: source points at, for the API
// lookups default pinning makes.
func TestGitHubRepo(t *testing.T) {
	tests := []struct {
		raw   string
		owner string
		repo  string
		ok    bool
	}{
		{raw: "github:team/presets", owner: "team", repo: "presets", ok: true},
		{raw: "github:team/presets/llm/enver.yaml@v1.2.0", owner: "team", repo: "presets", ok: true},
		{raw: "github:team", ok: false},
		{raw: "gist:team/abc123", ok: false},
		{raw: "https://example.com/x.yaml", ok: false},
		{raw: "file:/tmp/x.yaml", ok: false},
		{raw: "github:team/presets@v1@v2", ok: false},
	}
	for _, tc := range tests {
		owner, repo, ok := GitHubRepo(tc.raw)
		if owner != tc.owner || repo != tc.repo || ok != tc.ok {
			t.Errorf("GitHubRepo(%q) = (%q, %q, %v), want (%q, %q, %v)", tc.raw, owner, repo, ok, tc.owner, tc.repo, tc.ok)
		}
	}
}

// IsGitHub and IsHTTPS tell the two forms a registration pins by default from
// the forms that carry their ref themselves.
func TestIsGitHubIsHTTPS(t *testing.T) {
	for _, raw := range []string{"github:team/presets", "github:team/presets@v1.2.0"} {
		if !IsGitHub(raw) {
			t.Errorf("IsGitHub(%q) = false, want true", raw)
		}
		if IsHTTPS(raw) {
			t.Errorf("IsHTTPS(%q) = true, want false", raw)
		}
	}
	for _, raw := range []string{"https://example.com/x.yaml", "https://example.com/x.yaml@v1"} {
		if !IsHTTPS(raw) {
			t.Errorf("IsHTTPS(%q) = false, want true", raw)
		}
		if IsGitHub(raw) {
			t.Errorf("IsGitHub(%q) = true, want false", raw)
		}
	}
	for _, raw := range []string{"gist:team/abc123", "file:/tmp/x.yaml", "http://example.com/x.yaml", "no-scheme"} {
		if IsGitHub(raw) || IsHTTPS(raw) {
			t.Errorf("IsGitHub/IsHTTPS(%q): a %s has no default pin", raw, raw)
		}
	}
}
