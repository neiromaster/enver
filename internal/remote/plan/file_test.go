package plan_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/remote/fetch"
	"github.com/neiromaster/enver/internal/remote/plan"
	"github.com/neiromaster/enver/internal/remote/source"
)

// fileNet serves file: sources from disk and every other source from n.
func fileNet(n *fakeNet) func(url, ref string) ([]byte, string, error) {
	f := fetch.DefaultFetcher()
	return func(url, ref string) ([]byte, string, error) {
		if source.IsFile(url) {
			return f.Fetch(url, ref)
		}
		return n.fetch(url, ref)
	}
}

// writeSourceFile writes a remote file and returns its file: source spelling.
func writeSourceFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "enver.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return "file:" + filepath.ToSlash(path)
}

// childTree is a remote file with one profile declaring one nested record.
func childTree(name, childURL string) string {
	return "profiles:\n  p:\n    env:\n      K: v\nremotes:\n  " + name + ":\n    url: " + childURL + "\n"
}

// A file: record is read from disk with no host of its own: Hosts holds the
// hosts of the nested records the file declares, the host policy is asked
// about those, and the file's own content reaches the gate like any other.
func TestPlanFileSource(t *testing.T) {
	const childURL = "https://cdn.example.net/x.yaml"
	fileURL := writeSourceFile(t, rootOnlyTree(childURL))
	n := newNet()
	n.add(childURL, "", leafDoc, "")
	opts := options(n, newMemStored())
	opts.Fetch = fileNet(n)
	opts.Policy = newHostPolicy{allowed: map[string]bool{"cdn.example.net": true}}

	p, err := plan.Build("f", model.Record{URL: fileURL}, opts)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(p.Steps) != 2 || stepAt(t, p, "f").Kind != plan.Fetch || stepAt(t, p, "f/b").Kind != plan.Fetch {
		t.Fatalf("Steps = %+v, want Fetch for f and f/b", p.Steps)
	}
	if got := stepAt(t, p, "f").Record.URL; got != fileURL {
		t.Errorf("root step record url = %q, want %q", got, fileURL)
	}
	if !slices.Equal(p.Hosts, []string{"cdn.example.net"}) {
		t.Errorf("Hosts = %v, want only the nested host [cdn.example.net]", p.Hosts)
	}
	if !slices.Equal(p.NewHosts, []string{"cdn.example.net"}) {
		t.Errorf("NewHosts = %v, want [cdn.example.net]", p.NewHosts)
	}
}

// The file: record is not counted against the tree limits: its own entry, its
// bytes and its level cost nothing, while the nested records the file declares
// are counted by the common rules.
func TestPlanFileRecordIsExemptFromTreeLimits(t *testing.T) {
	t.Run("records", func(t *testing.T) {
		const c1, c2 = "https://example.com/c1.yaml", "https://example.com/c2.yaml"
		one := writeSourceFile(t, childTree("c", c1))
		n := newNet()
		n.add(c1, "", leafDoc, "")
		opts := options(n, newMemStored())
		opts.Fetch = fileNet(n)
		opts.Limits = plan.Limits{Records: 1}
		if _, err := plan.Build("f", model.Record{URL: one}, opts); err != nil {
			t.Fatalf("Build with one nested record and a limit of 1: %v", err)
		}

		two := writeSourceFile(t, childTree("c1", c1)+"  c2:\n    url: "+c2+"\n")
		n.add(c2, "", leafDoc, "")
		opts = options(n, newMemStored())
		opts.Fetch = fileNet(n)
		opts.Limits = plan.Limits{Records: 1}
		if _, err := plan.Build("f", model.Record{URL: two}, opts); err == nil || !strings.Contains(err.Error(), "exceeds the 1 record limit (2)") {
			t.Fatalf("Build err = %v, want the record limit refusal for the second nested record", err)
		}
	})

	t.Run("bytes", func(t *testing.T) {
		const c = "https://example.com/c.yaml"
		doc := "profiles:\n  p:\n    env:\n      K: v\n# " + strings.Repeat("x", 200) + "\nremotes:\n  c:\n    url: " + c + "\n"
		fileURL := writeSourceFile(t, doc)
		n := newNet()
		n.add(c, "", leafDoc, "")
		opts := options(n, newMemStored())
		opts.Fetch = fileNet(n)
		opts.Limits = plan.Limits{Bytes: len(leafDoc)}
		if _, err := plan.Build("f", model.Record{URL: fileURL}, opts); err != nil {
			t.Fatalf("Build with file content past the byte limit and a nested record at it: %v", err)
		}
	})

	t.Run("depth", func(t *testing.T) {
		const (
			a = "https://example.com/a.yaml"
			b = "https://example.com/b.yaml"
			c = "https://example.com/c.yaml"
		)
		shallow := writeSourceFile(t, childTree("a", a))
		n := newNet()
		n.add(a, "", childTree("b", b), "")
		n.add(b, "", leafDoc, "")
		opts := options(n, newMemStored())
		opts.Fetch = fileNet(n)
		opts.Limits = plan.Limits{Depth: 2}
		if _, err := plan.Build("f", model.Record{URL: shallow}, opts); err != nil {
			t.Fatalf("Build with two nested levels under a file: %v", err)
		}

		deep := writeSourceFile(t, childTree("a", a))
		n.add(b, "", childTree("c", c), "")
		n.add(c, "", leafDoc, "")
		opts = options(n, newMemStored())
		opts.Fetch = fileNet(n)
		opts.Limits = plan.Limits{Depth: 2}
		if _, err := plan.Build("f", model.Record{URL: deep}, opts); err == nil || !strings.Contains(err.Error(), "depth limit of 2: a -> b -> c") {
			t.Fatalf("Build err = %v, want the depth refusal naming the nested chain", err)
		}
	})
}
