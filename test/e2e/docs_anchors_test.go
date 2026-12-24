package e2e

import (
	"strings"
	"testing"
	"testing/fstest"
)

// TestDocAnchors pins how the anchor of a heading is made: the way GitHub
// makes it, since its pages are where the links end. Every row is a heading
// of a public page with the anchor GitHub gave it, read back from the page.
// A heading the rule cannot read sign by sign is refused rather than guessed,
// so a wrong link is never passed on a guess.
func TestDocAnchors(t *testing.T) {
	cases := []struct {
		name    string
		heading string
		anchor  string
	}{
		{"small letters and dashes for spaces", "## Working on one file", "working-on-one-file"},
		{"a comma is dropped", "### Stored content, and what pull guarantees", "stored-content-and-what-pull-guarantees"},
		{"brackets and back quotes are dropped", "## Fence (`unset`)", "fence-unset"},
		{"dots and slashes are dropped", "### Trusting `./.enver.yaml`", "trusting-enveryaml"},
		{"a leading dot leaves a dash at the start", "# .env import and export", "env-import-and-export"},
		{"a dropped sign between two spaces makes two dashes", "## remove · rename · duplicate · default", "remove--rename--duplicate--default"},
		{"an ampersand is dropped the same way", "## Calendar & Contacts", "calendar--contacts"},
		{"a question mark is dropped", "## Why Rust?", "why-rust"},
		{"quotes and brackets are dropped", "## Visual Studio Code - Open Source (\"Code - OSS\")", "visual-studio-code---open-source-code---oss"},
		{"digits stay, and so do the dashes between them", "## [1.13.0] 2027-02-04", "1130-2027-02-04"},
		{"an HTML comment is dropped and the text around it is not trimmed", "# GitHub Docs <!-- omit in toc -->", "github-docs-"},
		{"an emoji is dropped and the space next to it stays a dash", "## 🔒 Security notice", "-security-notice"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := docAnchors(c.heading + "\n")
			if err != nil {
				t.Fatalf("the rule refused the heading %q: %v", c.heading, err)
			}
			if !got[c.anchor] {
				t.Fatalf("the heading %q has no anchor %q among %v", c.heading, c.anchor, got)
			}
		})
	}

	t.Run("the second heading of the same text is told apart by a number", func(t *testing.T) {
		got, err := docAnchors("# Remotes\n\ntext\n\n## Remotes\n")
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"remotes", "remotes-1"} {
			if !got[want] {
				t.Fatalf("no anchor %q among %v", want, got)
			}
		}
		if len(got) != 2 {
			t.Fatalf("anchors = %v, want exactly remotes and remotes-1", got)
		}
	})

	t.Run("a heading inside fenced code is not a heading", func(t *testing.T) {
		got, err := docAnchors("## Real\n\n```yaml\n# ./.enver.yaml — patches the projected llm/ollama per key\n```\n")
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || !got["real"] {
			t.Fatalf("anchors = %v, want only the heading outside the fence", got)
		}
	})

	t.Run("a hash in the middle of a line is not a heading", func(t *testing.T) {
		got, err := docAnchors("      # get this token from https://vault.example\n")
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 0 {
			t.Fatalf("anchors = %v, want none: an indented hash is a comment of a code sample", got)
		}
	})

	t.Run("a heading the rule was not measured on is refused, not guessed", func(t *testing.T) {
		for _, heading := range []string{
			"## Some *emphasis* here",
			"## How GPT Pilot differs from _Smol developer_",
			"## a_word_with_underscores",
			"## See [the key in CI](secrets.md#the-key-in-ci)",
			"## A tag <br> in the middle",
			"## Ключ в CI",
			"## Title ##",
			"  ## Indented by two spaces",
		} {
			if _, err := docAnchors(heading + "\n"); err == nil {
				t.Errorf("the rule guessed the anchor of %q; it must say it cannot", heading)
			}
		}
	})

	t.Run("a setext heading is refused, not guessed", func(t *testing.T) {
		for _, body := range []string{
			"Title of the page\n=================\n\n## An ordinary heading\n",
			"  Title of the page\n  =================\n",
		} {
			if _, err := docAnchors(body); err == nil {
				t.Errorf("the rule read the setext heading %q as if it knew its anchor; it must say it cannot", body)
			}
		}
	})

	t.Run("a link whose anchor names no heading is reported", func(t *testing.T) {
		docs := fstest.MapFS{
			"from.md": &fstest.MapFile{Data: []byte("See [the trust rule](./to.md#trusst).\n")},
			"to.md":   &fstest.MapFile{Data: []byte("# To\n\n## Trust\n\ntext\n")},
		}
		problems, checked, withAnchor := linkProblems(docs, "from.md")
		want := `docs/from.md: link "./to.md#trusst" points at no heading of docs/to.md`
		if len(problems) != 1 || problems[0] != want {
			t.Fatalf("problems = %q, want exactly %q", problems, want)
		}
		if checked != 1 || withAnchor != 1 {
			t.Fatalf("looked at %d links, %d with an anchor; want 1 and 1", checked, withAnchor)
		}
	})

	t.Run("a link to a document the rule cannot read is reported as unchecked", func(t *testing.T) {
		docs := fstest.MapFS{
			"from.md": &fstest.MapFile{Data: []byte("See [the key](./to.md#the-key).\n")},
			"to.md":   &fstest.MapFile{Data: []byte("# To\n\n## The *key*\n")},
		}
		problems, _, _ := linkProblems(docs, "from.md")
		if len(problems) != 1 || !strings.Contains(problems[0], `link "./to.md#the-key" cannot be checked: line 3: the mark of emphasis '*'`) {
			t.Fatalf("problems = %q, want one that says the link cannot be checked and names the heading", problems)
		}
	})

	t.Run("a link whose anchor is a heading passes", func(t *testing.T) {
		docs := fstest.MapFS{
			"from.md": &fstest.MapFile{Data: []byte("See [the trust rule](./to.md#trust) and [the key](./to.md#the-key).\n")},
			"to.md":   &fstest.MapFile{Data: []byte("# To\n\n## Trust\n\n### The key\n")},
		}
		if problems, _, _ := linkProblems(docs, "from.md"); len(problems) != 0 {
			t.Fatalf("problems = %q, want none", problems)
		}
	})

	t.Run("a link to a file that is not there is reported", func(t *testing.T) {
		docs := fstest.MapFS{
			"from.md": &fstest.MapFile{Data: []byte("See [the rule](./gone.md#trust).\n")},
		}
		problems, checked, withAnchor := linkProblems(docs, "from.md")
		if len(problems) != 1 || !strings.HasPrefix(problems[0], `docs/from.md: link "./gone.md#trust" does not resolve: `) {
			t.Fatalf("problems = %q, want one that says the link does not resolve", problems)
		}
		if checked != 1 || withAnchor != 0 {
			t.Fatalf("looked at %d links, %d with an anchor; want 1 and 0: a link that does not resolve is not checked for its anchor", checked, withAnchor)
		}
	})

	t.Run("a document without a relative link to a markdown file proves nothing", func(t *testing.T) {
		docs := fstest.MapFS{
			"from.md": &fstest.MapFile{Data: []byte("See https://example.com and [the same page](#top).\n")},
		}
		problems, checked, _ := linkProblems(docs, "from.md")
		if checked != 0 || len(problems) != 1 || !strings.Contains(problems[0], "no relative markdown links found, so the check proves nothing") {
			t.Fatalf("problems = %q, checked = %d; want one that says the check proves nothing, and 0", problems, checked)
		}
	})
}
