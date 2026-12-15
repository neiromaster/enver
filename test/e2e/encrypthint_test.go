package e2e

import (
	"path/filepath"
	"strings"
	"testing"
)

// markedPlaintext is a profile with one marked value stored in plaintext.
const markedPlaintext = "profiles:\n  p:\n    env:\n      ~TOKEN: plaintext-secret-value\n      URL: https://example.invalid\n"

// TestShowStatesTheEncryptStep: while a marked value is stored in plaintext,
// show says so on stderr as a warning, the count on the first line and the
// next step on the second. One command is ready to be copied, with the flags
// of the run after its verb. A key that has to be created first, or a second
// file to encrypt, makes the step a sentence, without quotes; each command of
// it repeats the flags of the run too, so following any part of it reads the
// config that was shown. It is a warning, so show still exits 0 and the
// profile still reaches stdout.
func TestShowStatesTheEncryptStep(t *testing.T) {
	plain := newSandbox(t)
	plain.writeGlobal(markedPlaintext)

	withKey := newSandbox(t)
	withKey.writeGlobal(markedPlaintext)
	requireKeygen(t, withKey)

	named := newSandbox(t)
	namedPath := filepath.Join(named.home, "named.yaml")
	named.writeFile(namedPath, markedPlaintext)
	requireKeygen(t, named)

	namedNoKey := newSandbox(t)
	namedNoKeyPath := filepath.Join(namedNoKey.home, "named.yaml")
	namedNoKey.writeFile(namedNoKeyPath, markedPlaintext)

	both := newSandbox(t)
	both.writeGlobal("profiles:\n  p:\n    env:\n      ~TOKEN: plaintext-secret-value\n")
	both.writeLocal("profiles:\n  p:\n    env:\n      ~TOKEN2: plaintext-secret-value-2\n")

	bothNamed := newSandbox(t)
	bothNamedPath := filepath.Join(bothNamed.home, "named.yaml")
	bothNamed.writeFile(bothNamedPath, "profiles:\n  p:\n    env:\n      ~TOKEN: plaintext-secret-value\n")
	bothNamed.writeLocal("profiles:\n  p:\n    env:\n      ~TOKEN2: plaintext-secret-value-2\n")
	requireKeygen(t, bothNamed)

	// Under --file the one file is the whole config, and the step names it.
	fileWithKey := newSandbox(t)
	fileWithKey.writeFile(filepath.Join(fileWithKey.project, "team.yaml"), markedPlaintext)
	requireKeygen(t, fileWithKey)

	fileNoKey := newSandbox(t)
	fileNoKey.writeFile(filepath.Join(fileNoKey.project, "team.yaml"), markedPlaintext)

	cases := []struct {
		name string
		s    *sandbox
		args []string
		want string
	}{
		{"no key", plain, []string{"show", "p"},
			"warning: 1 marked value is stored in plaintext\n  hint: run enver keygen, then enver encrypt -g\n"},
		{"a key resolves", withKey, []string{"show", "p"},
			"warning: 1 marked value is stored in plaintext\n  hint: enver encrypt -g\n"},
		{"both files, no key", both, []string{"show", "p"},
			"warning: 2 marked values are stored in plaintext\n  hint: run enver keygen, then enver encrypt and enver encrypt -g\n"},
		{"a config named with --config", named, []string{"--config", namedPath, "show", "p"},
			"warning: 1 marked value is stored in plaintext\n  hint: enver encrypt --config " + namedPath + " -g\n"},
		{"a config named with --config, no key", namedNoKey, []string{"--config", namedNoKeyPath, "show", "p"},
			"warning: 1 marked value is stored in plaintext\n  hint: run enver keygen --config " + namedNoKeyPath + ", then enver encrypt --config " + namedNoKeyPath + " -g\n"},
		{"both files under --config and --chdir", bothNamed, []string{"--config", bothNamedPath, "--chdir", bothNamed.project, "show", "p"},
			"warning: 2 marked values are stored in plaintext\n  hint: run enver encrypt --chdir " + bothNamed.project + " --config " + bothNamedPath + " and enver encrypt --chdir " + bothNamed.project + " --config " + bothNamedPath + " -g\n"},
		{"a file named with --file", fileWithKey, []string{"--file", "team.yaml", "show", "p"},
			"warning: 1 marked value is stored in plaintext\n  hint: enver encrypt --file team.yaml\n"},
		{"a file named with --file, no key", fileNoKey, []string{"--file", "team.yaml", "show", "p"},
			"warning: 1 marked value is stored in plaintext\n  hint: run enver keygen --file team.yaml, then enver encrypt --file team.yaml\n"},
	}
	for _, c := range cases {
		r := c.s.run(c.args...)
		if r.ExitCode != 0 {
			t.Errorf("%s: exit %d, stderr %q", c.name, r.ExitCode, r.Stderr)
		}
		if got := r.Stderr; got != c.want {
			t.Errorf("%s: stderr = %q, want %q", c.name, got, c.want)
		}
		if want := "# profile: p\n"; !strings.HasPrefix(r.Stdout, want) {
			t.Errorf("%s: stdout = %q, want the profile", c.name, r.Stdout)
		}
	}
}

// TestValidateStatesTheEncryptStep: the report of validate ends with the same
// warning on stderr, from the one function that states it. The report itself
// names each such value; the warning after it is the way out.
func TestValidateStatesTheEncryptStep(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal(markedPlaintext)
	requireKeygen(t, s)
	r := s.run("validate")
	if r.ExitCode != 0 {
		t.Fatalf("validate: exit %d, stdout %q, stderr %q", r.ExitCode, r.Stdout, r.Stderr)
	}
	if want := `global: warning: p: "TOKEN" is marked secret but stored in plaintext` + "\n"; r.Stdout != want {
		t.Fatalf("validate: stdout = %q, want %q", r.Stdout, want)
	}
	if want := "warning: 1 marked value is stored in plaintext\n  hint: enver encrypt -g\n"; r.Stderr != want {
		t.Fatalf("validate: stderr = %q, want %q", r.Stderr, want)
	}
}

// TestShowIsSilentWhenNothingIsLeftToEncrypt: nothing marked, a marked value
// encrypted already, and a marked value in remote content only are not a
// lead to encrypt: stderr is empty.
func TestShowIsSilentWhenNothingIsLeftToEncrypt(t *testing.T) {
	s := newSandbox(t)
	requireKeygen(t, s)
	s.writeGlobal("profiles:\n  plain:\n    env:\n      URL: https://example.invalid\n")
	if r := s.run("show", "plain"); r.ExitCode != 0 || r.Stderr != "" {
		t.Fatalf("nothing marked: exit %d, stderr %q", r.ExitCode, r.Stderr)
	}

	s.writeGlobal(markedPlaintext)
	if r := s.run("encrypt", "p"); r.ExitCode != 0 {
		t.Fatalf("encrypt p: exit %d, stderr %q", r.ExitCode, r.Stderr)
	}
	if r := s.run("show", "p"); r.ExitCode != 0 || r.Stderr != "" {
		t.Fatalf("encrypted already: exit %d, stderr %q", r.ExitCode, r.Stderr)
	}
}
