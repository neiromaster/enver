package e2e

import (
	"os"
	"runtime"
	"strings"
	"testing"
)

// TestKeygenRandomReportsTheKeyFile pins the output and the file of a random
// keygen on a machine without a keychain: the summary names the path and the
// mode, the next line is the word to keep, and the file is 0600.
func TestKeygenRandomReportsTheKeyFile(t *testing.T) {
	s := newSandbox(t)
	r := s.run("keygen", "--random")
	if r.ExitCode != 0 {
		t.Fatalf("keygen --random: exit %d, stderr: %q", r.ExitCode, r.Stderr)
	}
	want := "✓ key stored at " + s.keyPath() + " (mode 0600)\n" +
		"Keep this file private. Commit encrypted configs, never the key.\n"
	if r.Stdout != want {
		t.Fatalf("stdout = %q, want %q", r.Stdout, want)
	}
	if r.Stderr != "" {
		t.Fatalf("stderr = %q, want empty", r.Stderr)
	}
	info, err := os.Stat(s.keyPath())
	if err != nil {
		t.Fatalf("key file: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("key file mode = %04o, want 0600", info.Mode().Perm())
	}
}

// TestKeygenRefusesExistingKeyWithoutForce pins the guard: a second random
// keygen over an existing key fails and names the file and the flag that
// overwrites it.
func TestKeygenRefusesExistingKeyWithoutForce(t *testing.T) {
	s := newSandbox(t)
	requireKeygen(t, s)
	r := s.run("keygen", "--random")
	want := "enver: key already exists at " + s.keyPath() + " (use --force to overwrite)\n"
	if r.ExitCode != 1 || r.Stderr != want {
		t.Fatalf("second keygen: exit %d, stderr %q, want exit 1 and %q", r.ExitCode, r.Stderr, want)
	}
}

// TestKeygenNonInteractiveNamesRandom pins the refusal outside a terminal:
// exit 2, the message names --random, and nothing is written.
func TestKeygenNonInteractiveNamesRandom(t *testing.T) {
	s := newSandbox(t)
	r := s.run("keygen")
	if r.ExitCode != 2 || r.Stderr != "enver: keygen is interactive; use --random\n" {
		t.Fatalf("keygen outside a terminal: exit %d, stderr %q", r.ExitCode, r.Stderr)
	}
	if _, err := os.Stat(s.keyPath()); !os.IsNotExist(err) {
		t.Fatalf("a refused keygen must not write a key: stat err = %v", err)
	}
	if strings.Contains(r.Stdout, "key stored") {
		t.Fatalf("a refused keygen must not print the summary: %q", r.Stdout)
	}
}
