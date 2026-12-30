package render

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
)

func TestEnvMasking(t *testing.T) {
	env := map[string]string{
		"API_KEY":         "sk-ant-secret-1234567890",
		"ANTHROPIC_MODEL": "claude-sonnet-5",
	}
	chain := []string{"anth"}

	// a bare name masks nothing: API_KEY prints in clear beside MODEL.
	var unmarked bytes.Buffer
	if err := Env(&unmarked, EnvListing{Env: env, Chain: chain}, EnvOptions{}); err != nil {
		t.Fatalf("Env: %v", err)
	}
	if !strings.Contains(unmarked.String(), "API_KEY=sk-ant-secret-1234567890") {
		t.Errorf("unmarked output must print the value in clear:\n%s", unmarked.String())
	}
	if !strings.Contains(unmarked.String(), "ANTHROPIC_MODEL=claude-sonnet-5") {
		t.Errorf("unmarked output missing plaintext model:\n%s", unmarked.String())
	}

	// the same key marked masks, MODEL stays readable.
	marked := map[string]bool{"API_KEY": true}
	var masked bytes.Buffer
	if err := Env(&masked, EnvListing{Env: env, Chain: chain, Marked: marked}, EnvOptions{}); err != nil {
		t.Fatalf("Env: %v", err)
	}
	if !strings.Contains(masked.String(), "len=24") {
		t.Errorf("masked output missing redaction:\n%s", masked.String())
	}
	if !strings.Contains(masked.String(), "ANTHROPIC_MODEL=claude-sonnet-5") {
		t.Errorf("masked output missing plaintext model:\n%s", masked.String())
	}
}

// TestEnvMarkedAnnotation pins the secret-mark rendering: a marked value
// masks whatever its name looks like, and a marked row still holding plaintext
// carries a note saying so. Once the value is ciphertext at rest the note goes
// away — the promise is kept and there is nothing to flag.
func TestEnvMarkedAnnotation(t *testing.T) {
	env := map[string]string{"PROJECT_PATH": "/home/anna"}
	chain := []string{"dev"}
	sources := map[string]config.Source{"PROJECT_PATH": {Profile: "dev", Layer: "local"}}
	marked := map[string]bool{"PROJECT_PATH": true}

	var out bytes.Buffer
	if err := Env(&out, EnvListing{Env: env, Chain: chain, Sources: sources, Marked: marked}, EnvOptions{}); err != nil {
		t.Fatalf("Env: %v", err)
	}
	s := out.String()
	if strings.Contains(s, "/home/anna") {
		t.Errorf("marked value leaked:\n%s", s)
	}
	if !strings.Contains(s, "# from dev (local) ~ marked, not encrypted") {
		t.Errorf("plaintext secret missing its annotation:\n%s", s)
	}

	var enc bytes.Buffer
	if err := Env(&enc, EnvListing{Env: env, Chain: chain, Sources: sources, Marked: marked, Encrypted: map[string]bool{"PROJECT_PATH": true}}, EnvOptions{}); err != nil {
		t.Fatalf("Env: %v", err)
	}
	es := enc.String()
	if strings.Contains(es, "/home/anna") {
		t.Errorf("marked encrypted value leaked:\n%s", es)
	}
	if strings.Contains(es, "marked, not encrypted") {
		t.Errorf("encrypted secret kept the plaintext annotation:\n%s", es)
	}

	// Without provenance the note rides the plain line, so the flag never
	// depends on the per-key source being known.
	var bare bytes.Buffer
	if err := Env(&bare, EnvListing{Env: env, Chain: chain, Marked: marked}, EnvOptions{}); err != nil {
		t.Fatalf("Env: %v", err)
	}
	if bs := bare.String(); !strings.Contains(bs, "~ marked, not encrypted") {
		t.Errorf("sourceless plaintext secret missing its annotation:\n%s", bs)
	}
}

// TestEnvJSON pins the JSON shape of a composition: an unmarked value whose
// name only sounds secret prints in clear, because the name never decides
// masking.
func TestEnvJSON(t *testing.T) {
	env := map[string]string{
		"API_KEY":         "sk-ant-secret-1234567890",
		"ANTHROPIC_MODEL": "claude-sonnet-5",
	}
	chain := []string{"anth"}

	var out bytes.Buffer
	if err := EnvJSON(&out, EnvListing{Profile: "anth", Chain: chain, Env: env}, EnvOptions{}); err != nil {
		t.Fatalf("EnvJSON: %v", err)
	}
	var got showJSON
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out.String())
	}
	if got.Profile != "anth" {
		t.Errorf("profile = %q, want anth", got.Profile)
	}
	if !reflect.DeepEqual(got.Chain, chain) {
		t.Errorf("chain = %v, want %v", got.Chain, chain)
	}
	if got.Env["ANTHROPIC_MODEL"] != "claude-sonnet-5" {
		t.Errorf("plain value = %q, want claude-sonnet-5", got.Env["ANTHROPIC_MODEL"])
	}
	if got.Env["API_KEY"] != "sk-ant-secret-1234567890" {
		t.Error("an unmarked value must print in clear whatever its name is")
	}
}

// TestEnvJSONMasksLikeText pins the JSON masking rule: a value the text
// listing masks — marked with ~, ciphertext at rest, or credentials inside a
// URL — is printed with the same mask in JSON too, and EnvOptions.Unmasked
// (the --no-mask flag) reveals it. The other values, and the provenance, ride
// along unchanged.
func TestEnvJSONMasksLikeText(t *testing.T) {
	env := map[string]string{
		"MARKED": "sk-ant-secret-1234567890",
		"SHORT":  "abc",
		"CIPHER": "enc:v4:secretcipher",
		"DB_URL": "postgres://user:pass@host/db",
		"PLAIN":  "visible",
	}
	sources := map[string]config.Source{"MARKED": {Profile: "dev", Layer: config.LayerLocal}}
	l := EnvListing{
		Profile:   "dev",
		Chain:     []string{"dev"},
		Env:       env,
		Sources:   sources,
		Marked:    map[string]bool{"MARKED": true, "SHORT": true},
		Encrypted: map[string]bool{"CIPHER": true},
	}

	var out bytes.Buffer
	if err := EnvJSON(&out, l, EnvOptions{}); err != nil {
		t.Fatalf("EnvJSON: %v", err)
	}
	var got showJSON
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out.String())
	}
	want := map[string]string{
		"MARKED": "sk-a…(len=24)",
		"SHORT":  "(len=3)",
		"CIPHER": "enc:…(len=19)",
		"DB_URL": "post…(len=28)",
		"PLAIN":  "visible",
	}
	if !reflect.DeepEqual(got.Env, want) {
		t.Errorf("masked JSON env = %v, want %v", got.Env, want)
	}
	for _, secret := range []string{"sk-ant-secret-1234567890", "enc:v4:secretcipher", "postgres://user:pass@host/db"} {
		if strings.Contains(out.String(), secret) {
			t.Errorf("JSON leaked %q:\n%s", secret, out.String())
		}
	}
	if got.Sources["MARKED"] != sources["MARKED"] {
		t.Errorf("sources = %v, want provenance untouched", got.Sources)
	}

	var revealed bytes.Buffer
	if err := EnvJSON(&revealed, l, EnvOptions{Unmasked: true}); err != nil {
		t.Fatalf("EnvJSON unmasked: %v", err)
	}
	var open showJSON
	if err := json.Unmarshal(revealed.Bytes(), &open); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, revealed.String())
	}
	if !reflect.DeepEqual(open.Env, env) {
		t.Errorf("unmasked JSON env = %v, want the real values %v", open.Env, env)
	}
}

// TestEnvJSONEmptyEnv pins the payload's empty shape: a listing with no values
// keeps env as it came — null when there is no map — whether masked or not.
func TestEnvJSONEmptyEnv(t *testing.T) {
	for _, opts := range []EnvOptions{{}, {Unmasked: true}} {
		var out bytes.Buffer
		if err := EnvJSON(&out, EnvListing{Profile: "p", Chain: []string{"p"}}, opts); err != nil {
			t.Fatalf("EnvJSON: %v", err)
		}
		if !strings.Contains(out.String(), `"env": null`) {
			t.Errorf("empty env with %+v = %s, want null", opts, out.String())
		}
	}
}

// TestEnvProvenance pins the per-key source annotation: text output marks
// the defining profile and layer, and JSON carries a structured sources map.
func TestEnvProvenance(t *testing.T) {
	env := map[string]string{
		"API_KEY":         "sk-ant-secret",
		"ANTHROPIC_MODEL": "claude-sonnet-5",
	}
	chain := []string{"dev", "anth"}
	sources := map[string]config.Source{
		"API_KEY":         {Profile: "dev", Layer: "local"},
		"ANTHROPIC_MODEL": {Profile: "anth", Layer: "global"},
	}

	var out bytes.Buffer
	if err := Env(&out, EnvListing{Env: env, Chain: chain, Sources: sources}, EnvOptions{}); err != nil {
		t.Fatalf("Env: %v", err)
	}
	s := out.String()
	if !strings.Contains(s, "ANTHROPIC_MODEL=claude-sonnet-5  # from anth (global)") {
		t.Errorf("text output missing global-source annotation:\n%s", s)
	}
	if !strings.Contains(s, "# from dev (local)") {
		t.Errorf("text output missing local-source annotation:\n%s", s)
	}
	if !strings.Contains(s, "# profile: dev → anth") {
		t.Errorf("chain header lost:\n%s", s)
	}

	var jout bytes.Buffer
	if err := EnvJSON(&jout, EnvListing{Profile: "dev", Chain: chain, Env: env, Sources: sources}, EnvOptions{}); err != nil {
		t.Fatalf("EnvJSON: %v", err)
	}
	var got showJSON
	if err := json.Unmarshal(jout.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, jout.String())
	}
	if got.Sources["API_KEY"] != sources["API_KEY"] {
		t.Errorf("JSON source API_KEY = %+v, want %+v", got.Sources["API_KEY"], sources["API_KEY"])
	}
	if got.Sources["ANTHROPIC_MODEL"].Layer != "global" {
		t.Errorf("JSON source ANTHROPIC_MODEL = %+v, want global", got.Sources["ANTHROPIC_MODEL"])
	}
}

// TestEnvFileLayerNamesTheFile pins the layer a provenance shows under --file:
// one file is the whole config, so a global-labeled entry presents as the file
// layer in both text and JSON, and a remote layer keeps its label.
func TestEnvFileLayerNamesTheFile(t *testing.T) {
	env := map[string]string{"A": "1", "B": "2"}
	sources := map[string]config.Source{
		"A": {Profile: "p", Layer: config.LayerGlobal},
		"B": {Profile: "q", Layer: "remote:r"},
	}
	var out bytes.Buffer
	if err := Env(&out, EnvListing{Env: env, Chain: []string{"p"}, Sources: sources}, EnvOptions{File: true}); err != nil {
		t.Fatalf("Env: %v", err)
	}
	s := out.String()
	if !strings.Contains(s, "# from p (file)") || !strings.Contains(s, "# from q (remote:r)") {
		t.Errorf("under --file a global source must present as the file layer:\n%s", s)
	}

	var jout bytes.Buffer
	if err := EnvJSON(&jout, EnvListing{Profile: "p", Chain: []string{"p"}, Env: env, Sources: sources}, EnvOptions{File: true}); err != nil {
		t.Fatalf("EnvJSON: %v", err)
	}
	var got showJSON
	if err := json.Unmarshal(jout.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, jout.String())
	}
	if got.Sources["A"].Layer != config.LayerFile || got.Sources["B"].Layer != "remote:r" {
		t.Errorf("JSON sources under --file = %+v, want A on file and B on remote:r", got.Sources)
	}

	var plain bytes.Buffer
	if err := Env(&plain, EnvListing{Env: env, Chain: []string{"p"}, Sources: sources}, EnvOptions{}); err != nil {
		t.Fatalf("Env: %v", err)
	}
	if !strings.Contains(plain.String(), "# from p (global)") {
		t.Errorf("without --file the global label must stand:\n%s", plain.String())
	}
}

// TestEnvUnsets pins the tombstone rows: text output interleaves a
// comment line naming the unsetting profile, and JSON carries a structured
// unsets map mirroring sources.
func TestEnvUnsets(t *testing.T) {
	env := map[string]string{"API_KEY": "sk-ant-secret", "PORT": "8080"}
	chain := []string{"prod", "base"}
	sources := map[string]config.Source{"PORT": {Profile: "base", Layer: "global"}}
	unsets := map[string]config.Source{
		"TRACE": {Profile: "prod", Layer: "local"},
	}

	var out bytes.Buffer
	if err := Env(&out, EnvListing{Env: env, Chain: chain, Sources: sources, Unsets: unsets}, EnvOptions{}); err != nil {
		t.Fatalf("Env: %v", err)
	}
	s := out.String()
	if !strings.Contains(s, "# TRACE — unset by \"prod\"") {
		t.Errorf("text output missing TRACE tombstone row:\n%s", s)
	}
	if !strings.Contains(s, "API_KEY=sk-a") {
		t.Errorf("text output lost the masked live key:\n%s", s)
	}
	if !strings.Contains(s, "PORT=8080") {
		t.Errorf("text output lost the live key:\n%s", s)
	}

	var jout bytes.Buffer
	if err := EnvJSON(&jout, EnvListing{Profile: "prod", Chain: chain, Env: env, Sources: sources, Unsets: unsets}, EnvOptions{}); err != nil {
		t.Fatalf("EnvJSON: %v", err)
	}
	var got showJSON
	if err := json.Unmarshal(jout.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, jout.String())
	}
	if got.Unsets["API_KEY"] != unsets["API_KEY"] {
		t.Errorf("JSON unsets API_KEY = %+v, want %+v", got.Unsets["API_KEY"], unsets["API_KEY"])
	}
	if got.Unsets["TRACE"].Profile != "prod" {
		t.Errorf("JSON unsets TRACE = %+v, want prod", got.Unsets["TRACE"])
	}
}

// TestEnvJSONOmitsEmptyUnsets pins the additive contract: a profile with
// no unsets produces no "unsets" key at all, so existing JSON consumers see
// byte-identical output.
func TestEnvJSONOmitsEmptyUnsets(t *testing.T) {
	var out bytes.Buffer
	if err := EnvJSON(&out, EnvListing{Profile: "p", Chain: []string{"p"}, Env: map[string]string{"A": "1"}}, EnvOptions{}); err != nil {
		t.Fatalf("EnvJSON: %v", err)
	}
	if strings.Contains(out.String(), "unsets") {
		t.Errorf("empty unsets must not appear in JSON:\n%s", out.String())
	}
}

// TestEnvLiveBeatsTombstone pins the overlap contract: a key both live
// and unset (a Resolved invariant violation) renders exactly one row — the
// live one — instead of hiding the value behind a tombstone.
func TestEnvLiveBeatsTombstone(t *testing.T) {
	env := map[string]string{"SECRET": "real-value"}
	unsets := map[string]config.Source{"SECRET": {Profile: "prod", Layer: "global"}}
	var out bytes.Buffer
	if err := Env(&out, EnvListing{Env: env, Chain: []string{"p"}, Unsets: unsets}, EnvOptions{Unmasked: true}); err != nil {
		t.Fatalf("Env: %v", err)
	}
	s := out.String()
	if n := strings.Count(s, "SECRET"); n != 1 {
		t.Errorf("SECRET rendered %d times, want 1:\n%s", n, s)
	}
	if !strings.Contains(s, "SECRET=real-value") {
		t.Errorf("live value hidden by tombstone:\n%s", s)
	}
	if strings.Contains(s, "unset by") {
		t.Errorf("tombstone survived a live key:\n%s", s)
	}
}

// TestEnvColor pins the styling contract of the colored text output:
// keys are bold, every comment (header, provenance suffix, tombstone rows, the
// marked-but-plaintext note) is dim, and values stay plain so they read and
// copy cleanly.
// TestEnvEscapesControlCharacters pins the text listing against data that
// carries terminal control: a double-quoted YAML scalar can spell ESC, BEL and
// the bidi overrides, so a value written in a config file must reach the
// terminal as its escapes, never as bytes the terminal acts on. The row stays
// one line: the escapes are what keeps a value with a newline from starting a
// line of its own.
func TestEnvEscapesControlCharacters(t *testing.T) {
	env := map[string]string{
		"FOO":       "bar\x1b]0;PWNED\x07",
		"BIDI":      "a\u202eb",
		"MULTILINE": "one\ntwo\tthree",
		"K\x1b[31m": "v",
	}
	sources := map[string]config.Source{"FOO": {Profile: "p\x1b[2J", Layer: config.LayerLocal}}
	unsets := map[string]config.Source{"GONE\x07": {Profile: "p", Layer: config.LayerLocal}}

	var out bytes.Buffer
	if err := Env(&out, EnvListing{
		Env:     env,
		Chain:   []string{"a\x1b[2Jb"},
		Sources: sources,
		Unsets:  unsets,
	}, EnvOptions{Unmasked: true}); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	if strings.ContainsAny(s, "\x1b\x07") || strings.ContainsRune(s, '\u202e') {
		t.Fatalf("text listing hands control characters to the terminal: %q", s)
	}
	for _, want := range []string{
		"# profile: a\\x1b[2Jb",
		"FOO=bar\\x1b]0;PWNED\\x07  # from p\\x1b[2J (local)",
		"BIDI=a\\u202eb",
		"MULTILINE=one\\x0atwo\\x09three",
		"K\\x1b[31m=v",
		`# GONE\x07 — unset by "p"`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("escaped row missing: want %q in:\n%s", want, s)
		}
	}
}

// TestEnvEscapesWhatMaskingKeeps pins the order of the two: a marked value is
// masked first, from the bytes the file holds, and what the mask reveals of it
// is escaped like any other value. An unreadable value's reason is escaped too.
func TestEnvEscapesWhatMaskingKeeps(t *testing.T) {
	env := map[string]string{
		"SEC": "\x1b[31msecret-value",
		"UNR": "ciphertext",
	}
	var out bytes.Buffer
	if err := Env(&out, EnvListing{
		Env:           env,
		Chain:         []string{"p"},
		Marked:        map[string]bool{"SEC": true},
		Undecryptable: map[string]string{"UNR": "wrong key\x1b]0;PWNED\x07"},
	}, EnvOptions{}); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	if strings.ContainsAny(s, "\x1b\x07") {
		t.Fatalf("masked or unreadable row hands control characters to the terminal: %q", s)
	}
	if !strings.Contains(s, "SEC=\\x1b[31…(len=17)") {
		t.Errorf("masked prefix of a value with ESC must be escaped:\n%s", s)
	}
	if !strings.Contains(s, "UNR=(cannot decrypt: wrong key\\x1b]0;PWNED\\x07)") {
		t.Errorf("the reason a value stayed unread must be escaped:\n%s", s)
	}
}

// TestEnvColorEscapesDataNotStyling pins that the escapes go into the data
// before the styling wraps it: the row's own bold and dim codes still reach a
// terminal, while the ESC that came from a value never does.
func TestEnvColorEscapesDataNotStyling(t *testing.T) {
	var out bytes.Buffer
	if err := Env(&out, EnvListing{
		Env:   map[string]string{"FOO": "bar\x1b]0;PWNED\x07"},
		Chain: []string{"p"},
	}, EnvOptions{Unmasked: true, Color: true}); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	if !strings.Contains(s, "\x1b[1mFOO\x1b[m=bar\\x1b]0;PWNED\\x07") {
		t.Errorf("colored row must style the key and escape the value:\n%q", s)
	}
	if strings.Contains(s, "\x1b]0;PWNED") {
		t.Errorf("the value's ESC sequence reached the terminal:\n%q", s)
	}
}

func TestEnvColor(t *testing.T) {
	const (
		ansiBold  = "\x1b[1m"
		ansiDim   = "\x1b[2m"
		ansiReset = "\x1b[m"
	)
	env := map[string]string{"API_KEY": "sk-ant-secret", "PROJECT_PATH": "/home/anna"}
	chain := []string{"dev", "anth"}
	sources := map[string]config.Source{
		"API_KEY":      {Profile: "dev", Layer: "local"},
		"PROJECT_PATH": {Profile: "dev", Layer: "local"},
	}
	unsets := map[string]config.Source{"LEGACY_URL": {Profile: "anth", Layer: "local"}}

	var out bytes.Buffer
	if err := Env(&out, EnvListing{
		Env:     env,
		Chain:   chain,
		Sources: sources,
		Unsets:  unsets,
		Marked:  map[string]bool{"PROJECT_PATH": true},
	}, EnvOptions{Unmasked: true, Color: true}); err != nil {
		t.Fatalf("Env: %v", err)
	}
	s := out.String()
	for name, want := range map[string]string{
		"header":      ansiDim + "# profile: dev → anth" + ansiReset,
		"live row":    ansiBold + "API_KEY" + ansiReset + "=sk-ant-secret  " + ansiDim + "# from dev (local)" + ansiReset,
		"tombstone":   ansiDim + `# LEGACY_URL — unset by "anth"` + ansiReset,
		"marked note": ansiBold + "PROJECT_PATH" + ansiReset + "=/home/anna  " + ansiDim + "# from dev (local) ~ marked, not encrypted" + ansiReset,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("colored output missing %s row:\nwant %q\ngot  %q", name, want, s)
		}
	}
}

// TestSelectKeepsTheChosenKeys pins the key filter: a selected key keeps its
// value and the copy it came from, a selected unset keeps its tombstone, and
// everything about the keys that were not asked for — the value, the source,
// the unset, the mark, the encryption state, the unreadable report — is gone,
// so a listing filtered to one key says nothing about the others.
func TestSelectKeepsTheChosenKeys(t *testing.T) {
	l := EnvListing{
		Profile: "work",
		Chain:   []string{"work", "base"},
		Env:     map[string]string{"API_KEY": "secret-value-1234", "PORT": "8080", "DEBUG": "1"},
		Sources: map[string]config.Source{
			"API_KEY": {Profile: "work", Layer: config.LayerLocal},
			"PORT":    {Profile: "base", Layer: config.LayerGlobal},
			"DEBUG":   {Profile: "base", Layer: config.LayerGlobal},
		},
		Unsets:        map[string]config.Source{"TRACE": {Profile: "work", Layer: config.LayerLocal}, "GONE": {Profile: "work", Layer: config.LayerLocal}},
		Marked:        map[string]bool{"API_KEY": true, "PORT": true, "DEBUG": true},
		Encrypted:     map[string]bool{"API_KEY": true, "DEBUG": true},
		Derived:       map[string]bool{"PORT": true, "DEBUG": true},
		Undecryptable: map[string]string{"API_KEY": "wrong key (remote)", "DEBUG": "no key"},
	}

	got, err := Select(l, []string{"PORT", "TRACE"})
	if err != nil {
		t.Fatalf("Select: %v", err)
	}
	if !reflect.DeepEqual(got.Env, map[string]string{"PORT": "8080"}) {
		t.Errorf("env = %v, want only PORT", got.Env)
	}
	if !reflect.DeepEqual(got.Sources, map[string]config.Source{"PORT": {Profile: "base", Layer: config.LayerGlobal}}) {
		t.Errorf("sources = %v, want only PORT's", got.Sources)
	}
	if !reflect.DeepEqual(got.Unsets, map[string]config.Source{"TRACE": {Profile: "work", Layer: config.LayerLocal}}) {
		t.Errorf("unsets = %v, want only TRACE", got.Unsets)
	}
	if !reflect.DeepEqual(got.Marked, map[string]bool{"PORT": true}) {
		t.Errorf("marked = %v, want only PORT", got.Marked)
	}
	if !reflect.DeepEqual(got.Derived, map[string]bool{"PORT": true}) {
		t.Error("derived mask must follow the selected keys")
	}
	if len(got.Encrypted) != 0 {
		t.Errorf("encrypted = %v, want none of the unselected keys", got.Encrypted)
	}
	if len(got.Undecryptable) != 0 {
		t.Errorf("undecryptable = %v, want none of the unselected keys", got.Undecryptable)
	}
	if got.Profile != l.Profile || !reflect.DeepEqual(got.Chain, l.Chain) {
		t.Errorf("profile/chain = %q/%v, want the composition unchanged", got.Profile, got.Chain)
	}

	// An empty filter keeps the listing as it was.
	same, err := Select(l, nil)
	if err != nil || !reflect.DeepEqual(same, l) {
		t.Errorf("Select with no key = %+v, %v; want the listing itself", same, err)
	}
}

// TestSelectJSON pins what a filtered JSON listing carries: the env, sources,
// unsets and the undecryptable report of the chosen keys, under the label and
// chain of the whole composition, and the same for the text listing.
func TestSelectJSON(t *testing.T) {
	l := EnvListing{
		Profile: "work",
		Chain:   []string{"work", "base"},
		Env:     map[string]string{"API_KEY": "secret-value-1234", "PORT": "8080"},
		Sources: map[string]config.Source{
			"API_KEY": {Profile: "work", Layer: config.LayerLocal},
			"PORT":    {Profile: "base", Layer: config.LayerGlobal},
		},
		Unsets: map[string]config.Source{"TRACE": {Profile: "work", Layer: config.LayerLocal}},
	}
	got, err := Select(l, []string{"API_KEY"})
	if err != nil {
		t.Fatal(err)
	}
	var jout bytes.Buffer
	if err := EnvJSON(&jout, got, EnvOptions{}); err != nil {
		t.Fatalf("EnvJSON: %v", err)
	}
	var doc showJSON
	if err := json.Unmarshal(jout.Bytes(), &doc); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, jout.String())
	}
	if !reflect.DeepEqual(doc.Env, map[string]string{"API_KEY": "secret-value-1234"}) {
		t.Errorf("JSON env = %v, want only API_KEY", doc.Env)
	}
	if len(doc.Sources) != 1 || len(doc.Unsets) != 0 {
		t.Errorf("JSON sources/unsets = %v/%v, want only API_KEY's source", doc.Sources, doc.Unsets)
	}
	if doc.Profile != "work" || !reflect.DeepEqual(doc.Chain, []string{"work", "base"}) {
		t.Errorf("JSON profile/chain = %q/%v, want the composition unchanged", doc.Profile, doc.Chain)
	}

	var out bytes.Buffer
	if err := Env(&out, got, EnvOptions{}); err != nil {
		t.Fatalf("Env: %v", err)
	}
	if strings.Contains(out.String(), "PORT") || strings.Contains(out.String(), "TRACE") {
		t.Errorf("text listing shows a key that was not asked for:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "API_KEY=secret-value-1234") {
		t.Errorf("text listing lost the chosen key:\n%s", out.String())
	}
}

// TestSelectRefusesAnUnknownKey pins the refusal of a key the profile neither
// sets nor unsets: the class of a config problem, the fact naming the key and
// the profile, and the next step a near miss or the list of keys there are —
// the same two steps a mistyped profile name gets.
func TestSelectRefusesAnUnknownKey(t *testing.T) {
	l := EnvListing{
		Profile: "work",
		Env:     map[string]string{"API_KEY": "v", "PORT": "8080"},
		Unsets:  map[string]config.Source{"TRACE": {Profile: "work", Layer: config.LayerLocal}},
	}
	for _, c := range []struct {
		name string
		only []string
		fact string
		hint string
	}{
		{"a transposed name", []string{"API_KYE"}, `key "API_KYE" not found in profile "work"`, `did you mean "API_KEY"?`},
		{"a shared prefix", []string{"API"}, `key "API" not found in profile "work"`, `did you mean "API_KEY"?`},
		{"nothing close", []string{"ZZZ"}, `key "ZZZ" not found in profile "work"`, "available: API_KEY, PORT, TRACE"},
		{"the second name of the list", []string{"API_KEY", "NOPE"}, `key "NOPE" not found in profile "work"`, "available: API_KEY, PORT, TRACE"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := Select(l, c.only)
			var coded *apperr.Error
			if !errors.As(err, &coded) || coded.Code != apperr.Config {
				t.Fatalf("Select(%v) must refuse with the class of a config problem, got %v", c.only, err)
			}
			if err.Error() != c.fact {
				t.Errorf("fact = %q, want %q", err.Error(), c.fact)
			}
			if coded.Hint.Text != c.hint {
				t.Errorf("hint = %q, want %q", coded.Hint.Text, c.hint)
			}
		})
	}

	// An unset key is a key of the profile: selecting it shows its tombstone.
	if got, err := Select(l, []string{"TRACE"}); err != nil || len(got.Env) != 0 || len(got.Unsets) != 1 {
		t.Errorf("Select(TRACE) = %+v, %v; want the tombstone alone", got, err)
	}
}

// TestSelectUnknownKeyWithoutAList pins the hint for a profile with too many
// keys to list: a name nothing is close to stays a bare refusal, since the
// list would be noise.
func TestSelectUnknownKeyWithoutAList(t *testing.T) {
	env := map[string]string{}
	for i := range maxListedKeys + 1 {
		env[fmt.Sprintf("KEY_%02d", i)] = "v"
	}
	_, err := Select(EnvListing{Profile: "work", Env: env}, []string{"ZZZZZZ"})
	var coded *apperr.Error
	if !errors.As(err, &coded) || coded.Code != apperr.Config {
		t.Fatalf("got %v, want a config-class refusal", err)
	}
	if !coded.Hint.IsZero() {
		t.Errorf("hint = %+v, want none for a list longer than %d", coded.Hint, maxListedKeys)
	}
}

// TestEnvKeysOnlyPrintsTheNames pins the names-only listing: the live keys in
// sort order, one name per line, no header, no values, no tombstones, and a
// name that carries control characters escaped like anywhere else.
func TestEnvKeysOnlyPrintsTheNames(t *testing.T) {
	l := EnvListing{
		Profile: "work",
		Chain:   []string{"work", "base"},
		Env:     map[string]string{"B\x07": "2", "API_KEY": "secret-value-1234", "A": "1"},
		Unsets:  map[string]config.Source{"TRACE": {Profile: "work", Layer: config.LayerLocal}},
	}
	var out bytes.Buffer
	if err := Env(&out, l, EnvOptions{KeysOnly: true}); err != nil {
		t.Fatalf("Env: %v", err)
	}
	if got, want := out.String(), "A\nAPI_KEY\nB\\x07\n"; got != want {
		t.Errorf("keys-only listing = %q, want %q", got, want)
	}
}

func TestDerivedMaskNeverShowsPrefix(t *testing.T) {
	l := EnvListing{
		Env:     map[string]string{"DIRECT": "abcdefghijkl", "BOTH": "abcdefghijkl", "EMPTY": ""},
		Marked:  map[string]bool{"DIRECT": true, "BOTH": true},
		Derived: map[string]bool{"BOTH": true, "EMPTY": true},
	}
	for key, want := range map[string]string{"DIRECT": "abcd…(len=12)", "BOTH": "(len=12)", "EMPTY": ""} {
		if l.maskedValue(key) != want {
			t.Errorf("incorrect mask for %s", key)
		}
	}
}
