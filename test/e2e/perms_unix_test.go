//go:build unix

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func modeOf(t *testing.T, path string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

// TestNewConfigFilesArePrivate pins the creation modes: a config file enver
// creates may hold plaintext secrets, so it is 0600, and the config
// directory it creates is 0700.
func TestNewConfigFilesArePrivate(t *testing.T) {
	s := newSandbox(t)
	s.writeFile(filepath.Join(s.project, "in.env"), "A=1\n")
	if r := s.run("import", "in.env", "p", "-g"); r.ExitCode != 0 {
		t.Fatalf("import -g: %s", r.Stderr)
	}
	if got := modeOf(t, s.configPath()); got != 0o600 {
		t.Errorf("new global config mode = %v, want 0600", got)
	}
	if got := modeOf(t, filepath.Dir(s.configPath())); got != 0o700 {
		t.Errorf("new config dir mode = %v, want 0700", got)
	}
	if r := s.run("import", "--local", "in.env", "q"); r.ExitCode != 0 {
		t.Fatalf("import: %s", r.Stderr)
	}
	if got := modeOf(t, s.localPath()); got != 0o600 {
		t.Errorf("new local config mode = %v, want 0600", got)
	}
}

// TestWriteKeepsConfigMode pins that rewriting an existing config keeps the
// mode its owner chose.
func TestWriteKeepsConfigMode(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      A: \"1\"\n")
	if err := os.Chmod(s.localPath(), 0o644); err != nil { //nolint:gosec // a mode the owner chose, to be kept
		t.Fatal(err)
	}
	s.writeFile(filepath.Join(s.project, "in.env"), "B=2\n")
	if r := s.run("import", "in.env", "p"); r.ExitCode != 0 {
		t.Fatalf("import: %s", r.Stderr)
	}
	if got := modeOf(t, s.localPath()); got != 0o644 {
		t.Errorf("mode after rewrite = %v, want the existing 0644", got)
	}
}

// TestValidateWarnsAboutReadablePlaintextSecrets pins the warning for a
// config others can read while it holds marked values in plaintext, both in
// the merged check and for a named file, and its absence once the file is
// private.
func TestValidateWarnsAboutReadablePlaintextSecrets(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal("profiles:\n  p:\n    env:\n      ~TOKEN: plain\n")
	if err := os.Chmod(s.configPath(), 0o644); err != nil { //nolint:gosec // the case under test is a file others can read
		t.Fatal(err)
	}
	r := s.run("validate")
	want := "is readable by other users (mode 0644) and holds plaintext secrets"
	if r.ExitCode != 0 || !strings.Contains(r.Stdout, "global: warning: "+s.configPath()+" "+want) {
		t.Fatalf("validate must warn about the readable global file, exit %d:\n%s%s", r.ExitCode, r.Stdout, r.Stderr)
	}
	if r := s.run("validate", s.configPath()); !strings.Contains(r.Stdout, want) {
		t.Fatalf("validate <file> must warn too:\n%s%s", r.Stdout, r.Stderr)
	}

	if err := os.Chmod(s.configPath(), 0o600); err != nil {
		t.Fatal(err)
	}
	if r := s.run("validate"); strings.Contains(r.Stdout, "readable by other users") {
		t.Fatalf("a private file must not be reported:\n%s", r.Stdout)
	}
}
