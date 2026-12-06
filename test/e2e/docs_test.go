package e2e

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestDocsReconciled pins the statements the docs make about the unset menus,
// completion and the default check, the seal command and its CI key recipe,
// and keeps their cross-links resolving so a moved section cannot leave a
// pointer rotting.
func TestDocsReconciled(t *testing.T) {
	read := func(name string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(repoRoot(), "docs", name))
		if err != nil {
			t.Fatal(err)
		}
		// Lines are compared as the document is written, CRLF checkouts aside.
		return strings.ReplaceAll(string(data), "\r\n", "\n")
	}

	configDoc := read("config.md")
	if strings.Contains(configDoc, "menus do not manage the list") {
		t.Errorf("docs/config.md still says the menus do not manage the unset list")
	}
	for _, want := range []string{
		"`enver edit` manages the list too",
		"](./profiles.md#editing-profiles))",
	} {
		if !strings.Contains(configDoc, want) {
			t.Errorf("docs/config.md lacks %q", want)
		}
	}
	cliDoc := read("cli.md")
	for _, want := range []string{
		"enver completion <shell>                  Print the completion script for bash, zsh, fish, or powershell",
		"follow their shell's instructions; Homebrew and",
		"default file completion",
		"enver seal --file <file> -o <out> [--force]",
	} {
		if !strings.Contains(cliDoc, want) {
			t.Errorf("docs/cli.md lacks %q", want)
		}
	}
	remotesDoc := read("remotes.md")
	for _, want := range []string{
		"enver seal --file team.yaml -o sealed.yaml",
		"enver pull --file team.yaml --force",
	} {
		if !strings.Contains(remotesDoc, want) {
			t.Errorf("docs/remotes.md lacks %q", want)
		}
	}
	secretsDoc := read("secrets.md")
	if want := "ENVER_KEY: ${{ secrets.ENVER_KEY }}"; !strings.Contains(secretsDoc, want) {
		t.Errorf("docs/secrets.md lacks %q", want)
	}
	if stale := "prefer placing the key file at"; strings.Contains(secretsDoc, stale) {
		t.Errorf("docs/secrets.md still says %q", stale)
	}
	if want := "default naming no profile"; !strings.Contains(read("profiles.md"), want) {
		t.Errorf("docs/profiles.md lacks %q", want)
	}

	// The Layers section shows the rule and its examples, not the older
	// description of concatenated parents; the examples themselves are run
	// by TestLayersResolveAsDocumented.
	if stale := "`extends` lists concatenate"; strings.Contains(configDoc, stale) {
		t.Errorf("docs/config.md still says %q", stale)
	}
	if !strings.Contains(configDoc, layersTableHeader) {
		t.Errorf("docs/config.md lacks %q", layersTableHeader)
	}
	if want := "](./config.md#trusting-enveryaml)"; !strings.Contains(remotesDoc, want) {
		t.Errorf("docs/remotes.md lacks %q: the trust section must point at the project-file rule", want)
	}
	for _, term := range []string{"Layer", "Copy", "Patch", "Fence (`unset`)", "Record", "Projection", "Sidecar", "Seal", "Trust"} {
		if want := "## " + term + "\n"; !strings.Contains(read("glossary.md"), want) {
			t.Errorf("docs/glossary.md lacks an entry for %q", term)
		}
	}
	for _, name := range []string{"config.md", "cli.md", "profiles.md", "remotes.md", "secrets.md", "dotenv.md", "glossary.md"} {
		checkDocLinks(t, name)
	}
}

// TestChangelogMigrationSteps keeps the upgrade path of the unreleased
// breaking changes in one place: the first entry names the commands to run,
// and decrypt comes before the upgrade, since no command of this release
// reads what earlier releases encrypted.
func TestChangelogMigrationSteps(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repoRoot(), "CHANGELOG.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, unreleased, ok := strings.Cut(strings.ReplaceAll(string(data), "\r\n", "\n"), "## Unreleased\n")
	if !ok {
		t.Fatal("CHANGELOG.md has no Unreleased section")
	}
	if i := strings.Index(unreleased, "\n## "); i >= 0 {
		unreleased = unreleased[:i]
	}
	_, entries, _ := strings.Cut(unreleased, "\n- ")
	first, _, _ := strings.Cut(entries, "\n- ")
	for _, want := range []string{"**Breaking:**", "enver decrypt", "enver validate", "enver allow", "enver encrypt"} {
		if !strings.Contains(first, want) {
			t.Errorf("the first Unreleased entry lacks %q:\n%s", want, first)
		}
	}
	// No command rewrites the old values in place, because none exists; and
	// decrypt comes first, named for the format it saves.
	if strings.Contains(first, "--upgrade") {
		t.Errorf("the first Unreleased entry must not offer an in-place upgrade:\n%s", first)
	}
	_, afterDecrypt, _ := strings.Cut(first, "enver decrypt")
	if !strings.Contains(afterDecrypt, "before") || !strings.Contains(first, "enc:v3") {
		t.Errorf("the first Unreleased entry must say decrypt runs before upgrading, and name the format it saves:\n%s", first)
	}
}

// docLinkRe matches a markdown inline link target. Only relative .md targets
// are checked: external URLs, in-page anchors and non-markdown files resolve
// elsewhere and are not this test's business.
var docLinkRe = regexp.MustCompile(`\]\(([^)\s]+)\)`)

func checkDocLinks(t *testing.T, name string) {
	t.Helper()
	// Rooting the check at docs/ keeps a target from resolving outside it.
	docsFS := os.DirFS(filepath.Join(repoRoot(), "docs"))
	data, err := fs.ReadFile(docsFS, name)
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, m := range docLinkRe.FindAllStringSubmatch(string(data), -1) {
		target := m[1]
		if i := strings.IndexByte(target, '#'); i >= 0 {
			target = target[:i]
		}
		if target == "" || path.IsAbs(target) ||
			!strings.HasSuffix(target, ".md") || strings.Contains(target, "://") {
			continue
		}
		checked++
		if _, err := fs.Stat(docsFS, path.Clean(target)); err != nil {
			t.Errorf("docs/%s: link %q does not resolve: %v", name, m[1], err)
		}
	}
	if checked == 0 {
		t.Fatalf("docs/%s: no relative markdown links found, so the check proves nothing", name)
	}
}
