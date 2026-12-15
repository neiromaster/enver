package main

import (
	"runtime"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/render"
)

// TestEncryptHintIsAWarning: the lead to encrypting is a warning: the fact,
// how many marked values are stored in plaintext, and the next step apart
// from it. One command is a command, ready to be copied. More than one
// command, or a key to create first, is a sentence that spells each of its
// commands the way a suggested command is spelled, so that following any part
// of it reads the same config as the run that printed it. Nothing marked, all
// of it encrypted already, or all of it in remote content, gets no warning.
func TestEncryptHintIsAWarning(t *testing.T) {
	src := func(layer string) config.Source { return config.Source{Layer: layer} }
	local := map[string]config.Source{"A": src("local")}
	global := map[string]config.Source{"A": src("global")}
	both := map[string]config.Source{"A": src("global"), "B": src("local")}
	one := func(verb string, args ...string) apperr.Hint {
		return apperr.Hint{Run: &apperr.Command{Verb: verb, Args: args}}
	}
	cases := []struct {
		name      string
		marked    map[string]bool
		encrypted map[string]bool
		sources   map[string]config.Source
		key       bool
		want      config.Warning // zero when there is no warning
	}{
		{"nothing marked", map[string]bool{}, nil, nil, true, config.Warning{}},
		{"all encrypted", map[string]bool{"A": true}, map[string]bool{"A": true}, local, true, config.Warning{}},
		{"remote only", map[string]bool{"A": true}, nil, map[string]config.Source{"A": src("remote:acme")}, true, config.Warning{}},
		{"local", map[string]bool{"A": true}, nil, local, true,
			config.Warning{Text: "1 marked value is stored in plaintext", Hint: one("encrypt")}},
		{"the file layer", map[string]bool{"A": true}, nil, map[string]config.Source{"A": src("file")}, true,
			config.Warning{Text: "1 marked value is stored in plaintext", Hint: one("encrypt")}},
		{"no layer", map[string]bool{"A": true}, nil, map[string]config.Source{"A": {}}, true,
			config.Warning{Text: "1 marked value is stored in plaintext", Hint: one("encrypt")}},
		{"local, two values", map[string]bool{"A": true, "B": true}, nil, map[string]config.Source{"A": src("local"), "B": src("local")}, true,
			config.Warning{Text: "2 marked values are stored in plaintext", Hint: one("encrypt")}},
		{"global", map[string]bool{"A": true}, nil, global, true,
			config.Warning{Text: "1 marked value is stored in plaintext", Hint: one("encrypt", "-g")}},
		{"both", map[string]bool{"A": true, "B": true}, nil, both, true,
			config.Warning{Text: "2 marked values are stored in plaintext", Hint: apperr.Hint{Text: "run enver encrypt and enver encrypt -g"}}},
		{"no key", map[string]bool{"A": true}, nil, local, false,
			config.Warning{Text: "1 marked value is stored in plaintext", Hint: apperr.Hint{Text: "run enver keygen, then enver encrypt"}}},
		{"no key, global", map[string]bool{"A": true}, nil, global, false,
			config.Warning{Text: "1 marked value is stored in plaintext", Hint: apperr.Hint{Text: "run enver keygen, then enver encrypt -g"}}},
		{"no key, both", map[string]bool{"A": true, "B": true}, nil, both, false,
			config.Warning{Text: "2 marked values are stored in plaintext", Hint: apperr.Hint{Text: "run enver keygen, then enver encrypt and enver encrypt -g"}}},
	}
	for _, c := range cases {
		got := encryptHint(c.marked, c.encrypted, c.sources, c.key, render.Session{})
		if got.Text != c.want.Text || stepOf(got) != stepOf(c.want) {
			t.Errorf("%s: warning = %q, %q; want %q, %q", c.name, got.Text, stepOf(got), c.want.Text, stepOf(c.want))
		}
	}
}

// stepOf is the next step of a warning as it is printed after the word hint:
// the command, else the sentence. "" when there is none.
func stepOf(w config.Warning) string {
	if w.Hint.Run != nil {
		return render.Command(w.Hint.Run, render.Session{})
	}
	return w.Hint.Text
}

// TestEncryptHintRepeatsTheFlagsOfTheRun: every command of the step, the one
// command and each command of the sentence alike, repeats the flags of the
// run, so that following it reads the same config as the run that printed it.
func TestEncryptHintRepeatsTheFlagsOfTheRun(t *testing.T) {
	global := map[string]config.Source{"A": {Layer: config.LayerGlobal}}
	both := map[string]config.Source{"A": {Layer: config.LayerGlobal}, "B": {Layer: config.LayerLocal}}
	session := render.Session{Config: "d/a c.yaml"}

	one := encryptHint(map[string]bool{"A": true}, nil, global, true, session)
	if one.Hint.Run == nil {
		t.Fatalf("one command must be a command, got %+v", one.Hint)
	}
	if got, want := render.Command(one.Hint.Run, session), `enver encrypt --config "d/a c.yaml" -g`; got != want {
		t.Errorf("command = %q, want %q", got, want)
	}
	for _, c := range []struct {
		name string
		got  config.Warning
		want string
	}{
		{"both files", encryptHint(map[string]bool{"A": true, "B": true}, nil, both, true, session),
			`run enver encrypt --config "d/a c.yaml" and enver encrypt --config "d/a c.yaml" -g`},
		{"a key first", encryptHint(map[string]bool{"A": true}, nil, global, false, session),
			`run enver keygen --config "d/a c.yaml", then enver encrypt --config "d/a c.yaml" -g`},
	} {
		if c.got.Hint.Run != nil || c.got.Hint.Text != c.want {
			t.Errorf("%s: step = %+v, want the sentence %q", c.name, c.got.Hint, c.want)
		}
	}
	// Without flags of the run, the sentence names the commands bare.
	bare := encryptHint(map[string]bool{"A": true}, nil, global, false, render.Session{})
	if bare.Hint.Text != "run enver keygen, then enver encrypt -g" {
		t.Errorf("no flags: step = %q", bare.Hint.Text)
	}
}

// TestEncryptHintIsPrintedAsAWarning: the lead is printed the way every
// warning is printed, under the word warning, with its step on the line
// after it. The name of a config file is spelled the way a suggested command
// spells it: quoted when a shell would not read it as one word, and with a
// control character as its escape, so a path cannot start a line of its own.
// The escape is spelled by the quoting of the platform under POSIX, and by
// the sanitizer elsewhere: the quoting of Windows leaves a control character
// in the word, since the argv rules of Windows read it as itself.
func TestEncryptHintIsPrintedAsAWarning(t *testing.T) {
	en := newCLI()
	en.globalFlags.configPath = "d" + string(rune(0x07)) + "/c.yaml"
	marked := map[string]bool{"A": true}
	sources := map[string]config.Source{"A": {Layer: config.LayerGlobal}}
	got := showHintInto(en, encryptHint(marked, nil, sources, true, en.hintSession()))
	escaped := `enver encrypt --config "d\a/c.yaml" -g`
	if runtime.GOOS == "windows" {
		escaped = `enver encrypt --config "d\x07/c.yaml" -g`
	}
	want := "warning: 1 marked value is stored in plaintext\n  hint: " + escaped + "\n"
	if got != want {
		t.Fatalf("showHint = %q, want %q", got, want)
	}
	if n := strings.Count(got, "\n"); n != 2 {
		t.Fatalf("showHint printed %d lines, want exactly two", n)
	}
}
