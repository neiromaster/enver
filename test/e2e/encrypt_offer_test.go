package e2e

import (
	"os"
	"strings"
	"testing"
)

// TestEncryptWithoutKeyStillRefusesOffATerminal: the offer to create the key
// needs a terminal to ask on. A run without one keeps the two-line refusal,
// exits with the key problem's code and leaves the file and the key cache
// alone.
func TestEncryptWithoutKeyStillRefusesOffATerminal(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      ~TOKEN: plainvalue1\n")

	r := s.run("encrypt", "p")
	wantExit(t, "encrypt without a key off a terminal", r, 4, "")
	if want := "enver: no key found\n  hint: enver keygen, or pass --key <file>, or set ENVER_KEY\n"; r.Stderr != want {
		t.Errorf("stderr = %q, want %q", r.Stderr, want)
	}
	if r.Stdout != "" {
		t.Errorf("stdout must stay empty on a refusal: %q", r.Stdout)
	}
	if got := s.readLocal(); !strings.Contains(got, "~TOKEN: plainvalue1") || strings.Contains(got, "enc:v") {
		t.Errorf("the refusal must leave the file as it was:\n%s", got)
	}
	if _, err := os.Stat(s.keyPath()); !os.IsNotExist(err) {
		t.Errorf("the refusal must not write a key (stat: %v)", err)
	}
}
