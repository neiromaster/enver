package render

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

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

// TestEnvJSON pins the JSON contract: machine-readable output is always
// unmasked. Text masking is for human eyes; a consumer piping JSON to a tool
// needs the real values, and --no-mask stays a text-output concern.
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
		t.Error("JSON must always carry the full secret value")
	}
	if strings.Contains(out.String(), "len=") {
		t.Errorf("JSON must not contain masking hints:\n%s", out.String())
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
