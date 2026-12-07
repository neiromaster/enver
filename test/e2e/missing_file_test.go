package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestReadCommandsRefuseMissingFile pins that a command reading --file (or a
// named file) fails plainly when the file does not exist, instead of treating
// it as an empty config: "no profiles defined yet", or seal writing an empty
// sealed file.
func TestReadCommandsRefuseMissingFile(t *testing.T) {
	for _, args := range [][]string{
		{"show", "--file", "missing.yaml", "p"},
		{"x", "--file", "missing.yaml", "p", "--", "true"},
		{"export", "--file", "missing.yaml", "p"},
		{"dotenv", "--file", "missing.yaml", "p"},
		{"list", "--file", "missing.yaml"},
		{"seal", "--file", "missing.yaml", "-o", "out.yaml"},
		{"publish", "--file", "missing.yaml"},
	} {
		s := newSandbox(t)
		r := s.run(args...)
		if r.ExitCode != 3 || !strings.Contains(r.Stdout+r.Stderr, "config file missing.yaml does not exist") {
			t.Errorf("enver %v: exit %d, want the missing-file error; stdout %q stderr %q", args, r.ExitCode, r.Stdout, r.Stderr)
		}
		if _, err := os.Stat(filepath.Join(s.project, "out.yaml")); err == nil {
			t.Errorf("enver %v wrote output for a missing file", args)
		}
	}
}

// A --file that is not there is a configuration problem, so each of these
// commands leaves with the configuration code.

// TestValidateReportsMissingFile pins the validate form of the same error:
// the line is labeled with the path, so the message does not repeat it.
func TestValidateReportsMissingFile(t *testing.T) {
	s := newSandbox(t)
	r := s.run("validate", "missing.yaml")
	if r.ExitCode != 3 || !strings.Contains(r.Stdout, "missing.yaml: error: config file does not exist") {
		t.Fatalf("exit %d, stdout %q, stderr %q", r.ExitCode, r.Stdout, r.Stderr)
	}
}

// TestPublishCreatesOrSkipsMissingFile pins the publish writers on a file
// that does not exist yet: --set creates a marked, empty config, --clear has
// nothing to clear.
func TestPublishCreatesOrSkipsMissingFile(t *testing.T) {
	s := newSandbox(t)
	r := s.run("publish", "--file", "new.yaml", "--set")
	if r.ExitCode != 0 {
		t.Fatalf("publish --set on a new file: exit %d, %s%s", r.ExitCode, r.Stdout, r.Stderr)
	}
	if got := s.readFile(filepath.Join(s.project, "new.yaml")); got != "publish: true\nprofiles: {}\n" {
		t.Fatalf("new file = %q", got)
	}
	r = s.run("publish", "--file", "gone.yaml", "--clear")
	if r.ExitCode != 0 || !strings.Contains(r.Stdout, "nothing to clear") {
		t.Fatalf("publish --clear on a missing file: exit %d, %s%s", r.ExitCode, r.Stdout, r.Stderr)
	}
	if _, err := os.Stat(filepath.Join(s.project, "gone.yaml")); err == nil {
		t.Fatal("--clear created the file")
	}
}

// TestWritersOnMissingFileAndDir runs every non-interactive writer against a
// --file whose file and directory do not exist. Each either creates the file
// or reports a missing profile — never a filesystem error.
func TestWritersOnMissingFileAndDir(t *testing.T) {
	cases := []struct {
		args    []string
		creates bool
		errText string
	}{
		{[]string{"default", "p"}, false, `profile "p" not found`},
		{[]string{"import", "in.env", "p"}, true, ""},
		{[]string{"remove", "p", "-y"}, false, `profile "p" not found`},
		{[]string{"rename", "a", "b"}, false, `profile "a" not found`},
		{[]string{"duplicate", "a", "b"}, false, `profile "a" not found`},
	}
	for _, c := range cases {
		s := newSandbox(t)
		s.writeFile(filepath.Join(s.project, "in.env"), "A=1\n")
		file := filepath.Join("sub", "dir", "team.yaml")
		args := append([]string{c.args[0], "--file", file}, c.args[1:]...)
		r := s.run(args...)
		out := r.Stdout + r.Stderr
		if strings.Contains(out, "no such file") || strings.Contains(out, "parent directory") || strings.Contains(out, "cannot find") {
			t.Errorf("enver %v: filesystem error: %s", args, out)
		}
		_, statErr := os.Stat(filepath.Join(s.project, file))
		if c.creates && (r.ExitCode != 0 || statErr != nil) {
			t.Errorf("enver %v: exit %d, file created = %v; %s", args, r.ExitCode, statErr == nil, out)
		}
		if !c.creates && (r.ExitCode == 0 || !strings.Contains(out, c.errText)) {
			t.Errorf("enver %v: exit %d, want %q; %s", args, r.ExitCode, c.errText, out)
		}
	}
}
