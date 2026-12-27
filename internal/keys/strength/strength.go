// Package strength judges whether a passphrase is obviously weak: too short,
// on the common list, a long run along one keyboard row, a repeated short
// fragment, or one kind of character up to 16 characters long. It catches
// obvious phrases and passes the rest; it is no dictionary estimate, and the
// slow key derivation behind it stays the second line of defence.
package strength

import (
	_ "embed"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MinLength is the shortest passphrase accepted.
const MinLength = 12

//go:embed common.txt
var commonText string

// common is the built-in list of common passphrases, lowercase.
var common = parseCommon(commonText)

// parseCommon reads the embedded list: one phrase per line, lowercase, lines
// starting with a hash are notes.
func parseCommon(text string) []string {
	var list []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		list = append(list, strings.ToLower(line))
	}
	return list
}

var commonSet = func() map[string]bool {
	set := make(map[string]bool, len(common))
	for _, p := range common {
		set[p] = true
	}
	return set
}()

// keyboardRows are the rows of a keyboard and the alphabet, each in its
// order along the row.
var keyboardRows = []string{
	"qwertyuiop",
	"asdfghjkl",
	"zxcvbnm",
	"1234567890",
	"abcdefghijklmnopqrstuvwxyz",
}

// keyboardNeighbours holds every adjacent pair in a row, in both directions.
var keyboardNeighbours = func() map[[2]rune]bool {
	m := make(map[[2]rune]bool)
	for _, row := range keyboardRows {
		rs := []rune(row)
		for i := 0; i+1 < len(rs); i++ {
			m[[2]rune{rs[i], rs[i+1]}] = true
			m[[2]rune{rs[i+1], rs[i]}] = true
		}
	}
	return m
}()

// Reason says why pass is weak, as a phrase that follows "passphrase" in a
// refusal — for example "is in the list of common passphrases". It returns ""
// when no rule fires. The rules run in the order below and the first one that
// fires names the reason.
func Reason(pass string) string {
	if utf8.RuneCountInString(pass) < MinLength {
		return "must be at least 12 characters"
	}
	lower := strings.ToLower(pass)
	if commonSet[lower] {
		return "is in the list of common passphrases"
	}
	if mostlyKeyboardSequence(lower) {
		return "is mostly a keyboard sequence"
	}
	if repeatsShortFragment(lower) {
		return "repeats a short fragment"
	}
	return uniformChars(pass)
}

// mostlyKeyboardSequence reports whether one row of the keyboard, walked in
// either direction without lifting the finger, spans at least half the
// phrase. Runs are measured per row, so a move to another row breaks the run.
func mostlyKeyboardSequence(lower string) bool {
	rs := []rune(lower)
	longest, run := 1, 1
	for i := 1; i < len(rs); i++ {
		if keyboardNeighbours[[2]rune{rs[i-1], rs[i]}] {
			run++
			if run > longest {
				longest = run
			}
			continue
		}
		run = 1
	}
	return longest*2 >= len(rs)
}

// repeatsShortFragment reports whether the phrase is a shorter fragment
// repeated end to end: "abcabcabcabc" is "abc" four times.
func repeatsShortFragment(lower string) bool {
	rs := []rune(lower)
	n := len(rs)
	for p := 1; p <= n/2; p++ {
		if n%p != 0 {
			continue
		}
		repeats := true
		for i := p; i < n; i++ {
			if rs[i] != rs[i%p] {
				repeats = false
				break
			}
		}
		if repeats {
			return true
		}
	}
	return false
}

// uniformChars names a phrase of at most 16 characters that is all digits or
// all letters of one case: a short space of one kind is cheap to guess
// character by character.
func uniformChars(pass string) string {
	if utf8.RuneCountInString(pass) > 16 {
		return ""
	}
	digits, lower, upper := true, true, true
	for _, r := range pass {
		if !unicode.IsDigit(r) {
			digits = false
		}
		if !unicode.IsLower(r) {
			lower = false
		}
		if !unicode.IsUpper(r) {
			upper = false
		}
	}
	switch {
	case digits:
		return "uses only digits"
	case lower:
		return "uses only lowercase letters"
	case upper:
		return "uses only uppercase letters"
	}
	return ""
}

// Parenthetical is a reason as it reads inside "weak passphrase (...)": the
// auxiliary "is" drops, since the parentheses already read as a remark about
// the phrase.
func Parenthetical(reason string) string {
	return strings.TrimPrefix(reason, "is ")
}
