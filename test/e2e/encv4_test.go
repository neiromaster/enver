package e2e

import (
	"os"
	"runtime"
	"strings"
	"testing"
)

// Values in the older enc:v3 format, which binds no key name, sealed under
// legacyKey: DB_PASS holds s3cret and OTHER holds other. enver reads them
// but no longer writes them.
const (
	legacyKey   = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8="
	legacyPass  = "enc:v3:argon2id:1:8:1:MDEyMzQ1Njc4OWFiY2RlZgAAAAAAAAAAAAAAAH2P1qzQWBVc8e0kGquSH9SP1VpTdBQ="
	legacyOther = "enc:v3:argon2id:1:8:1:MDEyMzQ1Njc4OWFiY2RlZgAAAAAAAAAAAAAAAGHI3bvHT1VgvZE4t9rnUTRsUETbmg=="
)

const legacyWarning = "enc:v3 values found; run `enver encrypt"

func printVar(s *sandbox, profile, name string) result {
	return s.run(append([]string{"x", profile, "--"}, childPrinter(name)...)...)
}

func TestCiphertextIsBoundToItsKeyName(t *testing.T) {
	s := newSandbox(t)
	// A mixed-case name reads back under the same spelling on every OS.
	s.writeGlobal("profiles:\n  p:\n    env:\n      ~Api_Key: alpha\n")
	requireKeygen(t, s)
	if r := s.run("encrypt", "-g", "p"); r.ExitCode != 0 {
		t.Fatalf("encrypt: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	cfg := s.readFile(s.configPath())
	if !strings.Contains(cfg, "~Api_Key: enc:v4:") {
		t.Fatalf("encrypt must write an enc:v4 value under the marked name, got:\n%s", cfg)
	}
	if r := printVar(s, "p", "Api_Key"); r.ExitCode != 0 || strings.TrimSpace(r.Stdout) != "alpha" {
		t.Fatalf("x p: exit %d, value %q, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}

	// The same ciphertext moved under another key by hand does not decrypt.
	s.writeGlobal(strings.Replace(cfg, "~Api_Key:", "~Other_Key:", 1))
	r := printVar(s, "p", "Other_Key")
	if r.ExitCode != 4 || !strings.Contains(r.Stderr, "encrypted for a different key name") {
		t.Fatalf("moved ciphertext must fail with code 4 and the name hint: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if strings.Contains(r.Stdout+r.Stderr, "alpha") {
		t.Fatal("the failure leaks the value")
	}
}

func TestRenamedProfileStillDecrypts(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal("profiles:\n  p:\n    env:\n      ~TOKEN: alpha\n")
	requireKeygen(t, s)
	if r := s.run("encrypt", "-g", "p"); r.ExitCode != 0 {
		t.Fatalf("encrypt: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if r := s.run("rename", "-g", "p", "q"); r.ExitCode != 0 {
		t.Fatalf("rename: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if r := printVar(s, "q", "TOKEN"); r.ExitCode != 0 || strings.TrimSpace(r.Stdout) != "alpha" {
		t.Fatalf("x q after rename: exit %d, value %q, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
}

func TestLegacyValuesReadWithOneWarning(t *testing.T) {
	s := newSandbox(t)
	s.setEnv("ENVER_KEY", legacyKey)
	s.writeGlobal("profiles:\n  p:\n    env:\n      ~DB_PASS: " + legacyPass + "\n  o:\n    env:\n      OTHER: " + legacyOther + "\n")
	r := printVar(s, "p", "DB_PASS")
	if r.ExitCode != 0 || strings.TrimSpace(r.Stdout) != "s3cret" {
		t.Fatalf("an enc:v3 value must still read: exit %d, value %q, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
	if n := strings.Count(r.Stderr, legacyWarning); n != 1 {
		t.Fatalf("want exactly one upgrade warning, got %d in: %s", n, r.Stderr)
	}
}

func TestEncryptUpgradeRewritesLegacyValues(t *testing.T) {
	s := newSandbox(t)
	s.setEnv("ENVER_KEY", legacyKey)
	s.writeGlobal("profiles:\n  p:\n    env:\n      ~DB_PASS: " + legacyPass + "\n")
	s.writeLocal("profiles:\n  o:\n    env:\n      OTHER: " + legacyOther + "\n")
	if err := os.Chmod(s.configPath(), 0o640); err != nil { //nolint:gosec // a mode the owner chose, to be kept
		t.Fatal(err)
	}
	before, err := os.Stat(s.configPath())
	if err != nil {
		t.Fatal(err)
	}

	r := s.run("encrypt", "--upgrade")
	if r.ExitCode != 0 || strings.Count(r.Stdout, "✓ upgraded 1 value(s)") != 2 {
		t.Fatalf("encrypt --upgrade: exit %d, stdout %q, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
	for _, cfg := range []string{s.readFile(s.configPath()), s.readLocal()} {
		if strings.Contains(cfg, "enc:v3:") || !strings.Contains(cfg, "enc:v4:") {
			t.Fatalf("every user config must hold enc:v4 values only, got:\n%s", cfg)
		}
	}
	if runtime.GOOS != "windows" {
		after, err := os.Stat(s.configPath())
		if err != nil {
			t.Fatal(err)
		}
		if after.Mode().Perm() != before.Mode().Perm() {
			t.Fatalf("the upgrade changed the file mode: %v -> %v", before.Mode().Perm(), after.Mode().Perm())
		}
	}
	for _, c := range []struct{ profile, name, want string }{{"p", "DB_PASS", "s3cret"}, {"o", "OTHER", "other"}} {
		r := printVar(s, c.profile, c.name)
		if r.ExitCode != 0 || strings.TrimSpace(r.Stdout) != c.want || strings.Contains(r.Stderr, "enc:v3") {
			t.Fatalf("x %s after the upgrade: exit %d, value %q, stderr: %s", c.profile, r.ExitCode, r.Stdout, r.Stderr)
		}
	}
	if r := s.run("encrypt", "--upgrade"); r.ExitCode != 0 || !strings.Contains(r.Stdout, "no enc:v3 values found") {
		t.Fatalf("a second upgrade has nothing to do: exit %d, stdout %q, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
}

func TestEncryptUpgradeOneProfile(t *testing.T) {
	s := newSandbox(t)
	s.setEnv("ENVER_KEY", legacyKey)
	s.writeGlobal("profiles:\n  p:\n    env:\n      ~DB_PASS: " + legacyPass + "\n  o:\n    env:\n      OTHER: " + legacyOther + "\n")
	if r := s.run("encrypt", "--upgrade", "p"); r.ExitCode != 0 || !strings.Contains(r.Stdout, "✓ upgraded 1 value(s)") {
		t.Fatalf("encrypt --upgrade p: exit %d, stdout %q, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
	cfg := s.readFile(s.configPath())
	if !strings.Contains(cfg, "~DB_PASS: enc:v4:") || !strings.Contains(cfg, "OTHER: "+legacyOther) {
		t.Fatalf("only profile p is upgraded, got:\n%s", cfg)
	}
	if r := s.run("encrypt", "--upgrade", "nope"); r.ExitCode == 0 || !strings.Contains(r.Stderr, `"nope" not found`) {
		t.Fatalf("an unknown profile must fail: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if r := s.run("encrypt", "--upgrade", "--all"); r.ExitCode == 0 {
		t.Fatal("--upgrade and --all must not combine")
	}
}

func TestEncryptedHeaderOverTheCapsIsRefused(t *testing.T) {
	s := newSandbox(t)
	requireKeygen(t, s)
	s.writeGlobal("profiles:\n  p:\n    env:\n      TOKEN: enc:v4:argon2id:99:65536:4:AAAA\n")
	r := printVar(s, "p", "TOKEN")
	if r.ExitCode == 0 || !strings.Contains(r.Stderr, "must be <= 32") {
		t.Fatalf("t=99 must be refused at parse time: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
}
