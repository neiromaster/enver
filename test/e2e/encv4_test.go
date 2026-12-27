package e2e

import (
	"context"
	"io"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/neiromaster/enver/internal/crypto"
)

// Values in the retired enc:v3 format, which binds no key name, sealed under
// retiredKey: DB_PASS holds s3cret and OTHER holds other. Releases before
// enc:v4 wrote this format, so a config encrypted until then still holds it.
// No release reads it now.
const (
	retiredKey   = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8="
	retiredPass  = "enc:v3:argon2id:1:8:1:MDEyMzQ1Njc4OWFiY2RlZgAAAAAAAAAAAAAAAH2P1qzQWBVc8e0kGquSH9SP1VpTdBQ="
	retiredOther = "enc:v3:argon2id:1:8:1:MDEyMzQ1Njc4OWFiY2RlZgAAAAAAAAAAAAAAAGHI3bvHT1VgvZE4t9rnUTRsUETbmg=="
)

// retiredRefusal is what every command says when it meets a value in the
// retired format; retiredSteps is the next step it prints on a line of its
// own: no release both reads the old format and writes the new one, so the
// way out is two steps, a sentence and not a command.
const (
	retiredRefusal = `unsupported encrypted value "enc:v3:"`
	retiredSteps   = "this enver version no longer reads enc:v3; run enver decrypt with an earlier release, then enver encrypt with this one"
)

// retiredConfig is a global config holding two retired values and one profile
// without any.
const retiredConfig = "profiles:\n  p:\n    env:\n      ~DB_PASS: " + retiredPass + "\n  o:\n    env:\n      OTHER: " + retiredOther + "\n  n:\n    env:\n      PLAIN: ok\n"

func printVar(s *sandbox, profile, name string) result {
	return s.run(append([]string{"x", profile, "--"}, childPrinter(name)...)...)
}

func TestCiphertextIsBoundToItsKeyName(t *testing.T) {
	s := newSandbox(t)
	// A mixed-case name reads back under the same spelling on every OS.
	s.writeGlobal("profiles:\n  p:\n    env:\n      ~Api_Key: alpha\n")
	requireKeygen(t, s)
	if r := s.run("encrypt", "-g", "p"); r.ExitCode != 0 {
		t.Fatalf("encrypt: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	cfg := s.readFile(s.configPath())
	if !strings.Contains(cfg, "~Api_Key: enc:v4:") {
		t.Fatalf("encrypt must write an enc:v4 value under the marked name, got:\n%s", cfg)
	}
	if r := printVar(s, "p", "Api_Key"); r.ExitCode != 0 || strings.TrimSpace(r.Stdout) != "alpha" {
		t.Fatalf("x p: exit %d, value %q, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}

	// The same ciphertext moved under another key by hand does not decrypt.
	s.writeGlobal(strings.Replace(cfg, "~Api_Key:", "~Other_Key:", 1))
	r := printVar(s, "p", "Other_Key")
	if r.ExitCode != 4 || !strings.Contains(r.Stderr, "encrypted for a different key name") {
		t.Fatalf("moved ciphertext must fail with code 4 and the name hint: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if strings.Contains(r.Stdout+r.Stderr, "alpha") {
		t.Fatal("the failure leaks the value")
	}
}

func TestRenamedProfileStillDecrypts(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal("profiles:\n  p:\n    env:\n      ~TOKEN: alpha\n")
	requireKeygen(t, s)
	if r := s.run("encrypt", "-g", "p"); r.ExitCode != 0 {
		t.Fatalf("encrypt: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if r := s.run("rename", "-g", "p", "q"); r.ExitCode != 0 {
		t.Fatalf("rename: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if r := printVar(s, "q", "TOKEN"); r.ExitCode != 0 || strings.TrimSpace(r.Stdout) != "alpha" {
		t.Fatalf("x q after rename: exit %d, value %q, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
}

// TestRetiredValuesAreRefused: every command that resolves a profile refuses
// one holding a value in the retired format, under the key that sealed the
// value as without any key at all — the format is the fault — and names the
// format and the way out. A profile beside it that holds none still runs, and
// the warning that promised an in-place upgrade is gone with the upgrade.
func TestRetiredValuesAreRefused(t *testing.T) {
	s := newSandbox(t)
	s.setEnv("ENVER_KEY", retiredKey)
	s.writeGlobal(retiredConfig)

	refused := func(what string, r result) {
		t.Helper()
		if r.ExitCode == 0 {
			t.Fatalf("%s must refuse a retired value: exit 0, stdout %q", what, r.Stdout)
		}
		if r.ExitCode == 4 {
			t.Fatalf("%s must not report a key problem for a format no key reads: exit 4, stderr %q", what, r.Stderr)
		}
		for _, want := range []string{retiredRefusal, retiredSteps} {
			if !strings.Contains(r.Stderr, want) {
				t.Fatalf("%s: stderr misses %q: %s", what, want, r.Stderr)
			}
		}
		if out := r.Stdout + r.Stderr; strings.Contains(out, "s3cret") || strings.Contains(out, retiredPass) || strings.Contains(out, "encrypt --upgrade") {
			t.Fatalf("%s printed the value, its ciphertext, or the retired advice: %s", what, out)
		}
	}
	refused("show", s.run("show", "p"))
	refused("show --format json", s.run("show", "--format", "json", "p"))
	refused("export", s.run("export", "p"))
	refused("dotenv", s.run("dotenv", "p"))
	refused("x", printVar(s, "p", "DB_PASS"))
	// The other spelling of the same fault: an unmarked key holding one.
	refused("x o", printVar(s, "o", "OTHER"))

	// Without any key the answer is the same: a missing key is not what blocks.
	s.dropEnv("ENVER_KEY")
	refused("show without a key", s.run("show", "p"))

	// A profile without a retired value is not held hostage by its neighbours.
	if r := s.run("show", "n"); r.ExitCode != 0 || !strings.Contains(r.Stdout, "PLAIN=ok") {
		t.Fatalf("show n: exit %d, stdout %q, stderr %s", r.ExitCode, r.Stdout, r.Stderr)
	}
}

// TestEncryptAndDecryptRefuseRetiredValues: the rewriting commands fail before
// they touch the file, under the sealing key as under any other, and say why.
func TestEncryptAndDecryptRefuseRetiredValues(t *testing.T) {
	salt := []byte("0123456789abcdef")
	sealing, err := crypto.DecodeKey(retiredKey)
	if err != nil {
		t.Fatal(err)
	}
	other := append([]byte(nil), sealing[1:]...)
	other = append(other, sealing[0]+1)
	// A key cache, not ENVER_KEY: the cache carries the salt encrypt needs, so
	// the run reaches the file and is refused by what the file holds.
	for name, key := range map[string][]byte{"the sealing key": sealing, "another key": other} {
		s := newSandbox(t)
		cache, err := crypto.NewKeyCache(salt, key).Marshal()
		if err != nil {
			t.Fatal(err)
		}
		s.writeFile(s.keyPath(), string(cache))
		s.writeGlobal(retiredConfig)
		for _, args := range [][]string{{"encrypt"}, {"encrypt", "--all"}, {"decrypt"}} {
			before := s.readFile(s.configPath())
			r := s.run(args...)
			if r.ExitCode == 0 {
				t.Fatalf("%s: enver %v must refuse: stdout %q", name, args, r.Stdout)
			}
			for _, want := range []string{retiredRefusal, retiredSteps} {
				if !strings.Contains(r.Stderr, want) {
					t.Fatalf("%s: enver %v: stderr misses %q: %s", name, args, want, r.Stderr)
				}
			}
			if after := s.readFile(s.configPath()); after != before {
				t.Fatalf("%s: enver %v changed a file it refused to read:\n%s", name, args, after)
			}
		}
	}
}

// TestEncryptUpgradeFlagIsGone: the in-place upgrade went with the code that
// read the old format. Nothing offered it in a release, so it needs no
// deprecation: the flag is simply unknown, and the help does not mention it.
func TestEncryptUpgradeFlagIsGone(t *testing.T) {
	s := newSandbox(t)
	if r := s.run("encrypt", "--upgrade"); r.ExitCode == 0 || !strings.Contains(r.Stderr, "unknown flag: --upgrade") {
		t.Fatalf("encrypt --upgrade: exit %d, stderr %q", r.ExitCode, r.Stderr)
	}
	if r := s.run("encrypt", "--help"); r.ExitCode != 0 || strings.Contains(r.Stdout, "upgrade") {
		t.Fatalf("encrypt --help: exit %d, help must not mention an upgrade:\n%s", r.ExitCode, r.Stdout)
	}
}

// TestValidateNamesARetiredValue: the file check tells an author which value
// this build cannot read, in the words the pull will use for the same file.
// The step is a sentence and prints as written: commands without backquotes,
// and no flags of the session inside the sentence.
func TestValidateNamesARetiredValue(t *testing.T) {
	s := newSandbox(t)
	s.writeFile(filepath.Join(s.project, "f.yaml"), "profiles:\n  a:\n    env:\n      TOKEN: "+retiredPass+"\n")
	r := s.run("validate", "f.yaml")
	out := r.Stdout + r.Stderr
	if r.ExitCode != 3 {
		t.Fatalf("validate: exit %d, stdout %q, stderr %q", r.ExitCode, r.Stdout, r.Stderr)
	}
	for _, want := range []string{"a/TOKEN", "enc:v3:", "cannot read", gateEraStep} {
		if !strings.Contains(out, want) {
			t.Errorf("validate misses %q:\n%s", want, out)
		}
	}
	// The value is ciphertext this build cannot read, not a plaintext secret.
	if strings.Contains(out, "plaintext") || strings.Count(out, "enc:v3:") != 1 {
		t.Errorf("validate must report the value once, and not as plaintext:\n%s", out)
	}
}

// TestValidateMergedNamesARetiredValue: with no file named, validate judges
// the merged config, and a profile holding a value this build cannot read
// fails the check: that profile does not load, whatever key is at hand. The
// finding names the key and the way out; the encrypt hint, which cannot
// work on such a file, stays silent. A profile without one is not reported.
func TestValidateMergedNamesARetiredValue(t *testing.T) {
	s := newSandbox(t)
	s.setEnv("ENVER_KEY", retiredKey)
	s.writeGlobal(retiredConfig)
	r := s.run("validate")
	out := r.Stdout + r.Stderr
	if r.ExitCode != 3 {
		t.Fatalf("validate: exit %d, stdout %q, stderr %q", r.ExitCode, r.Stdout, r.Stderr)
	}
	for _, want := range []string{`error: p: "DB_PASS": ` + retiredRefusal, `error: o: "OTHER": ` + retiredRefusal, retiredSteps} {
		if !strings.Contains(out, want) {
			t.Errorf("validate misses %q:\n%s", want, out)
		}
	}
	for _, unwanted := range []string{"plaintext", "hint: run", "config is valid", `n:`} {
		if strings.Contains(out, unwanted) {
			t.Errorf("validate must not print %q for a file it cannot encrypt:\n%s", unwanted, out)
		}
	}
}

// TestEditReplacesARetiredValueByTypingItAgain: without a release that reads
// the old format, a value this build cannot read can still be replaced by
// hand. edit opens on the profile: the row is there under its mark, the card
// holds the ciphertext masked like any secret and never prints it, and the
// typed value is what gets saved.
func TestEditReplacesARetiredValueByTypingItAgain(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      ~TOKEN: " + retiredPass + "\n")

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
	typeKeys(t, ptmx, "\r") // open TOKEN's card
	waitForScreen(t, screen, "ctrl+r show/hide value")
	if strings.Contains(screen.String(), retiredPass) {
		t.Fatalf("the menu or the card printed the ciphertext:\n%s", screen.String())
	}
	typeKeys(t, ptmx, "\t") // name → value, which holds the ciphertext
	// One write of backspaces clears the field; sent one by one they would
	// each cost a pause.
	if _, err := ptmx.WriteString(strings.Repeat("\x7f", len(retiredPass)+8)); err != nil {
		t.Fatal(err)
	}
	typeKeys(t, ptmx, "typed-again")
	typeKeys(t, ptmx, "\t") // value → comment
	typeKeys(t, ptmx, "\r") // submit the card
	waitForScreen(t, screen, "unsaved changes")
	typeKeys(t, ptmx, "G") // jump to the last row (Done)
	typeKeys(t, ptmx, "\r")
	// The save introduced a marked plaintext value, so it offers to encrypt it;
	// this test cares about the replacement, not about sealing.
	waitForScreen(t, screen, "Create an encryption key and encrypt it now?")
	typeKeys(t, ptmx, "n\r")

	if err := cmd.Wait(); err != nil || ctx.Err() != nil {
		t.Fatalf("edit did not finish cleanly: err=%v ctx=%v\n%s", err, ctx.Err(), screen.String())
	}
	_ = tty.Close()
	<-done

	after := s.readLocal()
	if strings.Contains(after, "enc:v3:") || !strings.Contains(after, "~TOKEN: typed-again") {
		t.Fatalf("the typed value must replace the retired one, under its mark:\n%s", after)
	}
	if out := screen.String(); strings.Contains(out, "enc:v3:") {
		t.Fatalf("the session printed the ciphertext:\n%s", out)
	}
	if r := s.run("show", "--no-mask", "p"); r.ExitCode != 0 || !strings.Contains(r.Stdout, "TOKEN=typed-again") {
		t.Fatalf("show p after the edit: exit %d, stdout %q, stderr %s", r.ExitCode, r.Stdout, r.Stderr)
	}
}

// TestPullRefusesRetiredValues: remote content written before enc:v4 is
// refused where it lands, naming the format, so it never becomes a profile
// that fails at run time. The author re-encrypts, as for any other value this
// build cannot read.
func TestRemoteAddRefusesRetiredValues(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake repository's certificate is trusted through SSL_CERT_FILE, which Go reads on Unix only")
	}
	s := newSandbox(t)
	srv := serveRepo(t, s, "profiles:\n  a:\n    env:\n      TOKEN: "+retiredPass+"\n")
	r := s.run("remote", "add", srv.URL+"/llm.yaml", "--as", "llm", "--allow-private")
	if r.ExitCode == 0 {
		t.Fatalf("pull must refuse remote content in the retired format: %s", r.Stdout)
	}
	for _, want := range []string{"a/TOKEN", "enc:v3:", "cannot read"} {
		if !strings.Contains(r.Stdout+r.Stderr, want) {
			t.Errorf("pull misses %q:\n%s%s", want, r.Stdout, r.Stderr)
		}
	}
}

func TestEncryptedHeaderOverTheCapsIsRefused(t *testing.T) {
	s := newSandbox(t)
	requireKeygen(t, s)
	s.writeGlobal("profiles:\n  p:\n    env:\n      TOKEN: enc:v4:argon2id:99:65536:4:AAAA\n")
	r := printVar(s, "p", "TOKEN")
	if r.ExitCode == 0 || !strings.Contains(r.Stderr, "must be <= 32") {
		t.Fatalf("t=99 must be refused at parse time: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
}
