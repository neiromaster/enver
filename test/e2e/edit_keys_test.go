package e2e

import (
	"os"
	"strings"
	"testing"
)

// TestEditRowHotkeysFenceAndDelete drives the edit menu's row keys through a
// real terminal: u on an own entry asks before it drops the definition, keeps
// the fence, and d on the remaining own entry deletes it. The written file is
// what proves both keys reached the working copy.
func TestEditRowHotkeysFenceAndDelete(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      A: \"1\"\n      B: \"2\"\n")
	e := startEdit(t, s, "p")

	e.wait("Edit profile: p")
	e.keys("u") // fence A: the profile defines it, so the question comes first
	e.wait("Delete the variable to keep the unset?")
	e.keys("y")
	e.keys("\r") // confirm: drop the definition, keep the fence
	e.wait("Manage unsets… (1)")
	e.wait("unsaved changes")
	e.keys("d") // the cursor is on B, the only own row left
	e.keys("G") // jump to the last row (Done)
	e.keys("\r")
	e.wait("updated profile")
	e.finish()

	cfg := s.readLocal()
	if !strings.Contains(cfg, "unset") || !strings.Contains(cfg, "A") {
		t.Fatalf("the fence did not reach the file:\n%s", cfg)
	}
	if strings.Contains(cfg, "B") || strings.Contains(cfg, "\"1\"") {
		t.Fatalf("the deleted variables reached the file:\n%s", cfg)
	}
}

// TestEditEncryptNowOffersKeygenOnTheSpot drives the editor's way out of the
// missing key end to end: ~ marks the entry from the menu, Encrypt now
// requests the encrypt step, and the step — finding no key at all — offers to
// create one on the spot with the passphrase keygen, then seals the value under
// the key it wrote.
func TestEditEncryptNowOffersKeygenOnTheSpot(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      TOKEN: \"plain-value\"\n")
	e := startEdit(t, s, "p")

	e.wait("Edit profile: p")
	e.keys("~") // mark the cursor row straight from the menu
	e.wait("unsaved changes")
	for range 4 { // own rows, Add, extends, default: secrets is the fifth
		e.keys("\x1b[B")
	}
	e.keys("\r") // open Secrets
	e.wait("Encrypt now")
	e.keys("\x1b[B") // Secrets → Encrypt now
	e.keys(" ")
	e.keys("\r") // confirm
	e.keys("G")  // jump to the last row (Done)
	e.keys("\r")
	e.wait("No encryption key found. Create one now?")
	e.keys("\r") // Yes: run the keygen
	e.wait("Choose [1]:")
	e.keys("\r") // default: passphrase
	e.wait("Enter passphrase:")
	e.keys("pass-phrase-1\r")
	e.wait("Confirm passphrase:")
	e.keys("pass-phrase-1\r")
	e.wait("encrypted 1 value(s)")
	screen := e.finish()

	if !strings.Contains(screen, "key stored at "+s.keyPath()+" (mode 0600)") {
		t.Fatalf("the step must say where the key lives:\n%s", screen)
	}
	if _, err := os.Stat(s.keyPath()); err != nil {
		t.Fatalf("key cache not written: %v", err)
	}
	cfg := s.readLocal()
	if !strings.Contains(cfg, "~TOKEN") || !strings.Contains(cfg, "enc:v") {
		t.Fatalf("the marked value is not sealed in the file:\n%s", cfg)
	}
	r := s.run("show", "--no-mask", "p")
	if r.ExitCode != 0 || !strings.Contains(r.Stdout, "TOKEN=plain-value") {
		t.Fatalf("the sealed value does not read back: exit %d, %q, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
}
