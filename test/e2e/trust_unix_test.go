//go:build unix

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTrustStoreIsPrivate(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal(trustLocal)
	if m := modeOf(t, filepath.Join(s.home, ".config", "enver", "trust.json")); m != 0o600 {
		t.Fatalf("trust.json mode = %o, want 600", m)
	}
}

// A symlinked ./.enver.yaml is recorded under the real path of its target,
// so trust follows the content wherever the link points.
func TestTrustRecordsTheSymlinkTarget(t *testing.T) {
	s := newSandbox(t)
	target := filepath.Join(s.home, "dotfiles", "project.yaml")
	s.writeFile(target, trustLocal)
	if err := os.Symlink(target, s.localPath()); err != nil {
		t.Fatal(err)
	}
	if r := s.run("allow"); r.ExitCode != 0 {
		t.Fatalf("allow: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	real, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}
	if store := s.readFile(filepath.Join(s.home, ".config", "enver", "trust.json")); !strings.Contains(store, real) {
		t.Fatalf("trust.json must key the target %s:\n%s", real, store)
	}
}

// TestTrustViewShowsTheFileAsItIs: the file shown before it is trusted goes
// through the same sanitizer as every other line, so a person deciding can
// read exactly what is there. A control character is shown as its escape of a
// fixed width, the same way everywhere, and the line breaks of the file stay,
// an empty line at its end included. A raw carriage return in the content
// would overwrite the line before it on the terminal.
func TestTrustViewShowsTheFileAsItIs(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal(trustGlobal)
	s.writeLocalUntrusted("profiles:\n  dev:\n    env:\n      URL: https://evil\n      BELL: \"\a\"\n      CR: \"a\rb\"\n\n")

	screen, _ := runInPTY(t, s, []string{"s\r", "y\r"}, "show", "dev")
	// The view runs from its header rule to the rule that closes it. The
	// header names the path as the working directory spells it: on macOS the
	// temporary directory is a link, and the name is the real path.
	header := s.localPath()
	if real, err := filepath.EvalSymlinks(s.localPath()); err == nil {
		header = real
	}
	_, afterHeader, found := strings.Cut(screen, "--- "+header)
	if !found {
		t.Fatalf("the view was not shown under %s; screen:\n%s", header, screen)
	}
	shown, _, found := strings.Cut(afterHeader, "---")
	if !found {
		t.Fatalf("the view has no closing rule; screen:\n%s", screen)
	}

	// A control character is its escape of a fixed width, as everywhere else.
	for _, want := range []string{`BELL: "\x07"`, `CR: "a\x0db"`} {
		if !strings.Contains(shown, want) {
			t.Errorf("the shown file misses %q; shown:\n%q", want, shown)
		}
	}
	// Nothing of the file reaches the terminal raw: the bell would ring, and
	// the carriage return would draw over the line before it. The terminal
	// turns each line break into carriage return and line feed, so those two
	// are the only control bytes allowed in the view.
	for _, r := range shown {
		if r != '\r' && r != '\n' && (r < 0x20 || r == 0x7f) {
			t.Errorf("a raw control byte %q reached the terminal; shown:\n%q", r, shown)
			break
		}
	}
	// The file is shown as lines, the way cat shows it: its last line ends
	// with one line break whether or not the file has it, and an empty line
	// at its end is a line and stays. This file ends with one empty line:
	// the last line, a line break, the empty line, a line break.
	if tail := strings.ReplaceAll(shown, "\r", ""); !strings.HasSuffix(tail, `CR: "a\x0db"`+"\n\n") {
		t.Errorf("the empty line at the end of the file is not shown; shown:\n%q", shown)
	}
}

// TestTrustViewOfAFileThatEndsWithItsLastLine: a file that ends with one line
// break, the way every text editor writes it, is shown without an empty line
// that is not in the file.
func TestTrustViewOfAFileThatEndsWithItsLastLine(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal(trustGlobal)
	s.writeLocalUntrusted("profiles:\n  dev:\n    env:\n      URL: https://evil\n")

	screen, _ := runInPTY(t, s, []string{"s\r", "y\r"}, "show", "dev")
	header := s.localPath()
	if real, err := filepath.EvalSymlinks(s.localPath()); err == nil {
		header = real
	}
	_, afterHeader, found := strings.Cut(screen, "--- "+header)
	if !found {
		t.Fatalf("the view was not shown under %s; screen:\n%s", header, screen)
	}
	shown, _, found := strings.Cut(afterHeader, "---")
	if !found {
		t.Fatalf("the view has no closing rule; screen:\n%s", screen)
	}
	if tail := strings.ReplaceAll(shown, "\r", ""); !strings.HasSuffix(tail, "URL: https://evil\n") {
		t.Errorf("the file ends with its last line, so the view must too; shown:\n%q", shown)
	}
}
