package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/render"
)

// TestPublishInitCreatesPublishableFile pins `enver publish init`: in an empty
// directory it writes enver.yaml with the publish mark and an example profile
// carrying a description and a required secret, prints a README snippet with
// a badge and the install command, and the generated file passes the strict
// check an author runs on it.
func TestPublishInitCreatesPublishableFile(t *testing.T) {
	s := newSandbox(t)
	s.dropEnv("EXAMPLE_API_KEY")
	r := s.run("publish", "init")
	if r.ExitCode != 0 {
		t.Fatalf("publish init: exit %d\nstdout: %s\nstderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
	got := s.readFile(filepath.Join(s.project, "enver.yaml"))
	for _, want := range []string{"publish: true", "description:", "requires:", "~EXAMPLE_API_KEY"} {
		if !strings.Contains(got, want) {
			t.Fatalf("enver.yaml lacks %q:\n%s", want, got)
		}
	}
	for _, want := range []string{
		"✓ created enver.yaml",
		"https://img.shields.io/badge/enver-",
		"https://github.com/neiromaster/enver",
		"scripts/install.sh",
		"enver remote add github:",
		"enver validate --strict enver.yaml",
		"enver remote add " + render.Word("file:./enver.yaml") + " --as test",
	} {
		if !strings.Contains(r.Stdout, want) {
			t.Fatalf("stdout lacks %q:\n%s", want, r.Stdout)
		}
	}
	v := s.run("validate", "--strict", "--file", "enver.yaml")
	if v.ExitCode != 0 || !strings.Contains(v.Stdout, "enver.yaml: ✓ valid for publication") {
		t.Fatalf("validate --strict: exit %d\nstdout: %s\nstderr: %s", v.ExitCode, v.Stdout, v.Stderr)
	}
}

// TestPublishInitRefusesToOverwrite pins the refusal: a second run leaves the
// existing file as it is and exits 1 with a message naming the file.
func TestPublishInitRefusesToOverwrite(t *testing.T) {
	s := newSandbox(t)
	path := filepath.Join(s.project, "enver.yaml")
	const existing = "profiles:\n  mine:\n    env:\n      K: v\n"
	s.writeFile(path, existing)
	r := s.run("publish", "init")
	if r.ExitCode != 1 {
		t.Fatalf("publish init over an existing file: exit %d, want 1\nstdout: %s\nstderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
	if !strings.Contains(r.Stderr, "enver.yaml already exists; not overwriting it") {
		t.Fatalf("stderr lacks the refusal: %q", r.Stderr)
	}
	if got := s.readFile(path); got != existing {
		t.Fatalf("the existing file was changed:\n%s", got)
	}
}

// TestPublishInitWithFileFlag pins the named target: --file creates the file
// it names instead of enver.yaml, and the refusal on a second run names it.
func TestPublishInitWithFileFlag(t *testing.T) {
	s := newSandbox(t)
	r := s.run("publish", "init", "--file", "team.yaml")
	if r.ExitCode != 0 {
		t.Fatalf("publish init --file: exit %d\nstderr: %s", r.ExitCode, r.Stderr)
	}
	if _, err := os.Stat(filepath.Join(s.project, "enver.yaml")); !os.IsNotExist(err) {
		t.Fatalf("enver.yaml exists though --file named team.yaml")
	}
	if got := s.readFile(filepath.Join(s.project, "team.yaml")); !strings.Contains(got, "publish: true") {
		t.Fatalf("team.yaml lacks the publish mark:\n%s", got)
	}
	if v := s.run("validate", "--strict", "--file", "team.yaml"); v.ExitCode != 0 {
		t.Fatalf("validate --strict --file team.yaml: exit %d\nstdout: %s\nstderr: %s", v.ExitCode, v.Stdout, v.Stderr)
	}
	again := s.run("publish", "init", "--file", "team.yaml")
	if again.ExitCode != 1 || !strings.Contains(again.Stderr, "team.yaml already exists; not overwriting it") {
		t.Fatalf("second run: exit %d, stderr %q", again.ExitCode, again.Stderr)
	}
}

// TestPublishInitFileIsConsumableAsRemote pins that the generated file is a
// working remote as it stands: adding it through the local file: source shows
// its example profile and the variable it requires.
func TestPublishInitFileIsConsumableAsRemote(t *testing.T) {
	s := newSandbox(t)
	s.dropEnv("EXAMPLE_API_KEY")
	if r := s.run("publish", "init"); r.ExitCode != 0 {
		t.Fatalf("publish init: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	r := s.run("remote", "add", "file:./enver.yaml", "--as", "test")
	if r.ExitCode != 0 {
		t.Fatalf("remote add: exit %d\nstdout: %s\nstderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
	for _, want := range []string{
		"profiles: test/example",
		"needs from you: EXAMPLE_API_KEY (test/example)",
	} {
		if !strings.Contains(r.Stdout, want) {
			t.Fatalf("stdout lacks %q:\n%s", want, r.Stdout)
		}
	}
}
