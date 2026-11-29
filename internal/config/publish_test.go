package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writePublishFile writes data to a fresh config file and returns its path.
func writePublishFile(t *testing.T, data string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// readPublishFile reads path and fails the test on error.
func readPublishFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestPublishStateReportsMarkedAndUnmarked(t *testing.T) {
	for _, c := range []struct {
		name string
		in   string
		want bool
	}{
		{"marked", "publish: true\nprofiles:\n  a:\n    env:\n      K: v\n", true},
		{"unmarked", "profiles:\n  a:\n    env:\n      K: v\n", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := PublishState(writePublishFile(t, c.in))
			if err != nil || got != c.want {
				t.Fatalf("PublishState(%q) = %v, %v; want %v, nil", c.in, got, err, c.want)
			}
		})
	}
}

func TestPublishStateRefusesMissingAndNotEnver(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		if _, err := PublishState(filepath.Join(t.TempDir(), "absent.yaml")); err == nil {
			t.Fatal("PublishState of a missing file must error")
		}
	})
	t.Run("not an enver config", func(t *testing.T) {
		_, err := PublishState(writePublishFile(t, "name: ci\non: [push]\n"))
		if err == nil || !strings.Contains(err.Error(), "not an enver config") {
			t.Fatalf("PublishState = %v, want an error naming not an enver config", err)
		}
	})
	t.Run("invalid mark", func(t *testing.T) {
		_, err := PublishState(writePublishFile(t, "publish: yes\nprofiles: {}\n"))
		if err == nil || !strings.Contains(err.Error(), "publish: want the boolean true") {
			t.Fatalf("PublishState = %v, want the bad-mark error", err)
		}
	})
}

func TestPublishCandidateSetsAndClearsMark(t *testing.T) {
	unmarked := writePublishFile(t, "profiles:\n  a:\n    env:\n      K: v\n")
	unmarkedBefore := readPublishFile(t, unmarked)
	out, err := PublishCandidate(unmarked, true)
	if err != nil {
		t.Fatalf("PublishCandidate(unmarked, true): %v", err)
	}
	if kind, _, err := InspectFile(out); err != nil || kind != FilePublish {
		t.Fatalf("unmarked candidate = %v, %v; want FilePublish", kind, err)
	}
	if got := readPublishFile(t, unmarked); got != unmarkedBefore {
		t.Fatalf("PublishCandidate rewrote the file on disk:\n%s", got)
	}

	marked := writePublishFile(t, "publish: true\nprofiles:\n  a:\n    env:\n      K: v\n")
	markedBefore := readPublishFile(t, marked)
	out, err = PublishCandidate(marked, false)
	if err != nil {
		t.Fatalf("PublishCandidate(marked, false): %v", err)
	}
	if kind, _, err := InspectFile(out); err != nil || kind != FileLocal {
		t.Fatalf("marked candidate = %v, %v; want FileLocal", kind, err)
	}
	if got := readPublishFile(t, marked); got != markedBefore {
		t.Fatalf("PublishCandidate rewrote the file on disk:\n%s", got)
	}
}

func TestPublishCandidatePreservesFileShape(t *testing.T) {
	const in = "# hand-authored\nprofiles:\n  a:\n    env:\n      K: v\ndefault: a\npublish: true\n"
	path := writePublishFile(t, in)
	before := readPublishFile(t, path)

	cleared, err := PublishCandidate(path, false)
	if err != nil {
		t.Fatalf("PublishCandidate(mark=false): %v", err)
	}
	for _, want := range []string{"# hand-authored", "profiles:", "default: a"} {
		if !strings.Contains(string(cleared), want) {
			t.Fatalf("cleared candidate lost %q:\n%s", want, cleared)
		}
	}
	if strings.Contains(string(cleared), "publish:") {
		t.Fatalf("cleared candidate kept the publish key:\n%s", cleared)
	}
	if kind, _, err := InspectFile(cleared); err != nil || kind != FileLocal {
		t.Fatalf("cleared candidate = %v, %v; want FileLocal", kind, err)
	}

	set, err := PublishCandidate(path, true)
	if err != nil {
		t.Fatalf("PublishCandidate(mark=true): %v", err)
	}
	for _, want := range []string{"# hand-authored", "profiles:", "default: a", "publish: true"} {
		if !strings.Contains(string(set), want) {
			t.Fatalf("marked candidate lost %q:\n%s", want, set)
		}
	}
	if got := strings.Replace(string(set), "publish: true\n", "", 1); got != string(cleared) {
		t.Fatalf("only the publish key may differ:\nmark=true minus publish:\n%s\nmark=false:\n%s", got, cleared)
	}
	if got := readPublishFile(t, path); got != before {
		t.Fatalf("PublishCandidate rewrote the file on disk:\n%s", got)
	}
}

func TestPublishCandidateRefusesMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "absent.yaml")
	if _, err := PublishCandidate(path, true); err == nil {
		t.Fatal("PublishCandidate of a missing file must error")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("a missing candidate source must not be created: stat error = %v", err)
	}
}

func TestPublishCandidateRefusesMergeKeyMark(t *testing.T) {
	const in = "shared: &s\n  publish: true\n<<: *s\n"
	path := writePublishFile(t, in)
	before := readPublishFile(t, path)
	for _, mark := range []bool{true, false} {
		if _, err := PublishCandidate(path, mark); err == nil || !strings.Contains(err.Error(), "merge key") {
			t.Fatalf("PublishCandidate(mark=%v) = %v, want an error naming the merge key", mark, err)
		}
	}
	if got := readPublishFile(t, path); got != before {
		t.Fatalf("PublishCandidate rewrote the file on disk:\n%s", got)
	}
}

func TestPublishCandidateRefusesMismatchedRender(t *testing.T) {
	// A spelled-out mark shadows the merge-supplied one, so the file classifies
	// as marked and the renderer accepts it. Clearing the spelled key leaves the
	// merge-supplied mark behind, and the rendered candidate is inspected again
	// precisely so that this impossible result is refused rather than written.
	const in = "shared: &s\n  publish: true\n<<: *s\npublish: true\nprofiles:\n  a:\n    env:\n      K: v\n"
	path := writePublishFile(t, in)
	before := readPublishFile(t, path)
	if _, err := PublishCandidate(path, false); err == nil || !strings.Contains(err.Error(), "merge key") {
		t.Fatalf("PublishCandidate(mark=false) = %v, want an error naming the merge key", err)
	}
	if got := readPublishFile(t, path); got != before {
		t.Fatalf("PublishCandidate rewrote the file on disk:\n%s", got)
	}
}

func TestPublishCandidateRefusesMultiDocumentFile(t *testing.T) {
	const in = "publish: true\nprofiles:\n  a:\n    env:\n      K: v\n---\n# second document\nprofiles:\n  b:\n    env:\n      K: w\n"
	path := writePublishFile(t, in)
	before := readPublishFile(t, path)
	for _, mark := range []bool{true, false} {
		_, err := PublishCandidate(path, mark)
		if err == nil || !strings.Contains(err.Error(), "more than one YAML document") {
			t.Fatalf("PublishCandidate(mark=%v) = %v, want an error naming the extra document", mark, err)
		}
	}
	if got := readPublishFile(t, path); got != before {
		t.Fatalf("PublishCandidate rewrote the file on disk:\n%s", got)
	}
}

func TestPublishCandidateRefusesAnchoredMark(t *testing.T) {
	for _, c := range []struct {
		name string
		in   string
		mark bool
	}{
		{
			name: "set on a marked value other keys alias",
			in:   "publish: &flag false\nalias: *flag\nprofiles:\n  a:\n    env:\n      K: v\n",
			mark: true,
		},
		{
			name: "clear a mark other keys alias",
			in:   "publish: &flag true\nalias: *flag\nprofiles:\n  a:\n    env:\n      K: v\n",
			mark: false,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := writePublishFile(t, c.in)
			before := readPublishFile(t, path)
			_, err := PublishCandidate(path, c.mark)
			if err == nil || !strings.Contains(err.Error(), "&flag") {
				t.Fatalf("PublishCandidate(mark=%v) = %v, want an error naming the anchor", c.mark, err)
			}
			if got := readPublishFile(t, path); got != before {
				t.Fatalf("PublishCandidate rewrote the file on disk:\n%s", got)
			}
		})
	}
}

func TestPublishCandidateDropsAnUnusedAnchor(t *testing.T) {
	set, err := PublishCandidate(writePublishFile(t, "publish: &flag false\nprofiles:\n  a:\n    env:\n      K: v\n"), true)
	if err != nil {
		t.Fatalf("PublishCandidate(mark=true) = %v, want the anchor dropped", err)
	}
	if strings.Contains(string(set), "&flag") {
		t.Fatalf("the set candidate kept the anchor:\n%s", set)
	}
	if kind, _, err := InspectFile(set); err != nil || kind != FilePublish {
		t.Fatalf("set candidate = %v, %v; want FilePublish", kind, err)
	}

	cleared, err := PublishCandidate(writePublishFile(t, "publish: &flag true\nprofiles:\n  a:\n    env:\n      K: v\n"), false)
	if err != nil {
		t.Fatalf("PublishCandidate(mark=false) = %v, want the anchored key removed", err)
	}
	if strings.Contains(string(cleared), "&flag") {
		t.Fatalf("the cleared candidate kept the anchor:\n%s", cleared)
	}
	if kind, _, err := InspectFile(cleared); err != nil || kind != FileLocal {
		t.Fatalf("cleared candidate = %v, %v; want FileLocal", kind, err)
	}
}
