package e2e

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// TestDiffIdenticalProfilesPrintNothing: two profiles that resolve to the
// same environment differ in nothing, so the diff is empty and the run
// succeeds.
func TestDiffIdenticalProfilesPrintNothing(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      A: \"1\"\n      B: same\n  q:\n    env:\n      A: \"1\"\n      B: same\n")
	for _, args := range [][]string{{"diff", "p", "q"}, {"diff", "p", "p"}} {
		r := s.run(args...)
		if r.ExitCode != 0 {
			t.Fatalf("%v: exit = %d, stderr: %s", args, r.ExitCode, r.Stderr)
		}
		if r.Stdout != "" {
			t.Fatalf("%v: identical profiles must print nothing, got %q", args, r.Stdout)
		}
	}
}

// TestDiffShowsOneSidedAndChangedKeys pins the text diff over resolved
// profiles: the chain is resolved on each side first, a key only the first
// profile sets shows with `-`, one only the second sets with `+`, and a key
// both set with different values shows both lines.
func TestDiffShowsOneSidedAndChangedKeys(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal(`profiles:
  base:
    env:
      A: "1"
      B: same
      ONLY_BASE: inherited
  prod:
    extends: [base]
    unset: [ONLY_BASE]
    env:
      A: "2"
      ONLY_PROD: own
`)
	r := s.run("diff", "base", "prod")
	if r.ExitCode != 0 {
		t.Fatalf("exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	want := "-A=1\n+A=2\n-ONLY_BASE=inherited\n+ONLY_PROD=own\n"
	if r.Stdout != want {
		t.Fatalf("diff = %q, want %q", r.Stdout, want)
	}
}

// TestDiffMasksSecretsAndNoMaskReveals: values show with the mask show uses —
// a marked value prints its mask, never the secret — and --no-mask reveals
// them. Two secrets masking to the same text are still reported as different.
func TestDiffMasksSecretsAndNoMaskReveals(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      ~TOKEN: secretvalue1\n      PLAIN: one\n  q:\n    env:\n      ~TOKEN: secretvalue2\n      PLAIN: two\n")
	r := s.run("diff", "p", "q")
	if r.ExitCode != 0 {
		t.Fatalf("exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	want := "-PLAIN=one\n+PLAIN=two\n-TOKEN=secr…(len=12)\n+TOKEN=secr…(len=12)\n"
	if r.Stdout != want {
		t.Fatalf("masked diff = %q, want %q", r.Stdout, want)
	}
	if strings.Contains(r.Stdout, "secretvalue") {
		t.Fatalf("masked diff leaked the secret: %q", r.Stdout)
	}

	revealed := s.run("diff", "--no-mask", "p", "q")
	if revealed.ExitCode != 0 {
		t.Fatalf("--no-mask: exit = %d, stderr: %s", revealed.ExitCode, revealed.Stderr)
	}
	wantRevealed := "-PLAIN=one\n+PLAIN=two\n-TOKEN=secretvalue1\n+TOKEN=secretvalue2\n"
	if revealed.Stdout != wantRevealed {
		t.Fatalf("revealed diff = %q, want %q", revealed.Stdout, wantRevealed)
	}
}

// TestDiffMasksEncryptedValue: an unmarked value encrypted at rest masks in a
// diff — neither the plaintext nor the ciphertext is shown — and --no-mask
// prints the decrypted value. Neither side is marked, so only the encryption
// state hides the values.
func TestDiffMasksEncryptedValue(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      TOKEN: secretvalue1\n  q:\n    env:\n      TOKEN: secretvalue2\n")
	requireKeygen(t, s)
	for _, p := range []string{"p", "q"} {
		if r := s.run("encrypt", "--all", p); r.ExitCode != 0 {
			t.Fatalf("encrypt --all %s: exit = %d, stderr: %s", p, r.ExitCode, r.Stderr)
		}
	}
	r := s.run("diff", "p", "q")
	if r.ExitCode != 0 {
		t.Fatalf("exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	want := "-TOKEN=secr…(len=12)\n+TOKEN=secr…(len=12)\n"
	if r.Stdout != want {
		t.Fatalf("masked diff = %q, want %q", r.Stdout, want)
	}
	if strings.Contains(r.Stdout, "secretvalue") || strings.Contains(r.Stdout, "enc:v4:") {
		t.Fatalf("masked diff leaked the plaintext or the ciphertext: %q", r.Stdout)
	}
	revealed := s.run("diff", "--no-mask", "p", "q")
	if revealed.ExitCode != 0 {
		t.Fatalf("--no-mask: exit = %d, stderr: %s", revealed.ExitCode, revealed.Stderr)
	}
	wantRevealed := "-TOKEN=secretvalue1\n+TOKEN=secretvalue2\n"
	if revealed.Stdout != wantRevealed {
		t.Fatalf("revealed diff = %q, want %q", revealed.Stdout, wantRevealed)
	}
}

// TestDiffJSON pins the machine payload: the two profile labels, the keys
// only one side sets, and the changed keys with each side's value; masks
// apply unless --no-mask is passed.
func TestDiffJSON(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      ONLY_P: p\n      SHARED: old\n      ~TOKEN: secretvalue1\n      SAME: same\n  q:\n    env:\n      ONLY_Q: q\n      SHARED: new\n      ~TOKEN: secretvalue2\n      SAME: same\n")
	type pair struct {
		A string `json:"a"`
		B string `json:"b"`
	}
	var got struct {
		A       string            `json:"a"`
		B       string            `json:"b"`
		OnlyInA map[string]string `json:"only_in_a"`
		OnlyInB map[string]string `json:"only_in_b"`
		Changed map[string]pair   `json:"changed"`
	}
	run := func(args ...string) string {
		t.Helper()
		r := s.run(append([]string{"diff", "--format", "json"}, args...)...)
		if r.ExitCode != 0 {
			t.Fatalf("diff --format json %v: exit = %d, stderr: %s", args, r.ExitCode, r.Stderr)
		}
		return r.Stdout
	}
	payload := run("p", "q")
	if err := json.Unmarshal([]byte(payload), &got); err != nil {
		t.Fatalf("diff json is not valid JSON: %v\n%s", err, payload)
	}
	if got.A != "p" || got.B != "q" {
		t.Errorf("labels = %q, %q; want p, q", got.A, got.B)
	}
	if !reflect.DeepEqual(got.OnlyInA, map[string]string{"ONLY_P": "p"}) {
		t.Errorf("only_in_a = %v, want ONLY_P=p", got.OnlyInA)
	}
	if !reflect.DeepEqual(got.OnlyInB, map[string]string{"ONLY_Q": "q"}) {
		t.Errorf("only_in_b = %v, want ONLY_Q=q", got.OnlyInB)
	}
	wantChanged := map[string]pair{
		"SHARED": {"old", "new"},
		"TOKEN":  {"secr…(len=12)", "secr…(len=12)"},
	}
	if !reflect.DeepEqual(got.Changed, wantChanged) {
		t.Errorf("changed = %v, want %v", got.Changed, wantChanged)
	}
	if strings.Contains(payload, "secretvalue") {
		t.Errorf("JSON leaked the secret:\n%s", payload)
	}

	got.Changed = nil
	revealed := run("--no-mask", "p", "q")
	if err := json.Unmarshal([]byte(revealed), &got); err != nil {
		t.Fatalf("diff --format json --no-mask is not valid JSON: %v\n%s", err, revealed)
	}
	wantRevealed := map[string]pair{
		"SHARED": {"old", "new"},
		"TOKEN":  {"secretvalue1", "secretvalue2"},
	}
	if !reflect.DeepEqual(got.Changed, wantRevealed) {
		t.Errorf("revealed changed = %v, want %v", got.Changed, wantRevealed)
	}

	identical := s.run("diff", "--format", "json", "p", "p")
	if identical.ExitCode != 0 {
		t.Fatalf("identical: exit = %d, stderr: %s", identical.ExitCode, identical.Stderr)
	}
	var bare map[string]json.RawMessage
	if err := json.Unmarshal([]byte(identical.Stdout), &bare); err != nil {
		t.Fatalf("identical JSON invalid: %v\n%s", err, identical.Stdout)
	}
	if len(bare) != 2 || string(bare["a"]) != `"p"` || string(bare["b"]) != `"p"` {
		t.Errorf("identical JSON = %s, want only the two labels", identical.Stdout)
	}
}

// TestDiffRefusesMistakes: diff takes exactly two profiles and knows two
// output formats; anything else is a usage mistake, code 2, with nothing on
// stdout.
func TestDiffRefusesMistakes(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      A: \"1\"\n  q:\n    env:\n      A: \"2\"\n")
	for _, c := range []struct {
		what string
		args []string
		fact string
	}{
		{"one profile", []string{"diff", "p"}, "usage: enver diff <a> <b>"},
		{"three profiles", []string{"diff", "p", "q", "p"}, "usage: enver diff <a> <b>"},
		{"no profiles", []string{"diff"}, "usage: enver diff <a> <b>"},
		{"bad format", []string{"diff", "--format", "bogus", "p", "q"}, `unsupported diff format "bogus"`},
	} {
		r := s.run(c.args...)
		wantExit(t, c.what, r, 2, c.fact)
		if r.Stdout != "" {
			t.Errorf("%s: stdout must stay empty on a refusal: %q", c.what, r.Stdout)
		}
	}
}

func TestPreviewsMaskDerivedValues(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal(`profiles:
  left:
    env:
      ~S: samplevalue1
      COPY: $S
  base:
    env:
      S: samplevalue2
  right:
    extends: [base]
    env:
      COPY: $S
`)
	requireKeygen(t, s)
	if r := s.run("encrypt", "--all", "base"); r.ExitCode != 0 || !strings.Contains(s.readLocal(), "enc:v4:") {
		t.Fatal("could not encrypt source")
	}
	for _, format := range []string{"text", "json"} {
		for _, reveal := range []bool{false, true} {
			flags := []string{"--format", format}
			a, b := "(len=12)", "(len=12)"
			if reveal {
				flags = append(flags, "--no-mask")
				a, b = "samplevalue1", "samplevalue2"
			}
			show := s.run(append([]string{"show", "right", "-k", "COPY"}, flags...)...)
			diff := s.run(append([]string{"diff", "left", "right"}, flags...)...)
			if show.ExitCode != 0 || diff.ExitCode != 0 {
				t.Fatal("preview failed")
			}
			output := show.Stdout + diff.Stdout
			if strings.Contains(output, "enc:v4:") || (!reveal && strings.Contains(output, "samplevalue")) {
				t.Errorf("%s: leaked source value", format)
			}
			if format == "text" {
				if !strings.Contains(show.Stdout, "\nCOPY="+b+"  #") || strings.Contains(show.Stdout, "\nS=") || strings.Contains(show.Stdout, "~ marked") {
					t.Errorf("text show: wrong selection or mask (reveal=%t)", reveal)
				}
				if !strings.Contains(diff.Stdout, "-COPY="+a+"\n+COPY="+b+"\n") {
					t.Errorf("text diff: missing or incorrect change (reveal=%t)", reveal)
				}
			} else {
				var listing struct{ Env map[string]string }
				var delta struct {
					Changed map[string]struct{ A, B string }
				}
				if json.Unmarshal([]byte(show.Stdout), &listing) != nil || len(listing.Env) != 1 || listing.Env["COPY"] != b {
					t.Errorf("JSON show: wrong selection or mask (reveal=%t)", reveal)
				}
				if json.Unmarshal([]byte(diff.Stdout), &delta) != nil || delta.Changed["COPY"].A != a || delta.Changed["COPY"].B != b {
					t.Errorf("JSON diff: missing or incorrect change (reveal=%t)", reveal)
				}
			}
		}
	}
	s.removeFile(s.keyPath())
	for _, args := range [][]string{{"show", "right", "-k", "COPY"}, {"diff", "left", "right"}} {
		for _, format := range []string{"text", "json"} {
			if r := s.run(append(args, "--format", format)...); r.ExitCode != 4 || r.Stdout != "" || strings.Contains(r.Stderr, "enc:v4:") {
				t.Errorf("%s %s: missing key must refuse preview without exposing ciphertext", args[0], format)
			}
		}
	}
}

func TestPreviewsHideShortSourcePrefix(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal(`profiles:
  left:
    env:
      ~S: abcd
      COPY: ${S}-public-suffix
  right:
    env:
      ~S: efgh
      COPY: ${S}-public-suffix
`)
	for _, format := range []string{"text", "json"} {
		show := s.run("show", "right", "-k", "COPY", "--format", format)
		diff := s.run("diff", "left", "right", "--format", format)
		for _, tc := range []struct {
			command string
			result  result
			masks   int
		}{{"show", show, 1}, {"diff", diff, 2}} {
			out := tc.result.Stdout
			if tc.result.ExitCode != 0 || strings.Contains(out, "abcd") || strings.Contains(out, "efgh") || strings.Count(out, "(len=18)") != tc.masks {
				t.Errorf("%s %s: expected length only for each derived value", tc.command, format)
			}
		}
	}
}
