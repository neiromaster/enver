package e2e

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"unicode"
)

func TestDocumentedKeyExportIsPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix file permissions")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not installed")
	}
	s := newSandbox(t)
	if err := os.MkdirAll(filepath.Dir(s.keyPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	newKeyFile(t, s.keyPath(), 3)
	want := strings.TrimSpace(s.readFile(s.keyPath()))
	doc := s.readFile(filepath.Join(repoRoot(), "docs", "secrets.md"))
	blocks := regexp.MustCompile("(?ms)^```bash\n(.*?)^```$").FindAllStringSubmatch(strings.ReplaceAll(doc, "\r\n", "\n"), -1)
	var example string
	for _, block := range blocks {
		if strings.Contains(block[1], "enver key export") {
			if example != "" {
				t.Fatal("expected only one Bash key export example")
			}
			example = block[1]
		}
	}
	if example == "" {
		t.Fatal("missing Bash key export example in docs/secrets.md")
	}
	run := func(existing string) ([]byte, error) {
		script := "umask 022\n"
		if existing != "" {
			script += `mktemp() { printf '%s\n' "$existing"; }` + "\n"
		}
		cmd := exec.Command(bash, "--noprofile", "--norc", "-c", script+example)
		cmd.Dir = s.project
		cmd.Env = []string{
			"HOME=" + s.home, "XDG_CONFIG_HOME=" + filepath.Join(s.home, ".config"),
			"TMPDIR=" + s.home, "PATH=" + filepath.Dir(enverBin) + ":/usr/bin:/bin",
			"existing=" + existing, "GOCOVERDIR=" + os.Getenv("GOCOVERDIR"),
		}
		if existing == "" {
			return cmd.CombinedOutput()
		}
		return cmd.Output()
	}
	out, err := run("")
	if err != nil {
		t.Fatal("documented key export failed")
	}
	if info, err := os.Lstat(filepath.Join(s.project, "key.json")); err == nil {
		t.Fatalf("export created key.json in CWD with mode %04o", info.Mode().Perm())
	}
	paths, err := filepath.Glob(filepath.Join(s.home, "enver-key.*", "key.json"))
	if err != nil || len(paths) != 1 || string(out) != paths[0]+"\n" {
		t.Fatal("expected only the absolute path of one export under HOME")
	}
	file := paths[0]
	dir := filepath.Dir(file)
	d, err := os.Lstat(dir)
	if err != nil || !d.IsDir() || d.Mode().Perm() != 0o700 {
		t.Fatal("expected a private directory (0700)")
	}
	f, err := os.Lstat(file)
	if err != nil || !f.Mode().IsRegular() || f.Mode().Perm() != 0o600 {
		t.Fatal("expected a private regular file (0600)")
	}
	if strings.TrimSpace(s.readFile(file)) != want {
		t.Fatal("export differs from the synthetic key record")
	}

	// Force a collision without changing the example's shell options or redirect.
	newKeyFile(t, file, 7)
	before := s.readFile(file)
	out, err = run(dir)
	if err == nil || len(out) != 0 || s.readFile(file) != before {
		t.Fatal("export must refuse an existing file without changing it or reporting success")
	}
}

func TestDocsFileSourceSizeLimit(t *testing.T) {
	doc := readFileString(t, filepath.Join(repoRoot(), "docs", "remotes.md"))
	_, sources, _ := strings.Cut(strings.ReplaceAll(doc, "\r\n", "\n"), "\n### Sources\n")
	sources, _, _ = strings.Cut(sources, "\n### ")
	item := regexp.MustCompile("(?m)^- `file:<path>`[^\n]*(?:\n  [^\n]*)*").FindString(sources)
	if item == "" {
		t.Fatal("docs/remotes.md: Sources is missing the file: entry")
	}
	text := strings.Join(strings.Fields(item), " ")
	if !regexp.MustCompile(`(?:^| )8 MiB per file`).MatchString(text) || strings.Contains(text, "16 MiB") {
		t.Fatal("docs/remotes.md: the file: entry must state the 8 MiB per file limit, not the network tree budget")
	}
}

func TestHomebrewVerificationNote(t *testing.T) {
	readme := readFileString(t, filepath.Join(repoRoot(), "README.md"))
	_, install, _ := strings.Cut(readme, "**Homebrew**")
	brew, _, _ := strings.Cut(install, "**Go**")
	text := strings.Join(strings.Fields(brew), " ")
	for _, want := range []string{"not notarized", "quarantine", "gh attestation verify ARCHIVE -R neiromaster/enver"} {
		if !strings.Contains(text, want) {
			t.Errorf("Homebrew instructions missing %q", want)
		}
	}
}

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
		"enver hook bash|zsh|fish|pwsh",
		`eval "$(enver hook zsh)"`,
		"are not exported:",
		"## Shell integration",
		"enver publish init [--file <path>]        Create a starter config file marked for publication",
		"enver shim <profile> <cmd> --as <name> [--dir <dir>] [--force]  Create a script that runs <cmd> through enver x with <profile>",
		"## Shims",
		"the same as",
		"never overwritten without `--force`",
	} {
		if !strings.Contains(cliDoc, want) {
			t.Errorf("docs/cli.md lacks %q", want)
		}
	}
	remotesDoc := read("remotes.md")
	for _, want := range []string{
		"enver seal --file team.yaml -o sealed.yaml",
		"enver remote update --file team.yaml --force",
		"`enver publish init` writes a starter file",
		"`enver remote add file:./enver.yaml --as test`",
		"### Checking a pull request with the GitHub Action",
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

// TestChangelogMigrationSteps keeps the upgrade path of the v0.20.0 breaking
// changes in one place: its first entry names the commands to run, and decrypt
// comes before the upgrade, since no command of that release reads what earlier
// releases encrypted.
func TestChangelogMigrationSteps(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repoRoot(), "CHANGELOG.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(strings.ReplaceAll(string(data), "\r\n", "\n"), "## v0.20.0 ")
	if !ok {
		t.Fatal("CHANGELOG.md has no v0.20.0 section")
	}
	if i := strings.Index(section, "\n## "); i >= 0 {
		section = section[:i]
	}
	_, entries, _ := strings.Cut(section, "\n- ")
	first, _, _ := strings.Cut(entries, "\n- ")
	for _, want := range []string{"**Breaking:**", "enver decrypt", "enver validate", "enver allow", "enver encrypt"} {
		if !strings.Contains(first, want) {
			t.Errorf("the first v0.20.0 entry lacks %q:\n%s", want, first)
		}
	}
	// No command rewrites the old values in place, because none exists; and
	// decrypt comes first, named for the format it saves.
	if strings.Contains(first, "--upgrade") {
		t.Errorf("the first v0.20.0 entry must not offer an in-place upgrade:\n%s", first)
	}
	_, afterDecrypt, _ := strings.Cut(first, "enver decrypt")
	if !strings.Contains(afterDecrypt, "before") || !strings.Contains(first, "enc:v3") {
		t.Errorf("the first v0.20.0 entry must say decrypt runs before upgrading, and name the format it saves:\n%s", first)
	}
}

// docLinkRe matches a markdown inline link target. Only relative .md targets
// are checked: external URLs, anchors of the same page and non-markdown files
// resolve elsewhere and are not this test's business.
var docLinkRe = regexp.MustCompile(`\]\(([^)\s]+)\)`)

func checkDocLinks(t *testing.T, name string) {
	t.Helper()
	// Rooting the check at docs/ keeps a target from resolving outside it.
	problems, checked, withAnchor := linkProblems(os.DirFS(filepath.Join(repoRoot(), "docs")), name)
	for _, problem := range problems {
		t.Error(problem)
	}
	t.Logf("docs/%s: %d relative markdown links, %d of them with an anchor", name, checked, withAnchor)
}

// linkProblems returns what is wrong with the links of one document among a
// set of documents, and how many relative links to a markdown file it looked
// at, how many of them with an anchor. A relative link to a markdown file
// must resolve, and its anchor must be one of the headings of that file.
func linkProblems(docsFS fs.FS, name string) (problems []string, checked, withAnchor int) {
	data, err := fs.ReadFile(docsFS, name)
	if err != nil {
		return []string{fmt.Sprintf("docs/%s: cannot be read: %v", name, err)}, 0, 0
	}
	for _, m := range docLinkRe.FindAllStringSubmatch(string(data), -1) {
		file, anchor, _ := strings.Cut(m[1], "#")
		if file == "" || path.IsAbs(file) ||
			!strings.HasSuffix(file, ".md") || strings.Contains(file, "://") {
			continue
		}
		checked++
		file = path.Clean(file)
		if _, err := fs.Stat(docsFS, file); err != nil {
			problems = append(problems, fmt.Sprintf("docs/%s: link %q does not resolve: %v", name, m[1], err))
			continue
		}
		if anchor == "" {
			continue
		}
		withAnchor++
		anchors, err := docAnchorsIn(docsFS, file)
		if err != nil {
			problems = append(problems, fmt.Sprintf("docs/%s: link %q cannot be checked: %v", name, m[1], err))
			continue
		}
		if !anchors[anchor] {
			problems = append(problems, fmt.Sprintf("docs/%s: link %q points at no heading of docs/%s", name, m[1], file))
		}
	}
	if checked == 0 {
		return []string{fmt.Sprintf("docs/%s: no relative markdown links found, so the check proves nothing", name)}, checked, withAnchor
	}
	return problems, checked, withAnchor
}

// docAnchorsIn reads the anchors of one document.
func docAnchorsIn(docsFS fs.FS, file string) (map[string]bool, error) {
	body, err := fs.ReadFile(docsFS, file)
	if err != nil {
		return nil, err
	}
	return docAnchors(string(body))
}

// The rule below makes an anchor the way GitHub does, as far as that was read
// back from its pages: letters and digits stay, a space becomes a dash, a
// sign is dropped, and nothing is trimmed, so a dropped sign between two
// spaces leaves two dashes. What no page showed is refused instead of
// guessed, and the refusal names the heading: a document that gets one of
// those headings makes this test say so, instead of passing on a guess.
var (
	docAtxRe             = regexp.MustCompile(`^(#{1,6}) (.*)$`)
	docIndentedHeadingRe = regexp.MustCompile(`^ {1,3}#{1,6} `)
	docSetextRe          = regexp.MustCompile(`^ {0,3}(=+|-+)$`)
	docCommentRe         = regexp.MustCompile(`<!--.*?-->`)
	docClosingRe         = regexp.MustCompile(`\s#`)
)

// docAnchors returns the anchors of the headings of a markdown document. It
// fails on a heading the rule was not measured on.
func docAnchors(body string) (map[string]bool, error) {
	anchors := map[string]bool{}
	seen := map[string]int{}
	inFence := false
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "```") || strings.HasPrefix(strings.TrimSpace(line), "~~~") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		m := docAtxRe.FindStringSubmatch(line)
		if m == nil {
			if docIndentedHeadingRe.MatchString(line) {
				return nil, fmt.Errorf("line %d: a heading indented with spaces (%q): the anchor rule was not measured on it", i+1, strings.TrimSpace(line))
			}
			// A line of text underlined with = or - is a heading too.
			if strings.TrimSpace(line) != "" &&
				i+1 < len(lines) && docSetextRe.MatchString(lines[i+1]) {
				return nil, fmt.Errorf("line %d: a heading underlined with = or - (%q): the anchor rule was not measured on it", i+1, line)
			}
			continue
		}
		text := m[2]
		if strings.HasSuffix(strings.TrimSpace(text), "#") && docClosingRe.MatchString(text) {
			return nil, fmt.Errorf("line %d: a heading closed with # (%q): the anchor rule was not measured on it", i+1, text)
		}
		text = docCommentRe.ReplaceAllString(text, "")
		if strings.Contains(text, "<") || strings.Contains(text, "](") {
			return nil, fmt.Errorf("line %d: a heading with a link or a tag (%q): the anchor rule was not measured on it", i+1, text)
		}
		anchor, err := docAnchorOf(text)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w (%q)", i+1, err, text)
		}
		n := seen[anchor]
		seen[anchor] = n + 1
		if n > 0 {
			anchor = fmt.Sprintf("%s-%d", anchor, n)
		}
		anchors[anchor] = true
	}
	return anchors, nil
}

// docAnchorOf makes the anchor of the text of one heading.
func docAnchorOf(text string) (string, error) {
	var b strings.Builder
	for _, r := range strings.ToLower(text) {
		switch {
		case r == ' ':
			b.WriteRune('-')
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-':
			b.WriteRune(r)
		case r == '*' || r == '_':
			// A mark of emphasis is markup, not a sign: GitHub drops it with
			// the emphasis, which no plain reading of the line can tell from
			// an underscore that is part of a name.
			return "", fmt.Errorf("the mark of emphasis %q in a heading: the anchor rule was not measured on it", r)
		case r < 0x80 && (unicode.IsPunct(r) || unicode.IsSymbol(r)):
			// A sign of ASCII is dropped.
		case r >= 0x80 && (unicode.IsPunct(r) || unicode.IsSymbol(r)):
			// A sign outside ASCII, an emoji among them, is dropped.
		default:
			return "", fmt.Errorf("the character %q in a heading: the anchor rule was not measured on it", r)
		}
	}
	return b.String(), nil
}
