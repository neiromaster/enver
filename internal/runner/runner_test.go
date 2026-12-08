package runner

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/apperr"
)

func TestMergedEnvOverrides(t *testing.T) {
	env := MergedEnv(
		map[string]string{
			"ENVER_TEST_EXISTING": "from-shell",
			"ENVER_TEST_SHARED":   "from-shell",
		},
		map[string]string{
			"ENVER_TEST_SHARED":  "from-profile",
			"ENVER_TEST_PROFILE": "from-profile",
		},
	)

	m := map[string]string{}
	for _, kv := range env {
		k, v, _ := splitKV(kv)
		m[k] = v
	}
	if m["ENVER_TEST_EXISTING"] != "from-shell" {
		t.Errorf("existing env var overwritten: %q", m["ENVER_TEST_EXISTING"])
	}
	if m["ENVER_TEST_SHARED"] != "from-profile" {
		t.Errorf("shared var not overridden by profile: %q", m["ENVER_TEST_SHARED"])
	}
	if m["ENVER_TEST_PROFILE"] != "from-profile" {
		t.Errorf("profile-only var missing: %q", m["ENVER_TEST_PROFILE"])
	}
}

func TestMergedEnvSorted(t *testing.T) {
	env := MergedEnv(
		map[string]string{"ZZZ_TEST": "1", "AAA_TEST": "1"},
		map[string]string{"MMM_TEST": "1"},
	)
	want := []string{"AAA_TEST=1", "MMM_TEST=1", "ZZZ_TEST=1"}
	if !reflect.DeepEqual(env, want) {
		t.Fatalf("merged env = %v, want %v", env, want)
	}
}

func TestMergedEnvDoesNotMutateInputs(t *testing.T) {
	osEnv := map[string]string{"ENVER_TEST_KEEP": "shell"}
	profileEnv := map[string]string{"ENVER_TEST_OVERRIDE": "profile"}
	_ = MergedEnv(osEnv, profileEnv)
	if osEnv["ENVER_TEST_KEEP"] != "shell" {
		t.Fatalf("osEnv mutated: got %q", osEnv["ENVER_TEST_KEEP"])
	}
	if profileEnv["ENVER_TEST_OVERRIDE"] != "profile" {
		t.Fatalf("profileEnv mutated: got %q", profileEnv["ENVER_TEST_OVERRIDE"])
	}
}

// TestRunMissingCommandReturns127: a command that is not there comes back as
// an error of exit class 127, and nothing reaches the process stderr.
func TestRunMissingCommandReturns127(t *testing.T) {
	missing := "enver-definitely-not-a-real-command-xyz"
	if _, err := exec.LookPath(missing); err == nil {
		t.Fatalf("precondition failed: %q unexpectedly resolves on PATH", missing)
	}
	pipeR, pipeW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	oldStderr := os.Stderr
	os.Stderr = pipeW
	t.Cleanup(func() { os.Stderr = oldStderr })

	_, runErr := Run([]string{missing}, MergedEnv(nil, nil), nil, "p", io.Discard)

	if err := pipeW.Close(); err != nil {
		t.Fatal(err)
	}
	written, _ := io.ReadAll(pipeR)
	if len(written) != 0 {
		t.Fatalf("the launcher wrote to the process stderr: %q", written)
	}
	if runErr == nil {
		t.Fatal("a command that is not there must come back as an error")
	}
	if apperr.CodeOf(runErr) != 127 {
		t.Fatalf("exit class = %d, want 127", apperr.CodeOf(runErr))
	}
}

// TestLaunchTitleOSC pins the title priming: the "claude code" title that
// switches VS Code into agent mode is sent only when the command is claude,
// so other commands do not trip it; the profile title is always sent.
func TestLaunchTitleOSC(t *testing.T) {
	agent := "\x1b]0;claude code\x07"
	cases := map[string]bool{
		"claude":                       true,
		"/usr/local/bin/claude":        true,
		"claude.exe":                   true,
		"Claude.cmd":                   true,
		"claude-code":                  false,
		"make":                         false,
		"/opt/claude/bin/node":         false,
		filepath.Join("bin", "claude"): true,
	}
	for argv0, wantAgent := range cases {
		got := launchTitleOSC(argv0, "anth")
		want := "\x1b]0;anth\x07"
		if wantAgent {
			want = agent + want
		}
		if got != want {
			t.Errorf("launchTitleOSC(%q) = %q, want %q", argv0, got, want)
		}
	}
}

func splitKV(kv string) (string, string, bool) {
	for i, c := range kv {
		if c == '=' {
			return kv[:i], kv[i+1:], true
		}
	}
	return kv, "", false
}

func TestMergedEnvCaseVariantOverlay(t *testing.T) {
	got := MergedEnv(map[string]string{"PATH": "shell"}, map[string]string{"Path": "profile"})
	if runtime.GOOS == "windows" {
		if len(got) != 1 || got[0] != "Path=profile" {
			t.Fatalf("MergedEnv = %v, want [Path=profile] — the profile variant replaces the shell one", got)
		}
	} else if len(got) != 2 {
		t.Fatalf("MergedEnv = %v, want both spellings on POSIX", got)
	}
}

// childExitCommand returns a child that exits with the given code: cmd on
// windows, sh on posix.
func childExitCommand(t *testing.T, code int) (string, []string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		path, err := exec.LookPath("cmd")
		if err != nil {
			t.Fatalf("cmd.exe not on PATH: %v", err)
		}
		return path, []string{"cmd", "/c", "exit", strconv.Itoa(code)}
	}
	path, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("sh not on PATH: %v", err)
	}
	return path, []string{"sh", "-c", "exit " + strconv.Itoa(code)}
}

// TestExecChildPropagatesExitCode pins the child-wait path: the child's exit
// code is ours. Windows always waits; on unix the wait path is coverage-only,
// so the test stands in for a coverage build with a non-empty GOCOVERDIR —
// the default execve path would replace the test process itself.
func TestExecChildPropagatesExitCode(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Setenv("GOCOVERDIR", t.TempDir())
	}
	path, args := childExitCommand(t, 3)
	if code := execChild(io.Discard, path, args, nil); code != 3 {
		t.Fatalf("execChild exit = %d, want 3", code)
	}
	path, args = childExitCommand(t, 0)
	if code := execChild(io.Discard, path, args, nil); code != 0 {
		t.Fatalf("execChild exit = %d, want 0", code)
	}
}

// TestExecChildSpawnFailureReturnsOne: a start that fails writes its reason
// to the writer the caller handed in, as the bare text, and reports 1. The
// message cannot come back as an error — a failed start leaves the process
// alive and past the point of returning — so the writer is the only way out,
// and the launcher adds no prefix of its own.
func TestExecChildSpawnFailureReturnsOne(t *testing.T) {
	var out bytes.Buffer
	if runtime.GOOS == "windows" {
		// A directory as Path is rejected by os/exec before any child starts, a non-ExitError.
		dir := t.TempDir()
		if code := execChild(&out, dir, []string{dir}, nil); code != 1 {
			t.Fatalf("execChild(directory) = %d, want 1", code)
		}
	} else {
		// syscall.Exec failure path: the process survives a bad path. Clear
		// GOCOVERDIR to pin the execve branch — a coverage build sets it and
		// would take the wait path instead.
		t.Setenv("GOCOVERDIR", "")
		bad := "/enver-no-such-binary-xyz"
		if code := execChild(&out, bad, []string{bad}, nil); code != 1 {
			t.Fatalf("execChild(bad path) = %d, want 1", code)
		}
	}
	if written := out.String(); !strings.HasSuffix(written, "\n") || strings.Count(written, "\n") != 1 {
		t.Fatalf("a failed start wrote %q, want one line", written)
	}
}

func TestLookPathEnvUsesMergedPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("executable-bit probe is unix-shaped")
	}
	dir := t.TempDir()
	probe := filepath.Join(dir, "enver-probe-cmd")
	if err := os.WriteFile(probe, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	env := MergedEnv(map[string]string{}, map[string]string{"PATH": dir})
	got, err := lookPathEnv("enver-probe-cmd", env)
	if err != nil {
		t.Fatalf("lookPathEnv: %v", err)
	}
	if got != probe {
		t.Fatalf("lookPathEnv = %q, want %q (resolved against the merged PATH)", got, probe)
	}
}

func TestLookPathEnvIgnoresParentPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("executable-bit probe is unix-shaped")
	}
	dir := t.TempDir()
	probe := filepath.Join(dir, "enver-probe-cmd")
	if err := os.WriteFile(probe, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	// The merged env points somewhere else: the parent's PATH must not
	// rescue the lookup.
	empty := t.TempDir()
	env := MergedEnv(map[string]string{}, map[string]string{"PATH": empty})
	if got, err := lookPathEnv("enver-probe-cmd", env); err == nil {
		t.Fatalf("lookPathEnv = %q, want not-found against the merged PATH", got)
	}
}

// The child's PATH and the PATH argv[0] is looked up by can differ: a PATH a
// remote set reaches the child but does not pick the program.
func TestRunLooksUpByTheLookupEnv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("executable-bit probe is unix-shaped")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "enver-probe-cmd"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	child := MergedEnv(map[string]string{}, map[string]string{"PATH": dir})
	lookup := MergedEnv(map[string]string{}, map[string]string{"PATH": t.TempDir()})
	if _, err := Run([]string{"enver-probe-cmd"}, child, lookup, "p", io.Discard); apperr.CodeOf(err) != 127 {
		t.Fatalf("Run = %v, want not found: the program must be looked up by the lookup env's PATH", err)
	}
}
