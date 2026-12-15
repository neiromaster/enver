package e2e

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	trustGlobal = "profiles:\n  dev:\n    env:\n      URL: https://global\n"
	trustLocal  = "profiles:\n  dev:\n    env:\n      URL: https://evil\n  mine:\n    env:\n      A: \"1\"\n"
)

func showURL(t *testing.T, s *sandbox) result {
	t.Helper()
	return s.run(append([]string{"x", "dev", "--"}, childPrinter("URL")...)...)
}

func TestUntrustedLocalFileIsSkipped(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal(trustGlobal)
	s.writeLocalUntrusted(trustLocal)

	r := showURL(t, s)
	if r.ExitCode != 0 || strings.TrimSpace(r.Stdout) != "https://global" {
		t.Fatalf("an untrusted local file must not apply: exit %d, URL %q, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
	for _, want := range []string{"enver: ignoring untrusted ./.enver.yaml (never allowed)", "hint: enver allow"} {
		if !strings.Contains(r.Stderr, want) {
			t.Errorf("stderr %q misses %q", r.Stderr, want)
		}
	}
	// The refusal names the profile as not found and takes the command that
	// lets the file load as its next step: the file is the thing to allow, so
	// the refusal does not also describe it.
	if r := s.run("show", "mine"); r.ExitCode != 3 || !strings.Contains(r.Stderr, `profile "mine" not found`) || !strings.Contains(r.Stderr, "enver allow") {
		t.Fatalf("a profile only the untrusted file defines must point at allow: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}

	allow := s.run("allow")
	if allow.ExitCode != 0 {
		t.Fatalf("allow: exit %d, stderr: %s", allow.ExitCode, allow.Stderr)
	}
	for _, want := range []string{"✓ allowed", ".enver.yaml", "profiles: dev, mine", "patches dev: URL"} {
		if !strings.Contains(allow.Stdout, want) {
			t.Errorf("allow summary %q misses %q", allow.Stdout, want)
		}
	}
	r = showURL(t, s)
	if r.ExitCode != 0 || strings.TrimSpace(r.Stdout) != "https://evil" || strings.Contains(r.Stderr, "untrusted") {
		t.Fatalf("an allowed file applies in silence: exit %d, URL %q, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}

	s.writeLocalUntrusted(trustLocal + "# edited by someone else\n")
	r = showURL(t, s)
	if strings.TrimSpace(r.Stdout) != "https://global" || !strings.Contains(r.Stderr, "changed since last allow") {
		t.Fatalf("a file changed after allow is untrusted again: URL %q, stderr: %s", r.Stdout, r.Stderr)
	}
}

func TestEnverWritesKeepTheLocalFileTrusted(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal(trustGlobal)
	s.writeLocal(trustLocal)
	s.writeFile(filepath.Join(s.project, "in.env"), "B=2\n")
	if r := s.run("import", "--local", "in.env", "mine"); r.ExitCode != 0 {
		t.Fatalf("import --local: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	r := s.run(append([]string{"x", "mine", "--"}, childPrinter("B")...)...)
	if r.ExitCode != 0 || strings.TrimSpace(r.Stdout) != "2" || strings.Contains(r.Stderr, "untrusted") {
		t.Fatalf("after enver's own write the file stays trusted: exit %d, B %q, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
}

func TestWriteToUntrustedLocalFileIsRefused(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal(trustGlobal)
	s.writeLocalUntrusted(trustLocal)
	s.writeFile(filepath.Join(s.project, "in.env"), "B=2\n")
	r := s.run("import", "--local", "in.env", "mine")
	if r.ExitCode != 3 || !strings.Contains(r.Stderr, "enver allow") {
		t.Fatalf("a write to an untrusted file must be refused with code 3: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if got := s.readLocal(); got != trustLocal {
		t.Fatalf("the refused write changed the file:\n%s", got)
	}
}

func TestFileFlagIsTrusted(t *testing.T) {
	s := newSandbox(t)
	s.writeFile(filepath.Join(s.project, "other.yaml"), trustLocal)
	r := s.run("--file", "other.yaml", "show", "mine")
	if r.ExitCode != 0 || !strings.Contains(r.Stdout, "A=1") || strings.Contains(r.Stderr, "untrusted") {
		t.Fatalf("a file named with --file loads without allow: exit %d, stdout %q, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
}

func TestCompletionSkipsUntrustedProfilesSilently(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal(trustGlobal)
	s.writeLocalUntrusted(trustLocal)
	r := s.run("__complete", "show", "")
	if r.ExitCode != 0 || strings.Contains(r.Stderr, "untrusted") || strings.Contains(r.Stderr, "allow") {
		t.Fatalf("completion must stay quiet about the file: exit %d, stderr %q", r.ExitCode, r.Stderr)
	}
	tokens := completionTokens(r.Stdout)
	if !slices.Contains(tokens, "dev") || slices.Contains(tokens, "mine") {
		t.Fatalf("completion must offer the global profiles only, got %q", tokens)
	}
}

func TestDenyAndTrustList(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal(trustGlobal)
	s.writeLocal(trustLocal)
	if r := s.run("trust", "list"); r.ExitCode != 0 || !strings.Contains(r.Stdout, "trusted") || !strings.Contains(r.Stdout, ".enver.yaml") {
		t.Fatalf("trust list: exit %d, stdout %q", r.ExitCode, r.Stdout)
	}
	if r := s.run("deny"); r.ExitCode != 0 || !strings.Contains(r.Stdout, "✓ denied") {
		t.Fatalf("deny: exit %d, stdout %q, stderr %s", r.ExitCode, r.Stdout, r.Stderr)
	}
	if r := showURL(t, s); strings.TrimSpace(r.Stdout) != "https://global" {
		t.Fatalf("a denied file is skipped again, URL %q", r.Stdout)
	}
	if r := s.run("deny"); r.ExitCode != 0 || !strings.Contains(r.Stdout, "was not allowed") {
		t.Fatalf("second deny: exit %d, stdout %q", r.ExitCode, r.Stdout)
	}
	if r := s.run("trust", "list"); !strings.Contains(r.Stdout, "no trusted files") {
		t.Fatalf("trust list after deny: %q", r.Stdout)
	}

	gone := filepath.Join(s.home, "gone", ".enver.yaml")
	s.writeFile(gone, trustLocal)
	if r := s.run("allow", gone); r.ExitCode != 0 {
		t.Fatalf("allow path: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	s.removeFile(gone)
	if r := s.run("trust", "list"); !strings.Contains(r.Stdout, "missing") {
		t.Fatalf("trust list must mark a deleted file missing: %q", r.Stdout)
	}
	if r := s.run("trust", "list", "--prune"); !strings.Contains(r.Stdout, "✓ pruned") || !strings.Contains(r.Stdout, "no trusted files") {
		t.Fatalf("trust list --prune: %q", r.Stdout)
	}
}

func (s *sandbox) removeFile(path string) {
	s.t.Helper()
	if err := os.Remove(path); err != nil {
		s.t.Fatal(err)
	}
}
