package main

import "testing"

// TestSaveEncryptQuestion pins the one question a save asks before encrypting
// a marked plaintext value it introduced: the count in the warning's words,
// singular or plural, and the key creating folded into the same answer when
// no key is at hand.
func TestSaveEncryptQuestion(t *testing.T) {
	for _, c := range []struct {
		n         int
		keyAtHand bool
		want      string
	}{
		{1, true, "1 marked value is stored in plaintext. Encrypt it now?"},
		{2, true, "2 marked values are stored in plaintext. Encrypt them now?"},
		{1, false, "1 marked value is stored in plaintext. Create an encryption key and encrypt it now?"},
		{2, false, "2 marked values are stored in plaintext. Create an encryption key and encrypt them now?"},
	} {
		if got := saveEncryptQuestion(c.n, c.keyAtHand); got != c.want {
			t.Errorf("saveEncryptQuestion(%d, %v) = %q, want %q", c.n, c.keyAtHand, got, c.want)
		}
	}
}
