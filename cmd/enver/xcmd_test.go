package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/runner"
)

// TestXNonInteractiveNoKeyFailsLoudly pins the runner recovery behavior: with
// an encrypted config and no key source, `enver x` must fail loudly
// instead of prompting or hanging. The recovery inside app.ResolveKeyOrPrompt
// gates on interactive (bound at init), so pin the func vars directly.
func TestXNonInteractiveNoKeyFailsLoudly(t *testing.T) {
	en := newCLI()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("ENVER_KEY", "")

	salt := []byte("0123456789abcdef")
	key, err := crypto.DeriveKey("hunter2", salt, crypto.CurrentParams)
	if err != nil {
		t.Fatalf("derive: %v", err)
	}
	enc, err := crypto.EncryptValue("secret", "API_KEY", key, salt, crypto.CurrentParams)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	cfgPath := filepath.Join(dir, "enver", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	body := fmt.Sprintf("profiles:\n  anth:\n    env:\n      API_KEY: %s\n", enc)
	if err := os.WriteFile(cfgPath, []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	en.withGlobalConfig(t, cfgPath)

	prevInteractive := en.interactive
	en.interactive = func() bool { return false }
	t.Cleanup(func() { en.interactive = prevInteractive })
	// Safety net: if interactive were ever (incorrectly) true, fail before the
	// runner can exec a child in the test process.
	prevPrompt := en.promptPassword
	en.promptPassword = func(string) (string, error) { return "", errors.New("should not prompt in non-interactive mode") }
	t.Cleanup(func() { en.promptPassword = prevPrompt })

	en.rootCmd.SetArgs([]string{"x", "anth", "--", "sh", "-c", "exit 9"})
	if err := en.rootCmd.Execute(); err == nil || !strings.Contains(err.Error(), "no key found") {
		t.Fatalf("expected no-key-found error, got: %v", err)
	}
}

// TestXNamesItsLaunchRefusal: a start that did not happen is printed under
// the name of x, so a caller tells enver's own refusal from the output of
// the command it ran. The launcher is replaced, so nothing is started.
func TestXNamesItsLaunchRefusal(t *testing.T) {
	en := newCLI()
	en.withGlobalConfig(t, writeXConfig(t, "profiles:\n  p:\n    env:\n      A: \"1\"\n"))
	refusal := &runner.NotFound{Command: "no-such-tool"}
	var out bytes.Buffer
	en.errorOut = &out
	en.xLaunch = func([]string, []string, []string, string, io.Writer) (int, error) { return 127, refusal }
	en.rootCmd.SetArgs([]string{"x", "p", "--", "no-such-tool"})
	err := en.rootCmd.Execute()
	if err == nil {
		t.Fatal("a command that is not there must be refused")
	}
	en.fail(err, en.xCmd)
	if got, want := out.String(), "enver x: command not found: no-such-tool\n"; got != want {
		t.Fatalf("printed %q, want %q", got, want)
	}
	if exitStatus(err) != 127 {
		t.Fatalf("exit status = %d, want 127", exitStatus(err))
	}
}

func writeXConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
