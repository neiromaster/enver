package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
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

// showDoc is the slice of the JSON shape of `show` the command tests read back.
type showDoc struct {
	Profile       string            `json:"profile"`
	Chain         []string          `json:"chain"`
	Env           map[string]string `json:"env"`
	Undecryptable map[string]string `json:"undecryptable"`
}

// TestShowWiresSecretMarks pins the mark's trip from the YAML key to the text
// renderer: show resolves the profile itself, so the annotation only appears if
// the resolved marks reach the text listing.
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
	const processValue = "process-fallback"
	t.Setenv("REMOTE_TOKEN", processValue)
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
	writeDoc(t, cfgPath, "remotes:\n  llm:\n    url: https://example.com/enver.yaml\nprofiles:\n  llm/app:\n    env:\n      COPY: $REMOTE_TOKEN\n")
	keyPath := filepath.Join(dir, "wrong-key")
	if err := store.GenerateKey(keyPath, true); err != nil {
		t.Fatalf("generate key: %v", err)
	}

	out, err := en.runCommand(t, "--config", cfgPath, "--key", keyPath, "--chdir", dir, "show", "llm/app")
	if err != nil {
		t.Fatalf("text show must report a remote wrong key instead of failing: %v", err)
	}
	if !strings.Contains(out, "REMOTE_TOKEN=(cannot decrypt: wrong key (remote))") {
		t.Fatal("degraded note missing")
	}
	if !strings.Contains(out, "\nCOPY=  #") {
		t.Fatal("unreadable remote source must expand to empty")
	}
	if !strings.Contains(out, "PLAIN=remote-value") {
		t.Fatal("readable remote value lost")
	}
	if strings.Contains(out, "enc:v4:") || strings.Contains(out, processValue) {
		t.Fatal("text exposed ciphertext or the process variable")
	}

	jout, err := en.runCommand(t, "--config", cfgPath, "--key", keyPath, "--chdir", dir, "show", "--format", "json", "llm/app")
	if err != nil {
		t.Fatalf("JSON show must report a remote wrong key instead of failing: %v", err)
	}
	var got showDoc
	if err := json.Unmarshal([]byte(jout), &got); err != nil {
		t.Fatal("invalid JSON")
	}
	if got.Undecryptable["REMOTE_TOKEN"] != "wrong key (remote)" {
		t.Fatalf("undecryptable report = %#v, want REMOTE_TOKEN with the remote wrong-key reason", got.Undecryptable)
	}
	if _, ok := got.Env["REMOTE_TOKEN"]; ok {
		t.Fatal("env must not carry ciphertext for an unread key")
	}
	if got.Env["PLAIN"] != "remote-value" {
		t.Fatalf("PLAIN = %q, want remote-value", got.Env["PLAIN"])
	}
	if strings.Contains(jout, "enc:v4:") || strings.Contains(jout, processValue) {
		t.Fatal("JSON exposed ciphertext or the process variable")
	}
	if v, ok := got.Env["COPY"]; !ok || v != "" {
		t.Fatal("expected empty COPY in JSON")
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
	if err := config.WriteRemoteState(rs, "other", config.RemoteState{URL: "https://example.com/other.yaml"}); err != nil {
		t.Fatal(err)
	}
	if _, err := en.runCommand(t, "--config", cfgPath, "--chdir", dir, "show", "other/app"); err != nil {
		t.Fatal("expected the pulled profile to be available")
	}
	if _, err := en.runCommand(t, "--config", cfgPath, "--chdir", dir, "show", "other/base"); err == nil || strings.Contains(err.Error(), "enver pull") {
		t.Fatalf("a pulled record that lacks the profile must keep the plain miss, got: %v", err)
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

func TestShowTracksSubstitutedSecrets(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "global.yaml")
	t.Setenv("MODE", "")
	if err := os.Unsetenv("MODE"); err != nil {
		t.Fatal(err)
	}
	writeDoc(t, path, `profiles:
  base:
    env:
      ~S: samplevalue1
      ~SHORT: abcd
  middle:
    extends: [base]
    env:
      COPY: $S
  child:
    extends: [middle]
    env:
      PADDED: ${SHORT}-public-suffix
      HEADER: Bearer $COPY
      CHOICE: ${MODE:-$S}
      CHECK: ${S:+configured}
      LITERAL: $$S
  public:
    extends: [child]
    env:
      MODE: visible
`)
	for profile, choice := range map[string]string{"child": "(len=12)", "public": "visible"} {
		out, err := newCLI().runCommand(t, "--config", path, "--chdir", dir, "show", profile)
		if err != nil {
			t.Fatal("show failed")
		}
		if strings.Contains(out, "samplevalue1") || strings.Count(out, "~ marked, not encrypted") != 2 {
			t.Errorf("%s: exposed a secret or changed the mark", profile)
		}
		for key, want := range map[string]string{
			"S":       "samp…(len=12)",
			"SHORT":   "(len=4)",
			"PADDED":  "(len=18)",
			"COPY":    "(len=12)",
			"HEADER":  "(len=19)",
			"CHOICE":  choice,
			"CHECK":   "configured",
			"LITERAL": "$S",
		} {
			if !strings.Contains(out, "\n"+key+"="+want+"  #") {
				t.Errorf("%s: incorrect preview for %s", profile, key)
			}
		}
	}
}
