package render

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// TestDiffText pins the text shape of a diff: one block per key in sorted
// order, `-` for the value the first profile has and `+` for the second's.
// A key only one profile sets shows that one line; a key both set with
// different values shows both; a key they agree on prints nothing at all.
func TestDiffText(t *testing.T) {
	a := EnvListing{Profile: "base", Env: map[string]string{"SAME": "same", "SHARED": "old", "ONLY_A": "a"}}
	b := EnvListing{Profile: "prod", Env: map[string]string{"SAME": "same", "SHARED": "new", "ONLY_B": "b"}}

	var out bytes.Buffer
	if err := Diff(&out, a, b, EnvOptions{}); err != nil {
		t.Fatalf("Diff: %v", err)
	}
	want := "-ONLY_A=a\n+ONLY_B=b\n-SHARED=old\n+SHARED=new\n"
	if out.String() != want {
		t.Errorf("Diff = %q, want %q", out.String(), want)
	}
}

// TestDiffIdenticalIsEmpty: two compositions that resolve to the same env
// differ in nothing, so the diff prints nothing.
func TestDiffIdenticalIsEmpty(t *testing.T) {
	env := map[string]string{"A": "1", "B": "2"}
	var out bytes.Buffer
	if err := Diff(&out, EnvListing{Profile: "p", Env: env}, EnvListing{Profile: "q", Env: env}, EnvOptions{}); err != nil {
		t.Fatalf("Diff: %v", err)
	}
	if out.Len() != 0 {
		t.Errorf("identical listings must print nothing, got %q", out.String())
	}
}

// TestDiffMasking: a value the listing masks on either side — marked with ~,
// ciphertext at rest, or credentials in a URL — shows the same mask as show,
// and EnvOptions.Unmasked reveals it. Two marked values can mask to the same
// text and still be reported as different: the comparison is on the values.
func TestDiffMasking(t *testing.T) {
	a := EnvListing{
		Env: map[string]string{
			"MARKED": "sk-ant-secret-1234567890",
			"CIPHER": "enc:v4:secretcipher",
			"DB_URL": "postgres://user:pass@host/db",
			"PLAIN":  "old",
		},
		Marked:    map[string]bool{"MARKED": true},
		Encrypted: map[string]bool{"CIPHER": true},
	}
	b := EnvListing{
		Env: map[string]string{
			"MARKED": "sk-ant-other-secret-12345",
			"CIPHER": "enc:v4:othercipher",
			"DB_URL": "postgres://user:pass@other/db",
			"PLAIN":  "new",
		},
		Marked:    map[string]bool{"MARKED": true},
		Encrypted: map[string]bool{"CIPHER": true},
	}

	var masked bytes.Buffer
	if err := Diff(&masked, a, b, EnvOptions{}); err != nil {
		t.Fatalf("Diff: %v", err)
	}
	wantMasked := "-CIPHER=enc:…(len=19)\n+CIPHER=enc:…(len=18)\n" +
		"-DB_URL=post…(len=28)\n+DB_URL=post…(len=29)\n" +
		"-MARKED=sk-a…(len=24)\n+MARKED=sk-a…(len=25)\n" +
		"-PLAIN=old\n+PLAIN=new\n"
	if masked.String() != wantMasked {
		t.Errorf("masked diff = %q, want %q", masked.String(), wantMasked)
	}
	for _, leak := range []string{"secret-1234567890", "secretcipher", "user:pass"} {
		if strings.Contains(masked.String(), leak) {
			t.Errorf("masked diff leaked %q:\n%s", leak, masked.String())
		}
	}

	var revealed bytes.Buffer
	if err := Diff(&revealed, a, b, EnvOptions{Unmasked: true}); err != nil {
		t.Fatalf("Diff: %v", err)
	}
	wantRevealed := "-CIPHER=enc:v4:secretcipher\n+CIPHER=enc:v4:othercipher\n" +
		"-DB_URL=postgres://user:pass@host/db\n+DB_URL=postgres://user:pass@other/db\n" +
		"-MARKED=sk-ant-secret-1234567890\n+MARKED=sk-ant-other-secret-12345\n" +
		"-PLAIN=old\n+PLAIN=new\n"
	if revealed.String() != wantRevealed {
		t.Errorf("revealed diff = %q, want %q", revealed.String(), wantRevealed)
	}
}

// TestDiffUndecryptable: a value that stayed unread carries the reason in
// place of its value, as show does, so the ciphertext never passes for a
// value. Two sides holding the same unread ciphertext agree and print
// nothing.
func TestDiffUndecryptable(t *testing.T) {
	a := EnvListing{
		Env:           map[string]string{"KEY": "ciphertext", "SAME": "x"},
		Undecryptable: map[string]string{"KEY": "no key", "SAME": "no key"},
	}
	b := EnvListing{
		Env:           map[string]string{"KEY": "plain", "SAME": "x"},
		Undecryptable: map[string]string{"SAME": "no key"},
	}
	var out bytes.Buffer
	if err := Diff(&out, a, b, EnvOptions{}); err != nil {
		t.Fatalf("Diff: %v", err)
	}
	want := "-KEY=(cannot decrypt: no key)\n+KEY=plain\n"
	if out.String() != want {
		t.Errorf("Diff = %q, want %q", out.String(), want)
	}
}

// TestDiffEscapesData: a key or value holding a control character is
// escaped, so a value read from a config file cannot drive the terminal.
func TestDiffEscapesData(t *testing.T) {
	a := EnvListing{Env: map[string]string{"K\x07X": "a\x1b[31mb"}}
	b := EnvListing{Env: map[string]string{"K\x07X": "c"}}
	var out bytes.Buffer
	if err := Diff(&out, a, b, EnvOptions{}); err != nil {
		t.Fatalf("Diff: %v", err)
	}
	want := `-K\x07X=a\x1b[31mb` + "\n+K\\x07X=c\n"
	if out.String() != want {
		t.Errorf("Diff = %q, want %q", out.String(), want)
	}
}

// TestDiffColorEscapesDataNotStyling pins the styling of a colored diff and
// the order it wraps the escapes in: the key is bold and the control
// characters that came from the data never reach the terminal.
func TestDiffColorEscapesDataNotStyling(t *testing.T) {
	a := EnvListing{Env: map[string]string{"FOO": "bar\x1b]0;PWNED\x07"}}
	b := EnvListing{Env: map[string]string{"FOO": "next"}}

	var colored bytes.Buffer
	if err := Diff(&colored, a, b, EnvOptions{Color: true}); err != nil {
		t.Fatalf("Diff: %v", err)
	}
	s := colored.String()
	if !strings.Contains(s, "-\x1b[1mFOO\x1b[m=bar\\x1b]0;PWNED\\x07") {
		t.Errorf("colored row must style the key and escape the value:\n%q", s)
	}
	if strings.Contains(s, "\x1b]0;PWNED") {
		t.Errorf("the value's ESC sequence reached the terminal:\n%q", s)
	}

	var plain bytes.Buffer
	if err := Diff(&plain, a, b, EnvOptions{}); err != nil {
		t.Fatalf("Diff: %v", err)
	}
	if strings.Contains(plain.String(), "\x1b") {
		t.Errorf("uncolored diff must carry no styling:\n%q", plain.String())
	}
}

// TestDiffJSON pins the machine shape: the two profile labels, the keys only
// one side sets, and the keys both set to different values with each side's
// value; agreements are absent. Values are masked like the text listing
// unless opts.Unmasked is set.
func TestDiffJSON(t *testing.T) {
	a := EnvListing{
		Profile: "base",
		Env:     map[string]string{"SAME": "same", "SHARED": "old", "ONLY_A": "a", "TOKEN": "sk-ant-secret-1234567890"},
		Marked:  map[string]bool{"TOKEN": true},
	}
	b := EnvListing{
		Profile: "prod",
		Env:     map[string]string{"SAME": "same", "SHARED": "new", "ONLY_B": "b", "TOKEN": "sk-ant-other-secret-12345"},
		Marked:  map[string]bool{"TOKEN": true},
	}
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

	var masked bytes.Buffer
	if err := DiffJSON(&masked, a, b, EnvOptions{}); err != nil {
		t.Fatalf("DiffJSON: %v", err)
	}
	if err := json.Unmarshal(masked.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, masked.String())
	}
	if got.A != "base" || got.B != "prod" {
		t.Errorf("labels = %q, %q; want base, prod", got.A, got.B)
	}
	if !reflect.DeepEqual(got.OnlyInA, map[string]string{"ONLY_A": "a"}) {
		t.Errorf("only_in_a = %v, want ONLY_A=a", got.OnlyInA)
	}
	if !reflect.DeepEqual(got.OnlyInB, map[string]string{"ONLY_B": "b"}) {
		t.Errorf("only_in_b = %v, want ONLY_B=b", got.OnlyInB)
	}
	wantChanged := map[string]pair{
		"SHARED": {"old", "new"},
		"TOKEN":  {"sk-a…(len=24)", "sk-a…(len=25)"},
	}
	if !reflect.DeepEqual(got.Changed, wantChanged) {
		t.Errorf("changed = %v, want %v", got.Changed, wantChanged)
	}
	if strings.Contains(masked.String(), "secret-1234567890") {
		t.Errorf("JSON leaked the marked value:\n%s", masked.String())
	}

	got.Changed = nil
	var revealed bytes.Buffer
	if err := DiffJSON(&revealed, a, b, EnvOptions{Unmasked: true}); err != nil {
		t.Fatalf("DiffJSON: %v", err)
	}
	if err := json.Unmarshal(revealed.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, revealed.String())
	}
	wantRevealed := map[string]pair{
		"SHARED": {"old", "new"},
		"TOKEN":  {"sk-ant-secret-1234567890", "sk-ant-other-secret-12345"},
	}
	if !reflect.DeepEqual(got.Changed, wantRevealed) {
		t.Errorf("revealed changed = %v, want %v", got.Changed, wantRevealed)
	}
}

// TestDiffJSONIdentical: compositions that agree carry their labels alone —
// the three difference maps are omitted, not empty or null.
func TestDiffJSONIdentical(t *testing.T) {
	env := map[string]string{"A": "1"}
	var out bytes.Buffer
	if err := DiffJSON(&out, EnvListing{Profile: "p", Env: env}, EnvListing{Profile: "q", Env: env}, EnvOptions{}); err != nil {
		t.Fatalf("DiffJSON: %v", err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out.String())
	}
	if len(got) != 2 || string(got["a"]) != `"p"` || string(got["b"]) != `"q"` {
		t.Errorf("identical JSON = %s, want only the two labels", out.String())
	}
}
