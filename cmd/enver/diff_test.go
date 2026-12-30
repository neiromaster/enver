package main

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/store"
)

// TestDiffWrongKeyRemote pins the remote-provenance degradation on a diff: a
// pulled remote's ciphertext the local key cannot read is reported in place,
// never handed out as ciphertext, and the readable values still compare.
func TestDiffWrongKeyRemote(t *testing.T) {
	en := newCLI()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("ENVER_KEY", "")
	const processValue = "process-fallback"
	t.Setenv("REMOTE_TOKEN", processValue)
	rs := store.DefaultRemotes()

	content := fmt.Sprintf("profiles:\n  app:\n    env:\n      REMOTE_TOKEN: %s\n      PLAIN: remote-value\n", ciphertext(t, "author-secret"))
	if err := config.WriteRemoteContent(rs, "llm", []byte(content)); err != nil {
		t.Fatalf("write remote content: %v", err)
	}
	if err := config.WriteRemoteState(rs, "llm", config.RemoteState{URL: "https://example.com/enver.yaml", PulledAt: time.Now()}); err != nil {
		t.Fatalf("write remote state: %v", err)
	}
	cfgPath := filepath.Join(dir, "config.yaml")
	writeDoc(t, cfgPath, "remotes:\n  llm:\n    url: https://example.com/enver.yaml\nprofiles:\n  llm/app:\n    env:\n      COPY: $REMOTE_TOKEN\n  local:\n    env:\n      PLAIN: local-value\n")
	keyPath := filepath.Join(dir, "wrong-key")
	if err := store.GenerateKey(keyPath, true); err != nil {
		t.Fatalf("generate key: %v", err)
	}

	out, err := en.runCommand(t, "--config", cfgPath, "--key", keyPath, "--chdir", dir, "diff", "llm/app", "local")
	if err != nil {
		t.Fatalf("text diff must report a remote wrong key instead of failing: %v", err)
	}
	want := "-COPY=\n-PLAIN=remote-value\n+PLAIN=local-value\n-REMOTE_TOKEN=(cannot decrypt: wrong key (remote))"
	if out != want {
		t.Fatal("expected empty COPY, changed PLAIN and degraded REMOTE_TOKEN")
	}
	if strings.Contains(out, "enc:v4:") || strings.Contains(out, processValue) {
		t.Fatal("text exposed ciphertext or the process variable")
	}

	jout, err := en.runCommand(t, "--config", cfgPath, "--key", keyPath, "--chdir", dir, "diff", "--format", "json", "llm/app", "local")
	if err != nil {
		t.Fatalf("JSON diff must report a remote wrong key instead of failing: %v", err)
	}
	var got struct {
		OnlyInA map[string]string `json:"only_in_a"`
		Changed map[string]struct {
			A string `json:"a"`
			B string `json:"b"`
		} `json:"changed"`
	}
	if err := json.Unmarshal([]byte(jout), &got); err != nil {
		t.Fatal("invalid JSON")
	}
	if got.OnlyInA["REMOTE_TOKEN"] != "(cannot decrypt: wrong key (remote))" {
		t.Fatal("expected the remote wrong-key reason for REMOTE_TOKEN")
	}
	if got.Changed["PLAIN"].A != "remote-value" || got.Changed["PLAIN"].B != "local-value" {
		t.Fatalf("changed = %#v, want PLAIN remote-value → local-value", got.Changed)
	}
	if strings.Contains(jout, "enc:v4:") || strings.Contains(jout, processValue) {
		t.Fatal("JSON exposed ciphertext or the process variable")
	}
	if v, ok := got.OnlyInA["COPY"]; !ok || v != "" {
		t.Fatal("expected empty COPY in JSON")
	}
}

// TestDiffColorFollowsTheWriter pins the styling of a text diff through the
// command: with the destination reported as a terminal the keys are bold,
// and the gate follows the writer the command writes to.
func TestDiffColorFollowsTheWriter(t *testing.T) {
	en := newCLI()
	orig := en.writerIsTTY
	t.Cleanup(func() { en.writerIsTTY = orig })
	en.writerIsTTY = func(io.Writer) bool { return true }
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	writeDoc(t, cfgPath, "profiles:\n  p:\n    env:\n      A: '1'\n  q:\n    env:\n      A: '2'\n")
	out, err := en.runCommand(t, "--config", cfgPath, "--chdir", dir, "diff", "p", "q")
	if err != nil {
		t.Fatalf("diff: %v", err)
	}
	if !strings.Contains(out, "-\x1b[1mA\x1b[m=1") || !strings.Contains(out, "+\x1b[1mA\x1b[m=2") {
		t.Fatalf("colored diff must style the key:\n%q", out)
	}
}
