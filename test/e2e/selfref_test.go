package e2e

import (
	"encoding/json"
	"os"
	"testing"
)

// showEnv returns the env of `show <profile> --format json`, so a value is
// compared exactly, with no shell in between to reinterpret it.
func showEnv(t *testing.T, s *sandbox, profile string) map[string]string {
	t.Helper()
	r := s.run("show", profile, "--format", "json")
	if r.ExitCode != 0 {
		t.Fatalf("show %s: exit %d, stderr: %s", profile, r.ExitCode, r.Stderr)
	}
	var doc struct {
		Env map[string]string `json:"env"`
	}
	if err := json.Unmarshal([]byte(r.Stdout), &doc); err != nil {
		t.Fatalf("show %s: %v\n%s", profile, err, r.Stdout)
	}
	return doc.Env
}

// TestSelfReferenceExtendsTheProcessPath: a value that names its own key
// starts from what the process already holds for that name, so a profile can
// put one directory in front of PATH without knowing the rest of it — and a
// program that only the process PATH holds still runs.
func TestSelfReferenceExtendsTheProcessPath(t *testing.T) {
	key, proc := pathEnvKey(), os.Getenv("PATH")
	doc := "profiles:\n  dev:\n    env:\n      " + key + ": '/x:$" + key + "'\n"

	s := newSandbox(t)
	s.writeGlobal(doc)
	if got := showEnv(t, s, "dev")[key]; got != "/x:"+proc {
		t.Fatalf("%s = %q, want %q", key, got, "/x:"+proc)
	}

	// PATH lists directories separated by : on unix and ; on Windows, so the
	// profile joins with the list separator to keep each directory an entry
	// of its own.
	s = newSandbox(t)
	dir := toolDir(t)
	s.setEnv(key, dir+string(os.PathListSeparator)+proc)
	s.writeGlobal("profiles:\n  dev:\n    env:\n      " + key + ": '/x" + string(os.PathListSeparator) + "$" + key + "'\n")
	if r := s.run("x", "dev", "--", "enver-tool", "--help"); r.ExitCode != 0 {
		t.Fatalf("a program on the process PATH must still run: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
}
