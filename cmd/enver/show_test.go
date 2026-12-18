package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/render"
	"github.com/neiromaster/enver/internal/store"
	"github.com/spf13/cobra"
)

func TestPrintEnvMasking(t *testing.T) {
	en := newCLI()
	env := map[string]string{
		"API_KEY":         "sk-ant-secret-1234567890",
		"ANTHROPIC_MODEL": "claude-sonnet-5",
	}
	chain := []string{"anth"}

	// a bare name masks nothing: API_KEY prints in clear beside MODEL.
	var unmarked bytes.Buffer
	if err := printEnv(en.wsOf(nil), &unmarked, env, chain, nil, nil, envRender{}); err != nil {
		t.Fatalf("printEnv: %v", err)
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
	if err := printEnv(en.wsOf(nil), &masked, env, chain, nil, nil, envRender{marked: marked}); err != nil {
		t.Fatalf("printEnv: %v", err)
	}
	if !strings.Contains(masked.String(), "len=24") {
		t.Errorf("masked output missing redaction:\n%s", masked.String())
	}
	if !strings.Contains(masked.String(), "ANTHROPIC_MODEL=claude-sonnet-5") {
		t.Errorf("masked output missing plaintext model:\n%s", masked.String())
	}
}

// TestPrintEnvMarkedAnnotation pins the secret-mark rendering: a marked value
// masks whatever its name looks like, and a marked row still holding plaintext
// carries a note saying so. Once the value is ciphertext at rest the note goes
// away — the promise is kept and there is nothing to flag.
func TestPrintEnvMarkedAnnotation(t *testing.T) {
	en := newCLI()
	env := map[string]string{"PROJECT_PATH": "/home/anna"}
	chain := []string{"dev"}
	sources := map[string]config.Source{"PROJECT_PATH": {Profile: "dev", Layer: "local"}}
	marked := map[string]bool{"PROJECT_PATH": true}

	var out bytes.Buffer
	if err := printEnv(en.wsOf(nil), &out, env, chain, sources, nil, envRender{marked: marked}); err != nil {
		t.Fatalf("printEnv: %v", err)
	}
	s := out.String()
	if strings.Contains(s, "/home/anna") {
		t.Errorf("marked value leaked:\n%s", s)
	}
	if !strings.Contains(s, "# from dev (local) ~ marked, not encrypted") {
		t.Errorf("plaintext secret missing its annotation:\n%s", s)
	}

	var enc bytes.Buffer
	if err := printEnv(en.wsOf(nil), &enc, env, chain, sources, nil, envRender{marked: marked, encrypted: map[string]bool{"PROJECT_PATH": true}}); err != nil {
		t.Fatalf("printEnv: %v", err)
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
	if err := printEnv(en.wsOf(nil), &bare, env, chain, nil, nil, envRender{marked: marked}); err != nil {
		t.Fatalf("printEnv: %v", err)
	}
	if bs := bare.String(); !strings.Contains(bs, "~ marked, not encrypted") {
		t.Errorf("sourceless plaintext secret missing its annotation:\n%s", bs)
	}
}

// TestShowWiresSecretMarks pins the mark's trip from the YAML key to the text
// renderer: show resolves the profile itself, so the annotation only appears if
// the resolved marks reach printEnv.
func TestShowWiresSecretMarks(t *testing.T) {
	en := newCLI()
	dir := t.TempDir()
	globalPath := filepath.Join(dir, "global.yaml")
	writeDoc(t, globalPath, "profiles:\n  dev:\n    env:\n      ~PROJECT_PATH: /home/anna\n")
	out, err := en.runCommand(t, "--config", globalPath, "--chdir", dir, "show", "dev")
	if err != nil {
		t.Fatalf("show: %v", err)
	}
	if strings.Contains(out, "/home/anna") {
		t.Fatalf("show leaked the marked value: %q", out)
	}
	if !strings.Contains(out, "~ marked, not encrypted") {
		t.Fatalf("show lost the plaintext annotation: %q", out)
	}
}

// ciphertext encrypts value under a throwaway key so a fixture can carry an
// encrypted value no test key can read.
func ciphertext(t *testing.T, value string) string {
	t.Helper()
	salt := []byte("0123456789abcdef")
	key, err := crypto.DeriveKey("hunter2", salt, crypto.CurrentParams)
	if err != nil {
		t.Fatalf("derive: %v", err)
	}
	enc, err := crypto.EncryptValue(value, "K", key, salt, crypto.CurrentParams)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	return enc
}

// TestShowRefusesWithoutKey pins that both forms of show refuse the same way:
// a marked value that cannot be read is not a profile to show, so nothing
// reaches stdout, in text or as JSON, and the refusal says why and what to
// do next. Text used to print the profile with a note in place of the value;
// the note carried a command inside a line of content, and the exit code 0
// told a script that the profile was shown in full.
func TestShowRefusesWithoutKey(t *testing.T) {
	en := newCLI()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("ENVER_KEY", "")
	prevInteractive := en.interactive
	en.interactive = func() bool { return false }
	t.Cleanup(func() { en.interactive = prevInteractive })
	savedFormat, savedNoMask := en.showFormat, en.showNoMask
	t.Cleanup(func() { en.showFormat, en.showNoMask = savedFormat, savedNoMask })

	cfgPath := filepath.Join(dir, "config.yaml")
	writeDoc(t, cfgPath, fmt.Sprintf("profiles:\n  work:\n    env:\n      TOKEN: %s\n      PLAIN: kept\n", ciphertext(t, "secret")))

	for _, format := range []string{"text", "json"} {
		out, err := en.runCommand(t, "--config", cfgPath, "--chdir", dir, "show", "--format", format, "work")
		var coded *apperr.Error
		if !errors.As(err, &coded) || coded.Code != apperr.Key {
			t.Fatalf("%s show must refuse with the class of a key problem, got %v", format, err)
		}
		if !errors.Is(err, app.ErrNoKey) {
			t.Fatalf("%s show must report the key as missing, got %v", format, err)
		}
		if err.Error() != "no key found (encrypted: TOKEN)" {
			t.Fatalf("%s show: the fact must name the keys and carry no next step, got %q", format, err.Error())
		}
		if coded.Hint.Text != "enver keygen, or pass --key <file>, or set ENVER_KEY" {
			t.Fatalf("%s show: the next step must be carried apart from the fact, got %q", format, coded.Hint.Text)
		}
		if out != "" {
			t.Fatalf("%s show must print nothing on a refusal:\n%s", format, out)
		}
	}
}

// TestShowWrongKeyRemote pins the remote-provenance degradation end to end: a
// pulled remote's ciphertext the local key cannot read costs only its own key,
// so text reports it in place, JSON reports it as data with the ciphertext out
// of env, and the readable values still resolve.
func TestShowWrongKeyRemote(t *testing.T) {
	en := newCLI()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("ENVER_KEY", "")
	rs := store.DefaultRemotes()
	savedFormat := en.showFormat
	t.Cleanup(func() { en.showFormat = savedFormat })

	content := fmt.Sprintf("profiles:\n  app:\n    env:\n      REMOTE_TOKEN: %s\n      PLAIN: remote-value\n", ciphertext(t, "author-secret"))
	if err := config.WriteRemoteContent(rs, "llm", []byte(content)); err != nil {
		t.Fatalf("write remote content: %v", err)
	}
	if err := config.WriteRemoteState(rs, "llm", config.RemoteState{URL: "https://example.com/enver.yaml", PulledAt: time.Now()}); err != nil {
		t.Fatalf("write remote state: %v", err)
	}
	cfgPath := filepath.Join(dir, "config.yaml")
	writeDoc(t, cfgPath, "remotes:\n  llm:\n    url: https://example.com/enver.yaml\n")
	keyPath := filepath.Join(dir, "wrong-key")
	if err := store.GenerateKey(keyPath, true); err != nil {
		t.Fatalf("generate key: %v", err)
	}

	out, err := en.runCommand(t, "--config", cfgPath, "--key", keyPath, "--chdir", dir, "show", "llm/app")
	if err != nil {
		t.Fatalf("text show must report a remote wrong key instead of failing: %v", err)
	}
	if !strings.Contains(out, "REMOTE_TOKEN=(cannot decrypt: wrong key (remote))") {
		t.Fatalf("degraded note missing:\n%s", out)
	}
	if !strings.Contains(out, "PLAIN=remote-value") {
		t.Fatalf("readable remote value lost:\n%s", out)
	}
	if strings.Contains(out, "enc:v4:") {
		t.Fatalf("ciphertext reached the display:\n%s", out)
	}

	jout, err := en.runCommand(t, "--config", cfgPath, "--key", keyPath, "--chdir", dir, "show", "--format", "json", "llm/app")
	if err != nil {
		t.Fatalf("JSON show must report a remote wrong key instead of failing: %v", err)
	}
	var got showJSON
	if err := json.Unmarshal([]byte(jout), &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, jout)
	}
	if got.Undecryptable["REMOTE_TOKEN"] != "wrong key (remote)" {
		t.Fatalf("undecryptable report = %#v, want REMOTE_TOKEN with the remote wrong-key reason", got.Undecryptable)
	}
	if _, ok := got.Env["REMOTE_TOKEN"]; ok {
		t.Fatalf("env must not carry ciphertext for an unread key: %#v", got.Env)
	}
	if got.Env["PLAIN"] != "remote-value" {
		t.Fatalf("PLAIN = %q, want remote-value", got.Env["PLAIN"])
	}
	if strings.Contains(jout, "enc:v4:") {
		t.Fatalf("ciphertext reached the JSON output:\n%s", jout)
	}
}

// TestUnpulledRemoteReferenceNamesPull pins the actionable not-found the
// display and runner share: a name under a declared but unpulled record is a
// fetch away, so the refusal carries the pull as its next step, and the next
// step reproduces the flags of the invocation, so running it reads the same
// config file the refused command did. An undeclared prefix and a pulled record
// that simply lacks the profile keep the plain miss — no pull can fix either.
func TestUnpulledRemoteReferenceNamesPull(t *testing.T) {
	en := newCLI()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	rs := store.DefaultRemotes()
	cfgPath := filepath.Join(dir, "config.yaml")
	writeDoc(t, cfgPath, "remotes:\n  other:\n    url: https://example.com/other.yaml\n")
	// The fixture declares an unpulled record on purpose; keep its load advisory
	// out of the test log.
	prevWarnings := en.loadWarningsOut
	en.loadWarningsOut = io.Discard
	t.Cleanup(func() { en.loadWarningsOut = prevWarnings })
	// --chdir moves the process, and the first loop runs the command line
	// without the helper that puts it back.
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })

	pull := "enver pull --chdir " + render.Word(dir) + " --config " + render.Word(cfgPath) + " other"
	for _, c := range []struct {
		args []string
		cmd  *cobra.Command
		want string
	}{
		{[]string{"show", "other/base"}, en.showCmd, "enver: profile \"other/base\" not found\n  hint: " + pull + "\n"},
		// The refusal of the command that runs a child is printed under its name.
		{[]string{"x", "other/base", "--", "true"}, en.xCmd, "enver x: profile \"other/base\" not found\n  hint: " + pull + "\n"},
	} {
		en.rootCmd.SetArgs(append([]string{"--config", cfgPath, "--chdir", dir}, c.args...))
		err := en.rootCmd.Execute()
		if err == nil {
			t.Fatalf("%v resolved a profile no layer holds", c.args)
		}
		if got := failInto(en, err, c.cmd); got != c.want {
			t.Errorf("%v printed %q, want %q", c.args, got, c.want)
		}
	}
	for _, args := range [][]string{{"show", "nosuch/base"}, {"x", "nosuch/base", "--", "true"}} {
		_, err := en.runCommand(t, append([]string{"--config", cfgPath, "--chdir", dir}, args...)...)
		if err == nil || strings.Contains(err.Error(), "enver pull") {
			t.Errorf("%v: an undeclared prefix must keep the plain miss, got: %v", args, err)
		}
	}

	if err := config.WriteRemoteContent(rs, "other", []byte("profiles:\n  app:\n    env:\n      K: v\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := en.runCommand(t, "--config", cfgPath, "--chdir", dir, "show", "other/base"); err == nil || strings.Contains(err.Error(), "enver pull") {
		t.Fatalf("a pulled record that lacks the profile must keep the plain miss, got: %v", err)
	}
}

// TestPrintEnvJSON pins the JSON contract: machine-readable output is always
// unmasked. Text masking is for human eyes; a consumer piping JSON to a tool
// needs the real values, and --no-mask stays a text-output concern.
func TestPrintEnvJSON(t *testing.T) {
	en := newCLI()
	env := map[string]string{
		"API_KEY":         "sk-ant-secret-1234567890",
		"ANTHROPIC_MODEL": "claude-sonnet-5",
	}
	chain := []string{"anth"}

	var out bytes.Buffer
	if err := printEnvJSON(en.wsOf(nil), &out, "anth", chain, env, nil, nil, nil); err != nil {
		t.Fatalf("printEnvJSON: %v", err)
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

// TestPrintEnvProvenance pins the per-key source annotation: text output marks
// the defining profile and layer, and JSON carries a structured sources map.
func TestPrintEnvProvenance(t *testing.T) {
	en := newCLI()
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
	if err := printEnv(en.wsOf(nil), &out, env, chain, sources, nil, envRender{}); err != nil {
		t.Fatalf("printEnv: %v", err)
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
	if err := printEnvJSON(en.wsOf(nil), &jout, "dev", chain, env, sources, nil, nil); err != nil {
		t.Fatalf("printEnvJSON: %v", err)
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

func TestPrintExportBash(t *testing.T) {
	env := map[string]string{
		"API_KEY": "sk-ant-secret-1234567890",
		"QUOTE":   "it's",
	}
	var exp bytes.Buffer
	if err := printExport(&exp, env, "bash"); err != nil {
		t.Fatalf("printExport: %v", err)
	}
	out := exp.String()
	if !strings.HasPrefix(strings.TrimSpace(out), "export ") {
		t.Errorf("bash export missing `export ` prefix:\n%s", out)
	}
	if !strings.Contains(out, "sk-ant-secret-1234567890") {
		t.Errorf("bash export missing unmasked value:\n%s", out)
	}
	if !strings.Contains(out, "export QUOTE='it'\\''s'") {
		t.Errorf("bash export missing shell-quoted value:\n%s", out)
	}
}

func TestPrintExportPowerShell(t *testing.T) {
	env := map[string]string{
		"API_KEY": "sk-ant-secret-1234567890",
		"QUOTE":   "it's",
	}
	var exp bytes.Buffer
	if err := printExport(&exp, env, "powershell"); err != nil {
		t.Fatalf("printExport: %v", err)
	}
	out := exp.String()
	if !strings.Contains(out, "$env:API_KEY = 'sk-ant-secret-1234567890'") {
		t.Errorf("powershell export missing $env: assignment:\n%s", out)
	}
	if !strings.Contains(out, "$env:QUOTE = 'it''s'") {
		t.Errorf("powershell export missing doubled-quote escaping:\n%s", out)
	}
}

// TestPSQuoteAllSingleQuotes pins that every character PowerShell treats as a
// single quote is doubled with itself: the apostrophe and the four typographic
// quotes U+2018..U+201B. Doubling only the apostrophe let a value close the
// string early with a curly quote and run code under "| iex".
func TestPSQuoteAllSingleQuotes(t *testing.T) {
	cases := map[string]string{
		"it's":                                "it''s",
		"a\u2018b":                            "a\u2018\u2018b",
		"a\u2019b":                            "a\u2019\u2019b",
		"a\u201ab":                            "a\u201a\u201ab",
		"a\u201bb":                            "a\u201b\u201bb",
		"\u2019\u2018'":                       "\u2019\u2019\u2018\u2018''",
		"a\u2019; Write-Output PWNED; \u2019": "a\u2019\u2019; Write-Output PWNED; \u2019\u2019",
		"\u201cdouble\u201d":                  "\u201cdouble\u201d",
	}
	for in, want := range cases {
		if got := psQuote(in); got != want {
			t.Errorf("psQuote(%q) = %q, want %q", in, got, want)
		}
	}
	var exp bytes.Buffer
	if err := printExport(&exp, map[string]string{"V": "x\u2019y"}, "powershell"); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(exp.String()); got != "$env:V = 'x\u2019\u2019y'" {
		t.Errorf("powershell export = %q", got)
	}
}

func TestPrintExportFish(t *testing.T) {
	env := map[string]string{
		"API_KEY": "sk-ant-secret-1234567890",
		"QUOTE":   "it's",
		"WINPATH": `C:\Users\gavro`,
	}
	var exp bytes.Buffer
	if err := printExport(&exp, env, "fish"); err != nil {
		t.Fatalf("printExport: %v", err)
	}
	out := exp.String()
	if !strings.Contains(out, "set -gx API_KEY 'sk-ant-secret-1234567890'") {
		t.Errorf("fish export missing set -gx assignment:\n%s", out)
	}
	if !strings.Contains(out, "set -gx QUOTE 'it\\'s'") {
		t.Errorf("fish export missing backslash-quote escaping:\n%s", out)
	}
	if !strings.Contains(out, `set -gx WINPATH 'C:\\Users\\gavro'`) {
		t.Errorf("fish export must not mangle backslashes:\n%s", out)
	}
}

// TestPrintExportOmitsUnsetKeys pins the pass-through contract: unset keys are
// simply absent from env, so eval of an export leaves any shell-exported value
// untouched — no strip lines are emitted.
func TestPrintExportOmitsUnsetKeys(t *testing.T) {
	env := map[string]string{"API_KEY": "sk-ant-secret"}
	var out bytes.Buffer
	if err := printExport(&out, env, "bash"); err != nil {
		t.Fatalf("printExport: %v", err)
	}
	s := out.String()
	if strings.Contains(s, "unset ") {
		t.Errorf("bash export must not emit strip lines:\n%s", s)
	}
	if !strings.Contains(s, "export API_KEY='sk-ant-secret'") {
		t.Errorf("bash export lost the assignment:\n%s", s)
	}
}

// TestPrintEnvUnsets pins the tombstone rows: text output interleaves a
// comment line naming the unsetting profile, and JSON carries a structured
// unsets map mirroring sources.
func TestPrintEnvUnsets(t *testing.T) {
	en := newCLI()
	env := map[string]string{"API_KEY": "sk-ant-secret", "PORT": "8080"}
	chain := []string{"prod", "base"}
	sources := map[string]config.Source{"PORT": {Profile: "base", Layer: "global"}}
	unsets := map[string]config.Source{
		"TRACE": {Profile: "prod", Layer: "local"},
	}

	var out bytes.Buffer
	if err := printEnv(en.wsOf(nil), &out, env, chain, sources, unsets, envRender{}); err != nil {
		t.Fatalf("printEnv: %v", err)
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
	if err := printEnvJSON(en.wsOf(nil), &jout, "prod", chain, env, sources, unsets, nil); err != nil {
		t.Fatalf("printEnvJSON: %v", err)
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

// TestPrintEnvJSONOmitsEmptyUnsets pins the additive contract: a profile with
// no unsets produces no "unsets" key at all, so existing JSON consumers see
// byte-identical output.
func TestPrintEnvJSONOmitsEmptyUnsets(t *testing.T) {
	en := newCLI()
	var out bytes.Buffer
	if err := printEnvJSON(en.wsOf(nil), &out, "p", []string{"p"}, map[string]string{"A": "1"}, nil, nil, nil); err != nil {
		t.Fatalf("printEnvJSON: %v", err)
	}
	if strings.Contains(out.String(), "unsets") {
		t.Errorf("empty unsets must not appear in JSON:\n%s", out.String())
	}
}

// TestPrintEnvLiveBeatsTombstone pins the overlap contract: a key both live
// and unset (a Resolved invariant violation) renders exactly one row — the
// live one — instead of hiding the value behind a tombstone.
func TestPrintEnvLiveBeatsTombstone(t *testing.T) {
	en := newCLI()
	env := map[string]string{"SECRET": "real-value"}
	unsets := map[string]config.Source{"SECRET": {Profile: "prod", Layer: "global"}}
	var out bytes.Buffer
	if err := printEnv(en.wsOf(nil), &out, env, []string{"p"}, nil, unsets, envRender{unmasked: true}); err != nil {
		t.Fatalf("printEnv: %v", err)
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

// TestPrintEnvColor pins the styling contract of the colored text output:
// keys are bold, every comment (header, provenance suffix, tombstone rows, the
// marked-but-plaintext note) is dim, and values stay plain so they read and
// copy cleanly.
func TestPrintEnvColor(t *testing.T) {
	en := newCLI()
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
	if err := printEnv(en.wsOf(nil), &out, env, chain, sources, unsets, envRender{
		unmasked: true,
		color:    true,
		marked:   map[string]bool{"PROJECT_PATH": true},
	}); err != nil {
		t.Fatalf("printEnv: %v", err)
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

// TestShowInjectedWriterStaysEscapeFree pins the gate side end to end: the
// color decision follows the writer the command actually writes to. With
// cobra's output redirected, the buffer stays escape-free even though the
// seam treats every *os.File as a terminal — the situation a pty run
// exposed when the gate probed the process stdout instead.
func TestShowInjectedWriterStaysEscapeFree(t *testing.T) {
	en := newCLI()
	orig := en.writerIsTTY
	t.Cleanup(func() { en.writerIsTTY = orig })
	en.writerIsTTY = func(w io.Writer) bool {
		_, isFile := w.(*os.File)
		return isFile
	}
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")

	dir := t.TempDir()
	globalPath := filepath.Join(dir, "global.yaml")
	writeDoc(t, globalPath, "profiles:\n  p:\n    env:\n      A: '1'\n")
	out, err := en.runCommand(t, "--config", globalPath, "--chdir", dir, "show", "p")
	if err != nil {
		t.Fatalf("show: %v", err)
	}
	if strings.ContainsRune(out, '\x1b') {
		t.Fatalf("redirected show output carries ANSI escapes: %q", out)
	}
	if !strings.Contains(out, "A=1") {
		t.Fatalf("show lost the value: %q", out)
	}
}
