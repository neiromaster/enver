package e2e

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestPublishRoundTrip pins the whole command through the binary: an unmarked
// file reads as false, --set marks it, show reads true, --clear removes the
// mark, and the file's own content survives every write.
func TestPublishRoundTrip(t *testing.T) {
	s := newSandbox(t)
	path := filepath.Join(s.project, "team.yaml")
	s.writeFile(path, "profiles:\n  base:\n    env:\n      K: v\n")

	if r := s.run("publish", "--file", "team.yaml"); r.ExitCode != 0 || !strings.Contains(r.Stdout, "publish: false") {
		t.Fatalf("show before set: exit %d, stdout %q, stderr %q", r.ExitCode, r.Stdout, r.Stderr)
	}

	if r := s.run("publish", "--file", "team.yaml", "--set"); r.ExitCode != 0 {
		t.Fatalf("set: exit %d, stdout %q, stderr %q", r.ExitCode, r.Stdout, r.Stderr)
	}
	marked := s.readFile(path)
	if !strings.Contains(marked, "publish: true") {
		t.Fatalf("the file is not marked after --set:\n%s", marked)
	}
	if r := s.run("publish", "--file", "team.yaml"); r.ExitCode != 0 || !strings.Contains(r.Stdout, "publish: true") {
		t.Fatalf("show after set: exit %d, stdout %q, stderr %q", r.ExitCode, r.Stdout, r.Stderr)
	}

	if r := s.run("publish", "--file", "team.yaml", "--clear"); r.ExitCode != 0 {
		t.Fatalf("clear: exit %d, stdout %q, stderr %q", r.ExitCode, r.Stdout, r.Stderr)
	}
	final := s.readFile(path)
	if strings.Contains(final, "publish:") {
		t.Fatalf("the mark survived --clear:\n%s", final)
	}
	for _, want := range []string{"profiles:", "K: v"} {
		if !strings.Contains(final, want) {
			t.Fatalf("the file lost %q:\n%s", want, final)
		}
	}
}
