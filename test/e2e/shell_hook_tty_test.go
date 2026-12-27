//go:build unix

package e2e

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
)

// TestShellHookUseConfirmsOnTerminalStderr pins the confirmation line: when
// the hook's stderr is a terminal, applying a profile prints one line naming
// the label and the number of variables; the script on stdout stays clean so
// `enver use glm > out.txt` leaves the redirect empty.
func TestShellHookUseConfirmsOnTerminalStderr(t *testing.T) {
	forEachHookShell(t, func(t *testing.T, h hookShell) {
		s := hookSandbox(t)
		script := h.connect() +
			h.mustRun("enver use glm > out.txt") +
			h.emitVar("ANTHROPIC_API_KEY")

		ptmx, tty, err := pty.Open()
		if err != nil {
			t.Skipf("no pty available: %v", err)
		}
		defer func() { _ = ptmx.Close() }()

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := h.command(ctx, t, script)
		cmd.Dir = s.project
		cmd.Env = hookShellEnv(s)
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = tty
		if err := cmd.Start(); err != nil {
			_ = tty.Close()
			t.Fatal(err)
		}
		_ = tty.Close()

		var term strings.Builder
		done := make(chan struct{})
		go func() {
			defer close(done)
			buf := make([]byte, 4096)
			for {
				n, err := ptmx.Read(buf)
				term.Write(buf[:n])
				if err != nil {
					return
				}
			}
		}()
		err = cmd.Wait()
		if ctx.Err() != nil {
			t.Fatalf("%s script hung past the timeout; terminal:\n%s", h.name, term.String())
		}
		_ = ptmx.Close()
		<-done
		if err != nil {
			var ee *exec.ExitError
			if !errors.As(err, &ee) {
				t.Fatalf("%s: %v", h.name, err)
			}
			t.Fatalf("%s script exited %d; terminal:\n%s", h.name, ee.ExitCode(), term.String())
		}

		if !strings.Contains(term.String(), "✓ glm applied (2 variables)") {
			t.Errorf("terminal stderr did not show the confirmation; terminal:\n%q", term.String())
		}
		if got := sandboxFile(t, s, "out.txt"); got != "" {
			t.Errorf("the script redirect out.txt = %q, want empty", got)
		}
		obs := parseHookObs(t, ansiCSI.ReplaceAllString(out.String(), ""))
		checkObsValue(t, obs, "ANTHROPIC_API_KEY", "sk-glm")
	})
}
