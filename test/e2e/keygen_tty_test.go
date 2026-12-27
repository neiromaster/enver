//go:build unix

package e2e

import (
	"os"
	"strings"
	"testing"
)

// keygenMenu is the protection question keygen shows on a terminal.
var keygenMenu = []string{
	"How should the key be protected?",
	"  1. Passphrase — recover it on any machine",
	"  2. Random    — stronger, but you must keep the key yourself",
	"Choose [1]: ",
}

// TestKeygenRefusesACommonPassphrase pins the default passphrase path with a
// phrase from the common list: the menu is offered, the refusal names the
// reason and the next step, exit is 2, and no key is written.
func TestKeygenRefusesACommonPassphrase(t *testing.T) {
	s := newSandbox(t)
	screen, code := runInPTY(t, s, []string{"\r", "qwerty123456\r"}, "keygen")
	if code != 2 {
		t.Fatalf("keygen exited %d; screen:\n%s", code, screen)
	}
	for _, line := range keygenMenu {
		if !strings.Contains(screen, line) {
			t.Fatalf("the menu is missing %q; screen:\n%s", line, screen)
		}
	}
	for _, want := range []string{
		"enver: passphrase is in the list of common passphrases",
		"  hint: choose a longer or less common passphrase, or pass --weak to accept it",
	} {
		if !strings.Contains(screen, want) {
			t.Fatalf("screen misses %q:\n%s", want, screen)
		}
	}
	if _, err := os.Stat(s.keyPath()); !os.IsNotExist(err) {
		t.Fatalf("a refused passphrase must not write the key (stat: %v)", err)
	}
	if strings.Contains(screen, "warning: weak passphrase") {
		t.Fatalf("a refused passphrase must not warn:\n%s", screen)
	}
}

// TestKeygenWeakPassphraseWarnsAndWrites pins --weak: the phrase is accepted
// after the warning, and the key file lands.
func TestKeygenWeakPassphraseWarnsAndWrites(t *testing.T) {
	s := newSandbox(t)
	const warning = "warning: weak passphrase (in the list of common passphrases); anyone who gets the config can guess the key"
	screen, code := runInPTY(t, s, []string{"\r", "qwerty123456\r", "qwerty123456\r"}, "keygen", "--weak")
	if code != 0 {
		t.Fatalf("keygen --weak exited %d; screen:\n%s", code, screen)
	}
	if !strings.Contains(screen, warning) {
		t.Fatalf("screen misses the warning %q:\n%s", warning, screen)
	}
	if !strings.Contains(screen, "key stored at "+s.keyPath()+" (mode 0600)") {
		t.Fatalf("screen misses the stored line:\n%s", screen)
	}
	if _, err := os.Stat(s.keyPath()); err != nil {
		t.Fatalf("key file not written: %v", err)
	}
}

// TestKeygenRefusesWeakPassphrases pins each strength rule at the terminal:
// the refusal names the reason that fired first and the same next step, and
// nothing is written.
func TestKeygenRefusesWeakPassphrases(t *testing.T) {
	for _, tc := range []struct {
		phrase string
		reason string
	}{
		{"hunter2pass", "must be at least 12 characters"},
		{"abcdefghijklm", "is mostly a keyboard sequence"},
		{"qwertyuiopasdfgh", "is mostly a keyboard sequence"},
		{"123456789012", "is mostly a keyboard sequence"},
		{"abcabcabcabc", "repeats a short fragment"},
		{"20240101202401", "uses only digits"},
	} {
		t.Run(tc.phrase, func(t *testing.T) {
			s := newSandbox(t)
			screen, code := runInPTY(t, s, []string{"\r", tc.phrase + "\r"}, "keygen")
			if code != 2 {
				t.Fatalf("keygen exited %d; screen:\n%s", code, screen)
			}
			for _, want := range []string{
				"enver: passphrase " + tc.reason,
				"  hint: choose a longer or less common passphrase, or pass --weak to accept it",
			} {
				if !strings.Contains(screen, want) {
					t.Fatalf("screen misses %q:\n%s", want, screen)
				}
			}
			if _, err := os.Stat(s.keyPath()); !os.IsNotExist(err) {
				t.Fatalf("a refused passphrase must not write the key (stat: %v)", err)
			}
		})
	}
}

// TestKeygenAcceptsAStrongPassphrase pins the passphrase keygen on a
// terminal: a phrase no rule catches writes the key and prints the recovery
// line.
func TestKeygenAcceptsAStrongPassphrase(t *testing.T) {
	s := newSandbox(t)
	screen, code := runInPTY(t, s, []string{"\r", "correct-horse-battery\r", "correct-horse-battery\r"}, "keygen")
	if code != 0 {
		t.Fatalf("keygen exited %d; screen:\n%s", code, screen)
	}
	if strings.Contains(screen, "warning: weak passphrase") {
		t.Fatalf("a strong passphrase must not warn:\n%s", screen)
	}
	if !strings.Contains(screen, "key stored at "+s.keyPath()+" (mode 0600)") {
		t.Fatalf("screen misses the stored line:\n%s", screen)
	}
	if !strings.Contains(screen, "Recovery:") {
		t.Fatalf("screen misses the recovery line:\n%s", screen)
	}
	if _, err := os.Stat(s.keyPath()); err != nil {
		t.Fatalf("key file not written: %v", err)
	}
}

// TestPassphraseRecoveryKeepsKeyOnDefaultAnswer pins the default of the
// recovery question: pressing Enter keeps the key, and the next run opens the
// value without asking for the passphrase.
func TestPassphraseRecoveryKeepsKeyOnDefaultAnswer(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      ~TOKEN: plainvalue1\n")
	if screen, code := runInPTY(t, s, []string{"\r", "correct-horse-battery\r", "correct-horse-battery\r"}, "keygen"); code != 0 {
		t.Fatalf("keygen exited %d; screen:\n%s", code, screen)
	}
	if r := s.run("encrypt", "p"); r.ExitCode != 0 {
		t.Fatalf("encrypt failed: %s", r.Stderr)
	}
	if err := os.Remove(s.keyPath()); err != nil {
		t.Fatal(err)
	}

	screen, code := runInPTY(t, s, []string{"correct-horse-battery\r", "\r"}, "show", "p", "--no-mask")
	if code != 0 {
		t.Fatalf("show exited %d; screen:\n%s", code, screen)
	}
	if !strings.Contains(screen, "Keep the key so you are not asked again? [Y/n]") {
		t.Fatalf("recovery must ask before keeping the key; screen:\n%s", screen)
	}
	if _, err := os.Stat(s.keyPath()); err != nil {
		t.Fatalf("the default answer must write the key file: %v", err)
	}

	r := s.run("show", "p", "--no-mask")
	if r.ExitCode != 0 || !strings.Contains(r.Stdout, "TOKEN=plainvalue1") {
		t.Fatalf("the next run must decrypt without a passphrase: exit %d, stdout %q, stderr %q", r.ExitCode, r.Stdout, r.Stderr)
	}
}
