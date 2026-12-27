package strength

import (
	"strings"
	"testing"
)

// TestReason pins the rules of the passphrase check on the phrases the
// contract spells out, plus the boundaries of each rule. The rules run in
// order and the first one that fires names the reason; a strong phrase gives
// no reason at all.
func TestReason(t *testing.T) {
	for _, tc := range []struct {
		pass string
		want string
	}{
		// Shorter than 12 characters comes first, before every other rule.
		{"hunter2", "must be at least 12 characters"},
		{"short-pass1", "must be at least 12 characters"},
		{"abc", "must be at least 12 characters"},

		// The common list is matched without regard to case.
		{"qwerty123456", "is in the list of common passphrases"},
		{"iloveyou1234", "is in the list of common passphrases"},
		{"welcome12345", "is in the list of common passphrases"},
		{"Qwerty123456", "is in the list of common passphrases"},

		// One keyboard row filling half the phrase or more, either direction.
		{"123456789012", "is mostly a keyboard sequence"},
		{"abcdefghijkl", "is mostly a keyboard sequence"},
		{"ABCDEFGHIJKL", "is mostly a keyboard sequence"},
		{"mnbvcxzlkjhgfd", "is mostly a keyboard sequence"},
		{"qwertyuiopasdfgh", "is mostly a keyboard sequence"},
		{"abcdefghijklm", "is mostly a keyboard sequence"},
		// A run of exactly half the phrase is already a keyboard sequence.
		{"qwerty-abcde", "is mostly a keyboard sequence"},

		// A short fragment repeated over the whole phrase.
		{"abcabcabcabc", "repeats a short fragment"},
		{"123412341234", "repeats a short fragment"},

		// One kind of character, up to 16 characters long.
		{"20240101202401", "uses only digits"},
		{"seventhskyball", "uses only lowercase letters"},
		{"SEVENTHSKYBALL", "uses only uppercase letters"},
		{"seventhskyballxy", "uses only lowercase letters"},

		// Phrases with none of the signs are accepted.
		{"correct-horse-battery", ""},
		{"pass-phrase-1", ""},
		{"Th3-quick-brown-fox", ""},
		// Exactly 12 characters passes the length rule.
		{"twelve-chars", ""},
		// One case, but longer than 16 characters: the uniform rule is over.
		{"seventhskyballxyz", ""},
	} {
		if got := Reason(tc.pass); got != tc.want {
			t.Errorf("Reason(%q) = %q, want %q", tc.pass, got, tc.want)
		}
	}
}

// TestRulesStopAtHalfLength: a keyboard run shorter than half the phrase is
// not enough, and a run in one row does not borrow from another row.
func TestRulesStopAtHalfLength(t *testing.T) {
	// "12345" run inside a 14-character phrase is under half (5*2 < 14).
	if got := Reason("12-345-abcd-ef"); got == "is mostly a keyboard sequence" {
		t.Errorf("a run under half the phrase must not be called a keyboard sequence: %q", got)
	}
	// Two rows, each six long, in a 13-character phrase: neither reaches half.
	if got := Reason("qwerty-123456"); got == "is mostly a keyboard sequence" {
		t.Errorf("runs in separate rows must be measured apart: %q", got)
	}
}

// TestCommonListIsData pins the built-in list: it is a separate table, about a
// hundred lowercase entries, none of them repeated and none short enough for
// the length rule to have caught it first.
func TestCommonListIsData(t *testing.T) {
	if len(common) < 90 {
		t.Fatalf("common list has %d entries, want about 100", len(common))
	}
	seen := make(map[string]bool, len(common))
	for _, p := range common {
		if p != strings.ToLower(p) {
			t.Errorf("common entry %q must be lowercase", p)
		}
		if len(p) < MinLength {
			t.Errorf("common entry %q is caught by the length rule first", p)
		}
		if seen[p] {
			t.Errorf("common entry %q is repeated", p)
		}
		seen[p] = true
	}
	for _, anchor := range []string{"qwerty123456", "iloveyou1234", "welcome12345"} {
		if !seen[anchor] {
			t.Errorf("common list must hold %q", anchor)
		}
	}
}

// TestParenthetical pins the form a reason takes inside a warning: the
// auxiliary "is" is left out, so the warning reads "weak passphrase (in the
// list of common passphrases)".
func TestParenthetical(t *testing.T) {
	for _, tc := range []struct{ reason, want string }{
		{"is in the list of common passphrases", "in the list of common passphrases"},
		{"is mostly a keyboard sequence", "mostly a keyboard sequence"},
		{"must be at least 12 characters", "must be at least 12 characters"},
		{"repeats a short fragment", "repeats a short fragment"},
		{"uses only digits", "uses only digits"},
	} {
		if got := Parenthetical(tc.reason); got != tc.want {
			t.Errorf("Parenthetical(%q) = %q, want %q", tc.reason, got, tc.want)
		}
	}
}
