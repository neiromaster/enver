//go:build unix

package e2e

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
)

// TestPromptFramesStayOffStdoutRedirect pins the redirect contract end to
// end: with stdin a terminal but stdout redirected, an interactive prompt
// must render on stderr. The TUI's frames and raw-mode escape sequences may
// not land in the redirect — `enver rename p > log` leaves log empty and the
// rename itself still completes.
func TestPromptFramesStayOffStdoutRedirect(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      A: \"1\"\n")

	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Skipf("no pty available: %v", err)
	}
	defer func() { _ = ptmx.Close() }()
	defer func() { _ = tty.Close() }()

	redirect := filepath.Join(t.TempDir(), "stdout.log")
	out, err := os.Create(redirect)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = out.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, enverBin, "rename", "p")
	cmd.Dir = s.project
	cmd.Env = s.env
	cmd.Stdin = tty
	cmd.Stdout = out
	cmd.Stderr = tty
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// Type-ahead before the child enters raw mode would ride the canonical
	// line discipline: CR translates to LF, which the prompt reads as ctrl+J,
	// not Enter. Let the TUI come up first.
	time.Sleep(500 * time.Millisecond)
	_, _ = ptmx.Write([]byte("x\r"))
	err = cmd.Wait()
	if ctx.Err() != nil {
		t.Fatal("rename prompt hung past the 10s timeout")
	}
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("rename: %v", err)
		}
		t.Fatalf("rename exited %d, want 0", ee.ExitCode())
	}

	data, err := os.ReadFile(redirect)
	if err != nil {
		t.Fatal(err)
	}
	// Plain command output (the success line) belongs on stdout; the TUI's
	// frames and raw-mode escape sequences do not.
	if strings.ContainsRune(string(data), 0x1b) || strings.ContainsRune(string(data), '\r') {
		t.Fatalf("stdout redirect captured prompt frames: %q", data)
	}
	if !strings.Contains(s.readLocal(), "x:") {
		t.Fatalf("rename did not complete: %s", s.readLocal())
	}
}

// runInPTY runs enver with stdin, stdout and stderr on one pty, typing each
// input after a pause so the prompt is up before the keys arrive, and
// returns everything the terminal showed.
func runInPTY(t *testing.T, s *sandbox, inputs []string, args ...string) (string, int) {
	t.Helper()
	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Skipf("no pty available: %v", err)
	}
	defer func() { _ = ptmx.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, enverBin, args...)
	cmd.Dir = s.project
	cmd.Env = s.env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = tty, tty, tty
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	_ = tty.Close()

	var screen strings.Builder
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 4096)
		for {
			n, err := ptmx.Read(buf)
			screen.Write(buf[:n])
			if err != nil {
				return
			}
		}
	}()
	for _, in := range inputs {
		time.Sleep(700 * time.Millisecond)
		_, _ = ptmx.Write([]byte(in))
	}
	err = cmd.Wait()
	if ctx.Err() != nil {
		t.Fatalf("enver %v hung past the timeout; screen:\n%s", args, screen.String())
	}
	_ = ptmx.Close()
	<-done
	code := 0
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return screen.String(), code
}

// TestPassphraseRecoveryAsksBeforeKeepingTheKey pins the recovery question:
// after the passphrase opens the value, the run asks whether to keep the key
// for next time, and an answer of no keeps it in memory only — nothing is
// written to the file or the keychain.
func TestPassphraseRecoveryAsksBeforeKeepingTheKey(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      ~TOKEN: plainvalue1\n")
	if screen, code := runInPTY(t, s, []string{"\r", "pass-phrase-1\r", "pass-phrase-1\r"}, "keygen"); code != 0 {
		t.Fatalf("keygen exited %d; screen:\n%s", code, screen)
	}
	if r := s.run("encrypt", "p"); r.ExitCode != 0 {
		t.Fatalf("encrypt failed: %s", r.Stderr)
	}
	if err := os.Remove(s.keyPath()); err != nil {
		t.Fatal(err)
	}

	screen, code := runInPTY(t, s, []string{"pass-phrase-1\r", "n\r"}, "show", "p", "--no-mask")
	if code != 0 {
		t.Fatalf("show exited %d; screen:\n%s", code, screen)
	}
	if !strings.Contains(screen, "Keep the key so you are not asked again? [Y/n]") {
		t.Fatalf("recovery must ask before keeping the key; screen:\n%s", screen)
	}
	if !strings.Contains(screen, "plainvalue1") {
		t.Fatalf("the value must still decrypt; screen:\n%s", screen)
	}
	if _, err := os.Stat(s.keyPath()); !os.IsNotExist(err) {
		t.Fatalf("answering no must not write the key file (stat: %v)", err)
	}
}

// TestEnvCardMasksSecretOnScreen drives the add form on a real terminal: a
// value typed under a ~-marked name never reaches the screen unless ctrl+r
// reveals it.
func TestEnvCardMasksSecretOnScreen(t *testing.T) {
	const secret = "sk-secret-zz9"
	for _, reveal := range []bool{false, true} {
		s := newSandbox(t)
		inputs := []string{"~TOKEN", "\t", secret}
		if reveal {
			inputs = append(inputs, "\x12") // ctrl+r
		}
		inputs = append(inputs, "\x1b")
		screen, _ := runInPTY(t, s, inputs, "add", "p")
		if got := strings.Contains(screen, secret); got != reveal {
			t.Fatalf("reveal=%v: value on screen = %v; screen:\n%s", reveal, got, screen)
		}
	}
}

// TestWriteTargetAsksWhenBothLayersHoldTheProfile drives the chooser: on a
// terminal, a profile both layers hold prompts for the file, and the pick
// decides which one the write touches.
func TestWriteTargetAsksWhenBothLayersHoldTheProfile(t *testing.T) {
	s := writeTargetSandbox(t)
	screen, code := runInPTY(t, s, []string{"\x1b[B", "\r"}, "remove", "-y", "both")
	if code != 0 {
		t.Fatalf("remove exited %d; screen:\n%s", code, screen)
	}
	if !strings.Contains(screen, `is in both files`) {
		t.Fatalf("no chooser was shown; screen:\n%s", screen)
	}
	if strings.Contains(s.readLocal(), "both:") || !strings.Contains(s.readFile(s.configPath()), "both:") {
		t.Fatalf("picking the second file must remove the local copy only:\nlocal:\n%s\nglobal:\n%s", s.readLocal(), s.readFile(s.configPath()))
	}
}

// TestEditWritesTheLayerHoldingTheProfile pins edit on a local-only profile:
// the session saves to ./.enver.yaml and names it.
func TestEditWritesTheLayerHoldingTheProfile(t *testing.T) {
	s := writeTargetSandbox(t)
	before := s.readFile(s.configPath())
	// Open the first row's card, append to the value, submit, then Done.
	screen, code := runInPTY(t, s, []string{"\r", "\t", "Z", "\t", "\r", "G", "\r"}, "edit", "l")
	if code != 0 {
		t.Fatalf("edit exited %d; screen:\n%s", code, screen)
	}
	if !strings.Contains(s.readLocal(), "A: lZ") {
		t.Fatalf("the edit must land in the local file:\n%s\nscreen:\n%s", s.readLocal(), screen)
	}
	if s.readFile(s.configPath()) != before {
		t.Fatal("the edit leaked into the user config")
	}
	if !strings.Contains(screen, "✓ updated profile \"l\" in") {
		t.Fatalf("the summary must name the file; screen:\n%s", screen)
	}
}

// On a terminal an untrusted ./.enver.yaml is asked about: y loads and
// records it, N skips it for this run and records nothing.
func TestUntrustedLocalFileIsAskedAbout(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal(trustGlobal)
	s.writeLocalUntrusted(trustLocal)
	storePath := filepath.Join(s.home, ".config", "enver", "trust.json")

	screen, code := runInPTY(t, s, []string{"n\r"}, "show", "dev")
	if code != 0 || !strings.Contains(screen, "is not trusted. Trust it? [y/N/s]") || !strings.Contains(screen, "https://global") {
		t.Fatalf("N: exit %d; screen:\n%s", code, screen)
	}
	if _, err := os.Stat(storePath); err == nil {
		t.Fatal("N must not record the file")
	}

	screen, code = runInPTY(t, s, []string{"s\r", "y\r"}, "show", "dev")
	if code != 0 || !strings.Contains(screen, "https://evil") || !strings.Contains(screen, "mine:") {
		t.Fatalf("s then y: exit %d; screen:\n%s", code, screen)
	}
	if !strings.Contains(s.readFile(storePath), ".enver.yaml") {
		t.Fatal("y must record the file")
	}
}

// Machine output never asks, even on a terminal: the file is skipped.
func TestMachineOutputNeverAsks(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal(trustGlobal)
	s.writeLocalUntrusted(trustLocal)
	screen, code := runInPTY(t, s, nil, "show", "dev", "--format", "json")
	if code != 0 || strings.Contains(screen, "Trust it?") || !strings.Contains(screen, "https://global") {
		t.Fatalf("show --format json: exit %d; screen:\n%s", code, screen)
	}
}

// TestEditEditorAsksOnATerminal: on a terminal an edit whose saved document
// fails the load check is refused with the reason, and the question offers
// another round: y reopens the editor on the same copy — broken edits kept so
// they can be fixed — and the fixed document is saved.
func TestEditEditorAsksOnATerminal(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal(editBefore)
	logName := planEditor(t, s, "write\n"+editBadName, "write\n"+editAfter)

	screen, code := runInPTY(t, s, []string{"y\r"}, "edit", "p", "--editor")
	if code != 0 {
		t.Fatalf("edit --editor exited %d; screen:\n%s", code, screen)
	}
	if !strings.Contains(screen, `profile "p" defines invalid env key name "A B"`) ||
		!strings.Contains(screen, "Edit again? [y/N]") ||
		!strings.Contains(screen, "✓ saved ~/.config/enver/config.yaml") {
		t.Fatalf("the reason, the question and the save must show; screen:\n%s", screen)
	}
	if got := s.readFile(s.configPath()); got != editAfter {
		t.Fatalf("the fixed edit was not saved:\n%s", got)
	}
	runs := editorRuns(t, logName)
	if len(runs) != 2 {
		t.Fatalf("the editor ran %d times, want 2", len(runs))
	}
	if runs[1].Content != editBadName {
		t.Fatalf("the second round opened %q, want the refused edits %q", runs[1].Content, editBadName)
	}
}

// TestEditEditorDeclineOnATerminalLeavesTheFile: answering the question with
// n ends the run with the class of the problem and the file untouched, and
// the editor does not start again.
func TestEditEditorDeclineOnATerminalLeavesTheFile(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal(editBefore)
	logName := planEditor(t, s, "write\n"+editBadName, "write\n"+editAfter)

	screen, code := runInPTY(t, s, []string{"n\r"}, "edit", "p", "--editor")
	if code != 3 {
		t.Fatalf("edit --editor exited %d, want 3; screen:\n%s", code, screen)
	}
	if !strings.Contains(screen, "Edit again? [y/N]") ||
		!strings.Contains(screen, "enver: ~/.config/enver/config.yaml is unchanged; nothing was saved") ||
		strings.Contains(screen, "✓ saved") {
		t.Fatalf("the question and the unchanged line must show, without a save; screen:\n%s", screen)
	}
	if got := s.readFile(s.configPath()); got != editBefore {
		t.Fatalf("a declined edit changed the file:\n%s", got)
	}
	if runs := editorRuns(t, logName); len(runs) != 1 {
		t.Fatalf("the editor ran %d times, want 1", len(runs))
	}
}

func TestSealedOfflineEditAddTTY(t *testing.T) {
	s := newSandbox(t)
	s.writeFile(filepath.Join(s.project, "snapshot.yaml"), "sealed: 1\nprofiles:\n  base:\n    env: {H: $Z, Z: one}\n    restricted: {team: [H]}\n")
	if _, exit := runInPTY(t, s, []string{"j", "\r", "\t", "Z", "\t", "\r", "G", "\r"}, "edit", "--file", "snapshot.yaml", "base"); exit != 0 {
		t.Fatalf("edit exit %d", exit)
	}
	compiler := filepath.Join(t.TempDir(), "compiler")
	if _, exit := runInPTY(t, s, []string{" ", "\r", "CC", "\t", compiler, "\t", "\r", "\r", "n", "\r"}, "add", "--file", "snapshot.yaml", "child"); exit != 0 {
		t.Fatalf("add exit %d", exit)
	}
	for k, want := range map[string]string{"H": "oneZ", "CC": compiler} {
		r := s.run(append([]string{"x", "--file", "snapshot.yaml", "child", "--"}, childPrinter(k)...)...)
		if r.ExitCode != 0 || strings.TrimSpace(r.Stdout) != want {
			t.Errorf("child: wrong %s (exit %d)", k, r.ExitCode)
		}
	}
}
