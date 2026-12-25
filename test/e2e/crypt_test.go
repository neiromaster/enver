package e2e

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"
)

// requireKeygen runs keygen --random and fails the test on any error.
func requireKeygen(t *testing.T, s *sandbox) {
	t.Helper()
	if r := s.run("keygen", "--random"); r.ExitCode != 0 {
		t.Fatalf("keygen --random: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
}

func TestKeygenRandomCreatesKeyFile(t *testing.T) {
	s := newSandbox(t)
	requireKeygen(t, s)
	var cache struct {
		Version int    `json:"v"`
		Salt    string `json:"salt"`
		Key     string `json:"key"`
	}
	if err := json.Unmarshal([]byte(s.readFile(s.keyPath())), &cache); err != nil {
		t.Fatalf("key cache must be JSON: %v", err)
	}
	if cache.Version != 1 || cache.Key == "" || cache.Salt == "" {
		t.Fatalf("key cache is incomplete: %+v", cache)
	}
}

func TestEncryptMarkedKey(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal("profiles:\n  work:\n    env:\n      ~PROJECT_PATH: /home/anna/x\n      PLAIN: y\n")
	requireKeygen(t, s)
	if r := s.run("encrypt", "-g", "work"); r.ExitCode != 0 {
		t.Fatalf("encrypt: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	cfg := s.readFile(s.configPath())
	if !strings.Contains(cfg, "~PROJECT_PATH: enc:v4:") {
		t.Fatalf("a marked key must be encrypted under its marked spelling, got: %q", cfg)
	}
	if !strings.Contains(cfg, "PLAIN: y") {
		t.Fatalf("an unmarked non-secret key must stay plaintext, got: %q", cfg)
	}
}

func TestDecryptKeepsMarkThroughRoundTrip(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal("profiles:\n  work:\n    env:\n      ~PROJECT_PATH: /home/anna/x\n      PLAIN: y\n")
	requireKeygen(t, s)
	if r := s.run("encrypt", "-g", "work"); r.ExitCode != 0 {
		t.Fatalf("encrypt: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if cfg := s.readFile(s.configPath()); !strings.Contains(cfg, "~PROJECT_PATH: enc:v4:") {
		t.Fatalf("encrypt must produce a value for the round trip to decrypt, got: %q", cfg)
	}
	if r := s.run("decrypt", "-g", "work"); r.ExitCode != 0 {
		t.Fatalf("decrypt: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	cfg := s.readFile(s.configPath())
	if !strings.Contains(cfg, "~PROJECT_PATH: /home/anna/x") {
		t.Fatalf("decrypt must restore the value under the marked key, got: %q", cfg)
	}
	if !strings.Contains(cfg, "PLAIN: y") {
		t.Fatalf("an unmarked non-secret key must stay plaintext, got: %q", cfg)
	}
	if r := s.run("encrypt", "-g", "work"); r.ExitCode != 0 {
		t.Fatalf("second encrypt: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	cfg = s.readFile(s.configPath())
	if !strings.Contains(cfg, "~PROJECT_PATH: enc:v4:") {
		t.Fatalf("re-encrypting must pick the marked key again, got: %q", cfg)
	}
	if !strings.Contains(cfg, "PLAIN: y") {
		t.Fatalf("an unmarked non-secret key must stay plaintext, got: %q", cfg)
	}
}

// TestSecretMarkEndToEnd pins the mark's user-visible story: a marked plaintext
// value masks and says it is not encrypted yet, encrypt seals it under the
// marked key, the note then goes away, --no-mask reveals it, and export spells
// the bare runtime name.
func TestSecretMarkEndToEnd(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal("profiles:\n  work:\n    env:\n      ~PROJECT_PATH: /home/anna/enver\n      PLAIN: x\n")

	r := s.run("show", "work")
	if r.ExitCode != 0 {
		t.Fatalf("show: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if !strings.Contains(r.Stdout, "marked, not encrypted") {
		t.Fatalf("a marked plaintext value must say so, got: %q", r.Stdout)
	}
	if strings.Contains(r.Stdout, "/home/anna/enver") {
		t.Fatalf("a marked value must mask whatever its name looks like, got: %q", r.Stdout)
	}
	if !strings.Contains(r.Stdout, "PLAIN=x") {
		t.Fatalf("an unmarked non-secret key must stay readable, got: %q", r.Stdout)
	}

	requireKeygen(t, s)
	if r := s.run("encrypt", "-g", "work"); r.ExitCode != 0 {
		t.Fatalf("encrypt: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	cfg := s.readFile(s.configPath())
	if !strings.Contains(cfg, "~PROJECT_PATH: enc:v4:") {
		t.Fatalf("the mark must seal the value under its marked spelling, got: %q", cfg)
	}
	if !strings.Contains(cfg, "PLAIN: x") {
		t.Fatalf("an unmarked non-secret key must stay plaintext, got: %q", cfg)
	}

	r = s.run("show", "work")
	if r.ExitCode != 0 {
		t.Fatalf("show after encrypt: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if strings.Contains(r.Stdout, "marked, not encrypted") {
		t.Fatalf("a sealed value must drop the plaintext note, got: %q", r.Stdout)
	}
	if strings.Contains(r.Stdout, "/home/anna/enver") {
		t.Fatalf("a sealed value must stay masked, got: %q", r.Stdout)
	}

	r = s.run("show", "--no-mask", "work")
	if r.ExitCode != 0 || !strings.Contains(r.Stdout, "/home/anna/enver") {
		t.Fatalf("--no-mask must reveal the decrypted value, got %d, %q, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}

	r = s.run("export", "work")
	if r.ExitCode != 0 {
		t.Fatalf("export: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if !strings.Contains(r.Stdout, "export PROJECT_PATH=") {
		t.Fatalf("export must spell the runtime name, got: %q", r.Stdout)
	}
	if strings.Contains(r.Stdout, "~PROJECT_PATH") {
		t.Fatalf("the mark must never reach a runtime surface, got: %q", r.Stdout)
	}
}

func TestEncryptShowDecryptLifecycle(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      ~TOKEN: plainvalue1\n")
	requireKeygen(t, s)
	r := s.run("encrypt", "p")
	if r.ExitCode != 0 {
		t.Fatalf("encrypt: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if !strings.Contains(s.readLocal(), "enc:v4:") {
		t.Fatalf("encrypt must write enc:v4 values, got: %q", s.readLocal())
	}
	r = s.run("show", "--no-mask", "p")
	if r.ExitCode != 0 || !strings.Contains(r.Stdout, "plainvalue1") {
		t.Fatalf("show must decrypt with the default key, got %d, %q, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
	r = s.run("decrypt", "p")
	if r.ExitCode != 0 {
		t.Fatalf("decrypt: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	local := s.readLocal()
	if strings.Contains(local, "enc:v4:") || !strings.Contains(local, "plainvalue1") {
		t.Fatalf("decrypt must restore plaintext, got: %q", local)
	}
}

// TestEncryptLeavesUnmarkedKeyInClear pins the accepted cost of Part 1: an
// unmarked key is shown by show and left alone by encrypt.
func TestEncryptLeavesUnmarkedKeyInClear(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      API_KEY: sk-plain-123\n      MAX_TOKENS: 8192\n")
	requireKeygen(t, s)
	r := s.run("encrypt", "p")
	if r.ExitCode != 0 || !strings.Contains(r.Stdout, "encrypted 0 value(s)") {
		t.Fatalf("encrypt must leave an unmarked key alone, got %d, %q, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
	shown := s.run("show", "p")
	if shown.ExitCode != 0 || !strings.Contains(shown.Stdout, "API_KEY=sk-plain-123") || !strings.Contains(shown.Stdout, "MAX_TOKENS=8192") {
		t.Fatalf("show must print unmarked values in clear, got %d, %q, stderr: %s", shown.ExitCode, shown.Stdout, shown.Stderr)
	}
	if strings.Contains(s.readLocal(), "enc:v4:") {
		t.Fatalf("encrypt sealed an unmarked key:\n%s", s.readLocal())
	}
}

// TestShowRefusesWithoutKey pins that both forms of show refuse the same way:
// a marked value that cannot be read is not a profile to show, so stdout
// stays empty and the refusal is the same two lines in text and as JSON.
// Text used to print the profile with a note in place of the value and to
// exit 0, which told a script that the profile was shown in full.
func TestShowRefusesWithoutKey(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      ~TOKEN: plainvalue1\n")
	requireKeygen(t, s)
	if r := s.run("encrypt", "p"); r.ExitCode != 0 {
		t.Fatalf("encrypt failed: %s", r.Stderr)
	}
	if err := os.Remove(s.keyPath()); err != nil {
		t.Fatal(err)
	}
	const want = "enver: no key found (encrypted: TOKEN)\n  hint: enver keygen, or pass --key <file>, or set ENVER_KEY\n"
	for _, args := range [][]string{{"show", "p"}, {"show", "--format", "json", "p"}} {
		r := s.run(args...)
		if r.ExitCode != 4 {
			t.Fatalf("%v must refuse with the code of a key problem, got exit %d, stderr: %s", args, r.ExitCode, r.Stderr)
		}
		if r.Stdout != "" {
			t.Fatalf("%v must print nothing on a refusal, got: %q", args, r.Stdout)
		}
		if r.Stderr != want {
			t.Fatalf("%v: the refusal must be the fact and its next step, got: %q", args, r.Stderr)
		}
	}
}

// A forced keygen that strands encrypted values warns before the write: the
// fact on one line, the next step on its own line. The step is a sentence, so
// it names the command without the flags of the run. The warning goes through
// the sanitizer: a control character in the path of a flag reaches the
// terminal as its escape, never raw.
func TestKeygenOverwriteWarnsBeforeStranding(t *testing.T) {
	const want = "warning: overwriting the key makes existing encrypted values unreadable\n" +
		"  hint: run enver decrypt with the old key first to migrate\n"
	// The directory name with a bell is built from its code point, so that no
	// raw control byte is written in this source file.
	bell := string(rune(7))
	tests := []struct {
		name   string
		bellIn bool
	}{
		{name: "an ordinary path", bellIn: false},
		{name: "a bell in the path named by the config flag", bellIn: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := newSandbox(t)
			requireKeygen(t, s)
			config := s.configPath()
			args := []string{"encrypt", "p", "--all"}
			if tc.bellIn {
				// Windows refuses a control character in a file name, so the
				// scene cannot be built there; the ordinary scene runs on it.
				if runtime.GOOS == "windows" {
					t.Skip("a control character is not allowed in a file name on Windows")
				}
				// A config of its own under a directory with a bell, named by the
				// flag: the warning's suggested command would have repeated it.
				dir := filepath.Join(s.home, "be"+bell+"ll")
				config = filepath.Join(dir, "enver.yaml")
				s.writeFile(config, "profiles:\n  p:\n    env:\n      ~TOKEN: plainvalue1\n")
				args = []string{"--config", config, "encrypt", "p", "--all"}
			} else {
				s.writeGlobal("profiles:\n  p:\n    env:\n      ~TOKEN: plainvalue1\n")
			}
			if r := s.run(args...); r.ExitCode != 0 {
				t.Fatalf("encrypt failed: exit %d, stderr: %s", r.ExitCode, r.Stderr)
			}
			force := []string{"keygen", "--random", "--force"}
			if tc.bellIn {
				force = []string{"--config", config, "keygen", "--random", "--force"}
			}
			r := s.run(force...)
			if r.ExitCode != 0 {
				t.Fatalf("keygen --random --force: exit %d, stderr: %q", r.ExitCode, r.Stderr)
			}
			if r.Stderr != want {
				t.Fatalf("the warning must be the fact and its next step, got: %q", r.Stderr)
			}
			if strings.ContainsRune(r.Stderr, rune(7)) {
				t.Fatal("the warning carried a control character raw to the terminal")
			}
		})
	}
}

func TestShowWithWrongKeyFails(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      ~TOKEN: plainvalue1\n")
	requireKeygen(t, s)
	if r := s.run("encrypt", "p"); r.ExitCode != 0 {
		t.Fatalf("encrypt failed: %s", r.Stderr)
	}
	if r := s.run("keygen", "--random", "--force"); r.ExitCode != 0 {
		t.Fatalf("key rotation failed: %s", r.Stderr)
	}
	r := s.run("show", "p")
	if r.ExitCode == 0 {
		t.Fatal("a foreign key must not decrypt the values")
	}
	if !strings.Contains(r.Stderr, "decrypt") {
		t.Fatalf("the failure should name the decrypt step, got: %q", r.Stderr)
	}
}

func TestEnverKeyEnvDecrypts(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      ~TOKEN: plainvalue1\n")
	requireKeygen(t, s)
	if r := s.run("encrypt", "p"); r.ExitCode != 0 {
		t.Fatalf("encrypt failed: %s", r.Stderr)
	}
	var cache struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal([]byte(s.readFile(s.keyPath())), &cache); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(s.keyPath()); err != nil {
		t.Fatal(err)
	}
	s.setEnv("ENVER_KEY", cache.Key)
	r := s.run("show", "--no-mask", "p")
	if r.ExitCode != 0 || !strings.Contains(r.Stdout, "plainvalue1") {
		t.Fatalf("ENVER_KEY must decrypt, got %d, %q, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
}

// syncBuffer collects the pty output while the test polls it for a frame.
type syncBuffer struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// waitForScreen blocks until want has been rendered.
func waitForScreen(t *testing.T, b *syncBuffer, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(b.String(), want) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("the TUI never showed %q; screen so far:\n%s", want, b.String())
}

// typeKeys sends one keystroke sequence and gives the TUI a moment to consume it
// before the caller waits for the next frame.
func typeKeys(t *testing.T, f *os.File, keys string) {
	t.Helper()
	if _, err := f.WriteString(keys); err != nil {
		t.Fatalf("write %q: %v", keys, err)
	}
	time.Sleep(150 * time.Millisecond)
}

// TestEditDecryptsAndReencrypts drives the interactive half of the encryption
// story through a real terminal: the menu never prints the decrypted value, the
// card offers it, and the save writes it back as ciphertext under the file's own
// key. It is the only test that exercises the card's carry of the encryption
// flag — dropping it would leave the edited text in the file in the clear.
func TestEditDecryptsAndReencrypts(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      ~TOKEN: plainvalue1\n")
	requireKeygen(t, s)
	if r := s.run("encrypt", "p"); r.ExitCode != 0 {
		t.Fatalf("encrypt: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if !strings.Contains(s.readLocal(), "enc:v4:") {
		t.Fatalf("setup: the value is not sealed: %s", s.readLocal())
	}

	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Skipf("no pty available: %v", err)
	}
	defer func() { _ = ptmx.Close() }()
	defer func() { _ = tty.Close() }()
	if err := pty.Setsize(ptmx, &pty.Winsize{Rows: 40, Cols: 120}); err != nil {
		t.Skipf("cannot size the pty: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, enverBin, "edit", "p")
	cmd.Dir = s.project
	cmd.Env = s.env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = tty, tty, tty
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	screen := &syncBuffer{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(screen, ptmx)
	}()

	waitForScreen(t, screen, "Edit profile: p")
	if strings.Contains(screen.String(), "plainvalue1") {
		t.Fatalf("the menu printed the decrypted value:\n%s", screen.String())
	}

	typeKeys(t, ptmx, "\r") // open TOKEN's card
	// The card masks a marked value until ctrl+r reveals it, so the decrypted
	// text appears only after the toggle.
	waitForScreen(t, screen, "ctrl+r show/hide value")
	if strings.Contains(screen.String(), "plainvalue1") {
		t.Fatalf("the card showed the secret before ctrl+r:\n%s", screen.String())
	}
	typeKeys(t, ptmx, "\x12") // ctrl+r
	waitForScreen(t, screen, "plainvalue1")
	typeKeys(t, ptmx, "\t") // name → value
	typeKeys(t, ptmx, "Z")  // append to the decrypted text
	typeKeys(t, ptmx, "\t") // value → comment
	typeKeys(t, ptmx, "\r") // submit the card
	waitForScreen(t, screen, "unsaved changes")
	typeKeys(t, ptmx, "G") // jump to the last row (Done)
	typeKeys(t, ptmx, "\r")

	if err := cmd.Wait(); err != nil || ctx.Err() != nil {
		t.Fatalf("edit did not finish cleanly: err=%v ctx=%v\n%s", err, ctx.Err(), screen.String())
	}
	// The master read only ends once this side drops its own handle on the
	// slave: the child is gone, but the pty still has a live writer until then.
	_ = tty.Close()
	<-done

	cfg := s.readLocal()
	if !strings.Contains(cfg, "enc:v4:") {
		t.Fatalf("the saved value is not ciphertext: %s", cfg)
	}
	if strings.Contains(cfg, "plainvalue1Z") {
		t.Fatalf("the edited plaintext reached the file: %s", cfg)
	}
	r := s.run("show", "--no-mask", "p")
	if r.ExitCode != 0 || !strings.Contains(r.Stdout, "TOKEN=plainvalue1Z") {
		t.Fatalf("the sealed value does not read back: exit %d, %q, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
}

// TestAddRefusesToClobberSealedValueWithoutKey pins the missing-key gate at its
// call site: with no key available, typing a new value for a key the profile
// already holds sealed must fail the run and leave the ciphertext untouched. The
// gate lives in doAdd, so only driving the command reaches it.
func TestAddRefusesToClobberSealedValueWithoutKey(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("default: work\nprofiles:\n  base:\n    env:\n      PLAIN: b\n  work:\n    env:\n      ~TOKEN: plainvalue1\n")
	requireKeygen(t, s)
	if r := s.run("encrypt", "work"); r.ExitCode != 0 {
		t.Fatalf("encrypt: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	before := s.readLocal()
	sealed := ""
	for _, line := range strings.Split(before, "\n") {
		if strings.Contains(line, "TOKEN:") {
			sealed = strings.TrimSpace(line)
		}
	}
	if sealed == "" || !strings.Contains(sealed, "enc:v4:") {
		t.Fatalf("setup: TOKEN is not sealed: %s", before)
	}
	// No key source: the generated key goes away, and the sandbox never set
	// ENVER_KEY.
	if err := os.Remove(s.keyPath()); err != nil {
		t.Fatal(err)
	}

	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Skipf("no pty available: %v", err)
	}
	defer func() { _ = ptmx.Close() }()
	defer func() { _ = tty.Close() }()
	if err := pty.Setsize(ptmx, &pty.Winsize{Rows: 40, Cols: 120}); err != nil {
		t.Skipf("cannot size the pty: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, enverBin, "add", "work")
	cmd.Dir = s.project
	cmd.Env = s.env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = tty, tty, tty
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	screen := &syncBuffer{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(screen, ptmx)
	}()

	waitForScreen(t, screen, "Extends")
	typeKeys(t, ptmx, "\r") // confirm the empty extends pick
	waitForScreen(t, screen, "blank name finishes")
	for _, c := range "TOKEN" {
		typeKeys(t, ptmx, string(c))
	}
	typeKeys(t, ptmx, "\t")
	for _, c := range "typed" {
		typeKeys(t, ptmx, string(c))
	}
	typeKeys(t, ptmx, "\t")
	typeKeys(t, ptmx, "\r") // submit the card
	waitForScreen(t, screen, "Added (1)")
	typeKeys(t, ptmx, "\r") // blank name finishes the collection

	werr := cmd.Wait()
	_ = tty.Close()
	<-done
	if werr == nil || ctx.Err() != nil {
		t.Fatalf("add did not fail: err=%v ctx=%v\n%s", werr, ctx.Err(), screen.String())
	}
	// No key when a profile holds an encrypted value is a key problem: the
	// refusal leaves with the code of that class, like the ones of the commands
	// that read.
	var exitErr *exec.ExitError
	if !errors.As(werr, &exitErr) || exitErr.ExitCode() != 4 {
		t.Errorf("add must leave with the code of a key problem: err=%v, exit code %d\n%s", werr, exitErr.ExitCode(), screen.String())
	}
	out := screen.String()
	for _, want := range []string{"refusing to overwrite the encrypted value of TOKEN", "no key is available"} {
		if !strings.Contains(out, want) {
			t.Fatalf("add did not report %q:\n%s", want, out)
		}
	}
	// The refusal carries its next step on a line of its own.
	if want := "hint: enver keygen, or pass --key <file>, or set ENVER_KEY"; !strings.Contains(plainScreen(out), want) {
		t.Fatalf("add did not print the next step of the refusal, want %q:\n%s", want, plainScreen(out))
	}
	after := s.readLocal()
	if !strings.Contains(after, sealed) {
		t.Fatalf("the sealed value was overwritten; want line %q, got:\n%s", sealed, after)
	}
	if strings.Contains(after, "typed") {
		t.Fatalf("the typed value reached the file:\n%s", after)
	}
}

// TestEditReportsASaveItRefused pins what the editor says when Done cannot
// save: the reason on one line, set off the screen the editor has just left
// by an empty line before it and one after, with no name of the program in
// front and no next step. The file is not touched, and the editor stays open
// on the profile with its changes. The reason here is a key that can decrypt
// and cannot encrypt: one given by ENVER_KEY carries no salt to seal under.
func TestEditReportsASaveItRefused(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      ~TOKEN: plain\n")
	requireKeygen(t, s)
	if r := s.run("encrypt", "p"); r.ExitCode != 0 {
		t.Fatalf("encrypt: %s", r.Stderr)
	}
	sealed := s.readLocal()
	var cache struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal([]byte(s.readFile(s.keyPath())), &cache); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(s.keyPath()); err != nil {
		t.Fatal(err)
	}
	s.setEnv("ENVER_KEY", cache.Key)

	a := startEdit(t, s, "p")
	a.wait("Edit profile: p")
	a.keys("\r") // open TOKEN's card
	a.wait("ctrl+r show/hide value")
	a.replaceValue("typed-again")
	a.wait("unsaved changes")
	a.keys("G") // jump to the last row (Done)
	a.keys("\r")
	a.wait("this key cannot encrypt")

	// The terminal turns every line break into CR LF, so the lines are counted
	// on the screen without them.
	lines := strings.Split(strings.ReplaceAll(plainScreen(a.screen.String()), "\r", ""), "\n")
	at := -1
	for i, line := range lines {
		if line == "this key cannot encrypt (ENVER_KEY carries no salt)" {
			at = i
		}
	}
	if at < 0 {
		t.Fatalf("the screen does not carry the reason on a line of its own; want it alone on a line in:\n%s", plainScreen(a.screen.String()))
	}
	// Exactly one empty line before it, then the last row of the menu the
	// editor has just left: the reason is set off from that screen, not
	// pushed away by a blank run of its own.
	if lines[at-1] != "" || lines[at+1] != "" {
		t.Fatalf("the reason is not set off by an empty line before and after it; got %q, %q, %q", lines[at-1], lines[at], lines[at+1])
	}
	if !strings.Contains(lines[at-2], "Done") {
		t.Fatalf("want the last row of the menu right before the empty line that sets the reason off; got %q", lines[at-2])
	}
	if after := s.readLocal(); after != sealed {
		t.Fatalf("a refused save changed the file; want:\n%s\ngot:\n%s", sealed, after)
	}
	// The editor stays open on the profile with its changes, so the session is
	// ended here instead of waiting for a timeout.
	a.wait("Done • unsaved changes")
	a.cancel()
	_ = a.exit()
}

// TestEncryptHelpNamesURLCredentials pins the rendered help of the command and
// its --all flag: URL-embedded credentials are candidates too, so neither
// description may claim ~marked values are the whole set.
func TestEncryptHelpNamesURLCredentials(t *testing.T) {
	s := newSandbox(t)
	r := s.run("encrypt", "--help")
	if r.ExitCode != 0 {
		t.Fatalf("encrypt --help: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	for _, want := range []string{"secret candidates", "not just secret candidates"} {
		if !strings.Contains(r.Stdout, want) {
			t.Fatalf("encrypt --help must mention %q, got: %q", want, r.Stdout)
		}
	}
}

// TestExampleConfigNamesURLCredentials pins the skeleton how-to: the encrypt
// line of config.example.yaml must name URL credentials, not only the mark.
func TestExampleConfigNamesURLCredentials(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repoRoot(), "config.example.yaml"))
	if err != nil {
		t.Fatalf("read config.example.yaml: %v", err)
	}
	lines := strings.Split(string(data), "\n")
	if len(lines) < 7 {
		t.Fatalf("config.example.yaml has %d lines, want at least 7", len(lines))
	}
	if !strings.Contains(lines[6], "URL credentials") {
		t.Fatalf("config.example.yaml line 7 must name URL credentials, got: %q", lines[6])
	}
}

// TestNoStaleOnlyMarkedWording guards the help and doc copy against the
// pre-v0.14 claim that the mark is the only encrypt selector. Patterns are
// matched case-folded, so a lowercase restatement cannot hide. secrets.md and
// the example config pin the full old line tail instead of the bare phrase:
// their accurate replacement legitimately still says "~marked values", just
// continued by the second candidate set. show's own "~ marked, not encrypted"
// annotation describes a display note, not the encrypt set, and is not stale.
func TestNoStaleOnlyMarkedWording(t *testing.T) {
	const encTail = "~marked values (enc:v3:argon2id:...)"
	for _, tt := range []struct {
		elems []string
		stale []string
	}{
		{[]string{"cmd", "enver", "cryptcmd.go"}, []string{"only ~", "encrypt ~marked values"}},
		{[]string{"config.example.yaml"}, []string{"only ~", encTail}},
		{[]string{"docs", "secrets.md"}, []string{"only ~", encTail}},
		{[]string{"docs", "cli.md"}, []string{"only ~", "encrypt ~marked values"}},
		{[]string{"cmd", "enver", "edit.go"}, []string{"only ~", "encrypting its marked values"}},
	} {
		rel := filepath.Join(tt.elems...)
		data, err := os.ReadFile(filepath.Join(repoRoot(), rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		low := strings.ToLower(string(data))
		for _, stale := range tt.stale {
			if strings.Contains(low, stale) {
				t.Errorf("%s still says %q", filepath.Join(tt.elems...), stale)
			}
		}
	}

	// The accurate copy must stay: the encrypt how-to line of docs/secrets.md
	// has to name URL credentials, not the mark alone.
	sec, err := os.ReadFile(filepath.Join(repoRoot(), "docs", "secrets.md"))
	if err != nil {
		t.Fatalf("read docs/secrets.md: %v", err)
	}
	var howto string
	for _, line := range strings.Split(string(sec), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "enver encrypt ") {
			howto = line
			break
		}
	}
	if howto == "" {
		t.Fatal("docs/secrets.md lost its plain encrypt how-to line")
	}
	if !strings.Contains(howto, "URL credentials") {
		t.Fatalf("the docs/secrets.md encrypt how-to line must name URL credentials, got: %q", howto)
	}
}
