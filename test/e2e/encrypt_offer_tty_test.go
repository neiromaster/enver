//go:build unix

package e2e

import (
	"bytes"
	"encoding/base64"
	"os"
	"strings"
	"testing"
)

// strongPass is a passphrase no strength rule catches.
const strongPass = "correct-horse-battery"

// answerKeygenPassphrase drives the keygen the offers run: the protection
// question with its default answer and a passphrase typed twice.
func answerKeygenPassphrase(a *tuiSession) {
	a.t.Helper()
	a.wait("Choose [1]:")
	a.keys("\r") // default: passphrase
	a.wait("Enter passphrase:")
	a.keys(strongPass + "\r")
	a.wait("Confirm passphrase:")
	a.keys(strongPass + "\r")
}

// TestEncryptOffersKeygenOnTheSpot: encrypt without a key on a terminal asks
// once, runs the same keygen the command runs, and goes on with the key it
// wrote, so marking a value and running encrypt is the whole path to sealed.
func TestEncryptOffersKeygenOnTheSpot(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      ~TOKEN: plainvalue1\n")
	a := startTUI(t, s, "encrypt", "p")

	a.wait("No encryption key found. Create one now?")
	a.keys("\r") // Yes
	for _, line := range keygenMenu {
		a.wait(line)
	}
	answerKeygenPassphrase(a)
	a.wait("encrypted 1 value(s)")
	screen := a.finish()

	if !strings.Contains(screen, "key stored at "+s.keyPath()+" (mode 0600)") {
		t.Fatalf("the offer must say where the key lives:\n%s", screen)
	}
	if _, err := os.Stat(s.keyPath()); err != nil {
		t.Fatalf("key cache not written: %v", err)
	}
	if got := s.readLocal(); !strings.Contains(got, "~TOKEN: enc:v") {
		t.Fatalf("the marked value is not sealed in the file:\n%s", got)
	}
	r := s.run("show", "--no-mask", "p")
	if r.ExitCode != 0 || !strings.Contains(r.Stdout, "TOKEN=plainvalue1") {
		t.Fatalf("the sealed value does not read back: exit %d, %q, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
}

// TestEncryptOfferCanChooseARandomKey: the offer asks the same protection
// question keygen asks, so choosing the random key creates it without the
// passphrase prompts.
func TestEncryptOfferCanChooseARandomKey(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      ~TOKEN: plainvalue1\n")
	a := startTUI(t, s, "encrypt", "p")

	a.wait("No encryption key found. Create one now?")
	a.keys("\r") // Yes
	a.wait("Choose [1]:")
	a.keys("2\r") // a random key
	a.wait("encrypted 1 value(s)")
	screen := a.finish()

	if strings.Contains(screen, "Enter passphrase:") {
		t.Fatalf("a random key must not ask for a passphrase:\n%s", screen)
	}
	if _, err := os.Stat(s.keyPath()); err != nil {
		t.Fatalf("key cache not written: %v", err)
	}
	if got := s.readLocal(); !strings.Contains(got, "~TOKEN: enc:v") {
		t.Fatalf("the marked value is not sealed in the file:\n%s", got)
	}
}

// TestEncryptOfferDeclinedAborts: answering no leaves everything as it was
// and ends with the shared aborted notice, not a refusal.
func TestEncryptOfferDeclinedAborts(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      ~TOKEN: plainvalue1\n")
	a := startTUI(t, s, "encrypt", "p")

	a.wait("No encryption key found. Create one now?")
	a.keys("n")
	a.keys("\r")
	screen := a.finish()

	if !strings.Contains(screen, "aborted") {
		t.Fatalf("declining must print the aborted notice:\n%s", screen)
	}
	if strings.Contains(screen, "encrypted ") {
		t.Fatalf("declining must not encrypt anything:\n%s", screen)
	}
	if got := s.readLocal(); !strings.Contains(got, "~TOKEN: plainvalue1") || strings.Contains(got, "enc:v") {
		t.Fatalf("declining must leave the file as it was:\n%s", got)
	}
	if _, err := os.Stat(s.keyPath()); !os.IsNotExist(err) {
		t.Fatalf("declining must not write a key (stat: %v)", err)
	}
}

// TestEditSaveOffersKeygenAndEncrypt: the first save of a marked plaintext
// value asks one question — create the key and encrypt — and yes runs the
// keygen protection question and then seals the value in the file just saved.
func TestEditSaveOffersKeygenAndEncrypt(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      TOKEN: \"plain-value\"\n")
	e := startEdit(t, s, "p")

	e.wait("Edit profile: p")
	e.keys("~") // mark the cursor row straight from the menu
	e.wait("unsaved changes")
	e.keys("G") // jump to the last row (Done)
	e.keys("\r")
	e.wait("updated profile")
	e.wait("1 marked value is stored in plaintext. Create an encryption key and encrypt it now?")
	e.keys("\r") // Yes
	answerKeygenPassphrase(e)
	e.wait("encrypted 1 value(s)")
	screen := e.finish()

	if !strings.Contains(screen, "key stored at "+s.keyPath()+" (mode 0600)") {
		t.Fatalf("the offer must say where the key lives:\n%s", screen)
	}
	if _, err := os.Stat(s.keyPath()); err != nil {
		t.Fatalf("key cache not written: %v", err)
	}
	if got := s.readLocal(); !strings.Contains(got, "~TOKEN") || !strings.Contains(got, "enc:v") {
		t.Fatalf("the marked value is not sealed in the file:\n%s", got)
	}
	r := s.run("show", "--no-mask", "p")
	if r.ExitCode != 0 || !strings.Contains(r.Stdout, "TOKEN=plain-value") {
		t.Fatalf("the sealed value does not read back: exit %d, %q, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
}

// TestEditSaveOffersEncryptWithTheKeyAtHand: with a key that can seal, the
// question is only whether to encrypt, and yes never asks for a new key.
func TestEditSaveOffersEncryptWithTheKeyAtHand(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      TOKEN: \"plain-value\"\n")
	requireKeygen(t, s)
	e := startEdit(t, s, "p")

	e.wait("Edit profile: p")
	e.keys("~")
	e.wait("unsaved changes")
	e.keys("G")
	e.keys("\r")
	e.wait("updated profile")
	e.wait("1 marked value is stored in plaintext. Encrypt it now?")
	e.keys("\r") // Yes
	e.wait("encrypted 1 value(s)")
	screen := e.finish()

	if strings.Contains(screen, "How should the key be protected?") {
		t.Fatalf("a key is at hand: the offer must not run the keygen:\n%s", screen)
	}
	if got := s.readLocal(); !strings.Contains(got, "~TOKEN") || !strings.Contains(got, "enc:v") {
		t.Fatalf("the marked value is not sealed in the file:\n%s", got)
	}
}

// TestEditSaveOfferDeclinedIsNotAskedAgain: declining leaves the mark in
// plaintext, and a later save that marks nothing new does not ask again —
// only the first save of a marked value offers.
func TestEditSaveOfferDeclinedIsNotAskedAgain(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      TOKEN: \"plain-value\"\n")
	e := startEdit(t, s, "p")

	e.wait("Edit profile: p")
	e.keys("~")
	e.wait("unsaved changes")
	e.keys("G")
	e.keys("\r")
	e.wait("updated profile")
	e.wait("1 marked value is stored in plaintext. Create an encryption key and encrypt it now?")
	e.keys("n")
	e.keys("\r")
	e.finish()

	if got := s.readLocal(); !strings.Contains(got, "~TOKEN: plain-value") || strings.Contains(got, "enc:v") {
		t.Fatalf("declining must leave the mark in plaintext:\n%s", got)
	}
	if _, err := os.Stat(s.keyPath()); !os.IsNotExist(err) {
		t.Fatalf("declining must not write a key (stat: %v)", err)
	}

	// A later save that changes the value without marking anything new asks
	// nothing.
	e2 := startEdit(t, s, "p")
	e2.wait("Edit profile: p")
	e2.keys("\r") // open the TOKEN card
	e2.keys("\t") // to the value
	e2.keys("Z")
	e2.keys("\t")
	e2.keys("\r") // submit the card
	e2.keys("G")
	e2.keys("\r")
	e2.wait("updated profile")
	screen := e2.finish()

	if strings.Contains(screen, "is stored in plaintext") {
		t.Fatalf("a save with no new mark must not offer again:\n%s", screen)
	}
	if got := s.readLocal(); !strings.Contains(got, "~TOKEN: plain-valueZ") {
		t.Fatalf("the later save must still write the plaintext value:\n%s", got)
	}
}

// TestAddSaveOffersKeygenAndEncrypt: add asks the same one question when the
// profile it saves holds a marked plaintext value, and keeps the closing
// summary to the end.
func TestAddSaveOffersKeygenAndEncrypt(t *testing.T) {
	s := newSandbox(t)
	a := startAdd(t, s, "p")

	a.wait("blank name finishes")
	a.enter("~TOKEN", "plain-value")
	a.wait("Added (1)")
	a.keys("\r") // blank name finishes the collection
	a.wait(`Set "p" as the default profile?`)
	a.keys("\r") // Yes
	a.wait("wrote profile")
	a.wait("1 marked value is stored in plaintext. Create an encryption key and encrypt it now?")
	a.keys("\r") // Yes
	answerKeygenPassphrase(a)
	a.wait("encrypted 1 value(s)")
	screen := a.finish()

	if !strings.Contains(screen, "Use it: enver x p -- <command>") {
		t.Fatalf("the closing summary must still end with how to run the profile:\n%s", screen)
	}
	if _, err := os.Stat(s.keyPath()); err != nil {
		t.Fatalf("key cache not written: %v", err)
	}
	if got := s.readFile(s.configPath()); !strings.Contains(got, "~TOKEN") || !strings.Contains(got, "enc:v") {
		t.Fatalf("the marked value is not sealed in the file:\n%s", got)
	}
	r := s.run("show", "--no-mask", "p")
	if r.ExitCode != 0 || !strings.Contains(r.Stdout, "TOKEN=plain-value") {
		t.Fatalf("the sealed value does not read back: exit %d, %q, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
}

// TestEditSaveMakesNoOfferWhenTheKeyCannotSeal: a key that resolves but
// cannot seal — ENVER_KEY carries no salt — has no encrypt step to offer, so
// the save asks nothing and keeps the mark in plaintext.
func TestEditSaveMakesNoOfferWhenTheKeyCannotSeal(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      TOKEN: \"plain-value\"\n")
	s.setEnv("ENVER_KEY", base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32)))
	e := startEdit(t, s, "p")

	e.wait("Edit profile: p")
	e.keys("~")
	e.wait("unsaved changes")
	e.keys("G")
	e.keys("\r")
	e.wait("updated profile")
	screen := e.finish()

	if strings.Contains(screen, "is stored in plaintext") {
		t.Fatalf("a key that cannot seal has no offer to make:\n%s", screen)
	}
	if got := s.readLocal(); !strings.Contains(got, "~TOKEN: plain-value") {
		t.Fatalf("the mark must be saved in plaintext:\n%s", got)
	}
	if _, err := os.Stat(s.keyPath()); !os.IsNotExist(err) {
		t.Fatalf("no key may be written (stat: %v)", err)
	}
}

// TestEditEncryptNowDeclinedAsksNoSecondQuestion: answering no to the keygen
// an explicit Encrypt now offers saves the marks with the note, and the save
// does not then ask the create-and-encrypt question again.
func TestEditEncryptNowDeclinedAsksNoSecondQuestion(t *testing.T) {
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
	e.keys("G")
	e.keys("\r")
	e.wait("No encryption key found. Create one now?")
	e.keys("n")
	e.keys("\r")
	e.wait("the marks are saved")
	screen := e.finish()

	if strings.Contains(screen, "Create an encryption key and encrypt") {
		t.Fatalf("a declined Encrypt now must not be asked again by the save:\n%s", screen)
	}
	if got := s.readLocal(); !strings.Contains(got, "~TOKEN: plain-value") || strings.Contains(got, "enc:v") {
		t.Fatalf("the mark must be saved in plaintext:\n%s", got)
	}
}
