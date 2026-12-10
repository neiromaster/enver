package e2e

import (
	"encoding/base64"
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// childPrinter returns a child command that prints the named env var raw
// (no trailing newline beyond the child's own): sh on POSIX, cmd on windows.
// Together with childAbsentProbe these are the only GOOS branches the suite
// is allowed, plus the one in remote_test.go: a live fetch needs a trusted
// certificate, and Go reads SSL_CERT_FILE only on Unix.
func childPrinter(varName string) []string {
	if runtime.GOOS == "windows" {
		return []string{"cmd", "/c", "echo %" + varName + "%"}
	}
	return []string{"sh", "-c", `printf %s "$` + varName + `"`}
}

// childAbsentProbe prints absent only when the named var is empty or unset
// in the child env: a fence must leave nothing behind to detect.
func childAbsentProbe(varName string) []string {
	if runtime.GOOS == "windows" {
		return []string{"cmd", "/c", "if not defined " + varName + " echo absent"}
	}
	return []string{"sh", "-c", `test -z "$` + varName + `" && echo absent`}
}

func TestXPropagatesChildExitCode(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      A: \"1\"\n")
	var child []string
	if runtime.GOOS == "windows" {
		child = []string{"cmd", "/c", "exit", "3"}
	} else {
		child = []string{"sh", "-c", "exit 3"}
	}
	r := s.run(append([]string{"x", "p", "--"}, child...)...)
	if r.ExitCode != 3 {
		t.Fatalf("enver x must propagate the child exit code, got %d, stderr: %s", r.ExitCode, r.Stderr)
	}
}

func TestXPassesResolvedEnvToChild(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      GREETING: hello\n")
	r := s.run(append([]string{"x", "p", "--"}, childPrinter("GREETING")...)...)
	if r.ExitCode != 0 {
		t.Fatalf("exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if got := strings.TrimSpace(r.Stdout); got != "hello" {
		t.Fatalf("child must see the resolved env, got %q (stderr: %s)", got, r.Stderr)
	}
}

func TestXUsesDefaultProfile(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      A: \"1\"\n")
	if r := s.run("default", "p"); r.ExitCode != 0 {
		t.Fatalf("default set failed: %s", r.Stderr)
	}
	r := s.run(append([]string{"x", "--"}, childPrinter("A")...)...)
	if r.ExitCode != 0 || strings.TrimSpace(r.Stdout) != "1" {
		t.Fatalf("x without a profile must use the default, got %d, %q", r.ExitCode, r.Stdout)
	}
}

func TestXInterpolatesEnvReferences(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      RAW: $HOME\n")
	r := s.run(append([]string{"x", "p", "--"}, childPrinter("RAW")...)...)
	if r.ExitCode != 0 || strings.TrimSpace(r.Stdout) != s.home {
		t.Fatalf("$HOME must expand to the sandbox home, got %q (want %q)", r.Stdout, s.home)
	}
}

func TestXNoExpandKeepsLiteral(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      RAW: $HOME\n")
	r := s.run(append([]string{"--no-expand", "x", "p", "--"}, childPrinter("RAW")...)...)
	if r.ExitCode != 0 || strings.TrimSpace(r.Stdout) != "$HOME" {
		t.Fatalf("--no-expand must keep the literal, got %q", r.Stdout)
	}
}

func TestXFenceHidesUnsetFromChild(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  base:\n    env:\n      SECRET: s\n  p:\n    extends: base\n    unset: [SECRET]\n")
	r := s.run(append([]string{"x", "p", "--"}, childAbsentProbe("SECRET")...)...)
	if r.ExitCode != 0 || !strings.Contains(r.Stdout, "absent") {
		t.Fatalf("a fenced var must not reach the child, got %q (stderr: %s)", r.Stdout, r.Stderr)
	}
}

func TestXComposesProfilesLeftToRight(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n" +
		"  base:\n    env:\n      ENDPOINT: from-base\n" +
		"  slotA:\n    env:\n      ENDPOINT: from-a\n      ONLY_A: a\n")
	r := s.run(append([]string{"x", "base", "slotA", "--"}, childPrinter("ENDPOINT")...)...)
	if r.ExitCode != 0 {
		t.Fatalf("exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if got := strings.TrimSpace(r.Stdout); got != "from-a" {
		t.Fatalf("the later profile must override the earlier one, got %q (stderr: %s)", got, r.Stderr)
	}
	probe := s.run(append([]string{"x", "base", "slotA", "--"}, childPrinter("ONLY_A")...)...)
	if probe.ExitCode != 0 || strings.TrimSpace(probe.Stdout) != "a" {
		t.Fatalf("the union of members' keys must reach the child, got %q (stderr: %s)", probe.Stdout, probe.Stderr)
	}
}

func TestXCompositionIgnoresDefault(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n" +
		"  base:\n    env:\n      ENDPOINT: from-base\n" +
		"  slotA:\n    env:\n      ONLY_A: a\n")
	if r := s.run("default", "base"); r.ExitCode != 0 {
		t.Fatalf("default set failed: %s", r.Stderr)
	}
	r := s.run(append([]string{"x", "slotA", "--"}, childAbsentProbe("ENDPOINT")...)...)
	if r.ExitCode != 0 {
		t.Fatalf("exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if got := strings.TrimSpace(r.Stdout); got != "absent" {
		t.Fatalf("an explicit list must replace the default, got ENDPOINT=%q, want absent", got)
	}
}

func TestXMultiProfileNoDashErrors(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  base:\n    env:\n      A: \"1\"\n")
	r := s.run("x", "base", "slotA", "sh")
	if r.ExitCode == 0 {
		t.Fatal("a run line without -- must fail loudly")
	}
	if !strings.Contains(r.Stderr, "missing `--` before the command") {
		t.Fatalf("stderr must explain the missing --, got: %s", r.Stderr)
	}
	if strings.HasPrefix(r.Stderr, "enver: enver") {
		t.Fatalf("the error must not repeat the binary name, got: %s", r.Stderr)
	}
}

// TestXMissingDashSuggestsTheTypedLine: a run line without the dash is
// refused with the line as it was typed, the dash in place, as a command to
// copy. The refusal no longer says how the line was read and no longer
// teaches that profiles are composed before the dash: the fact is one short
// line and the suggested line speaks for itself. The line is never rebuilt
// into one the user did not type: the first word is the profile and every
// other word, in its order, is the command.
func TestXMissingDashSuggestsTheTypedLine(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  base:\n    env:\n      A: \"1\"\n")
	r := s.run("x", "base", "slotA", "offline", "claude")
	if r.ExitCode != 2 {
		t.Fatalf("a run line without -- is a usage mistake, got exit %d; stderr: %s", r.ExitCode, r.Stderr)
	}
	want := "enver x: missing `--` before the command\n  hint: enver x base -- slotA offline claude\n"
	if r.Stderr != want {
		t.Errorf("stderr = %q, want %q", r.Stderr, want)
	}
	if r.Stdout != "" {
		t.Errorf("stdout must stay empty on a refusal: %q", r.Stdout)
	}
}

func TestXInheritedUnsetStillFences(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  base:\n    env:\n      A: from-base\n  leaf:\n    extends: [base]\n    unset: [A]\n")
	r := s.run(append([]string{"x", "leaf", "--"}, childAbsentProbe("A")...)...)
	if r.ExitCode != 0 || !strings.Contains(r.Stdout, "absent") {
		t.Fatalf("a fence inherited along the chain must stay carried to the child, got %q (stderr: %s)", r.Stdout, r.Stderr)
	}
}

func TestXChildRedefinitionBeatsInheritedUnset(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  base:\n    env:\n      A: from-base\n  mid:\n    extends: [base]\n    unset: [A]\n  leaf:\n    extends: [mid]\n    env:\n      A: from-leaf\n")
	r := s.run(append([]string{"x", "leaf", "--"}, childPrinter("A")...)...)
	if r.ExitCode != 0 {
		t.Fatalf("exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if got := strings.TrimSpace(r.Stdout); got != "from-leaf" {
		t.Fatalf("a closer redefinition must override the inherited unset, got %q (stderr: %s)", got, r.Stderr)
	}
}

func TestXStripsEnverKeyFromChild(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      A: \"1\"\n")
	s.setEnv("ENVER_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	r := s.run(append([]string{"x", "p", "--"}, childAbsentProbe("ENVER_KEY")...)...)
	if r.ExitCode != 0 || !strings.Contains(r.Stdout, "absent") {
		t.Fatalf("ENVER_KEY must not reach the child, got %d, %q, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
	if !strings.Contains(r.Stderr, "ENVER_FORWARD_KEY=1 to forward it") {
		t.Fatalf("stripping a set key must print the forwarding hint, stderr: %s", r.Stderr)
	}
}

func TestXKeepsEnverKeyOutOfInterpolation(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      X: \"a${ENVER_KEY}b\"\n")
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	s.setEnv("ENVER_KEY", key)
	r := s.run(append([]string{"x", "p", "--"}, childPrinter("X")...)...)
	if r.ExitCode != 0 {
		t.Fatalf("exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if strings.Contains(r.Stdout, key) || strings.TrimSpace(r.Stdout) != "ab" {
		t.Fatalf("ENVER_KEY must not be reachable through interpolation, child X = %q", r.Stdout)
	}
	if !strings.Contains(r.Stderr, "not available to $VAR interpolation") {
		t.Fatalf("the strip notice must mention interpolation, stderr: %s", r.Stderr)
	}
}

func TestXForwardKeyMaterializesKeyFileKey(t *testing.T) {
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
	s.setEnv("ENVER_FORWARD_KEY", "1")
	r := s.run(append([]string{"x", "p", "--"}, childPrinter("ENVER_KEY")...)...)
	if r.ExitCode != 0 {
		t.Fatalf("exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if got := strings.TrimSpace(r.Stdout); got != cache.Key {
		t.Fatalf("the key-file key must be materialized as the child ENVER_KEY, got %q, want %q", got, cache.Key)
	}
	if strings.Contains(r.Stderr, "ENVER_FORWARD_KEY") {
		t.Fatalf("an explicit opt-in must not print the strip hint, stderr: %s", r.Stderr)
	}
}

// TestAliasesKeepProfileNamesAddressable pins that a profile named like an
// alias stays reachable: "enver x run" and "enver run run" both select the
// profile, and the aliases themselves work.
func TestAliasesKeepProfileNamesAddressable(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("default: other\nprofiles:\n  run:\n    env:\n      WHO: run-profile\n  other:\n    env:\n      WHO: other-profile\n")
	for _, args := range [][]string{{"x", "run", "--"}, {"run", "run", "--"}} {
		r := s.run(append(args, childPrinter("WHO")...)...)
		if r.ExitCode != 0 || strings.TrimSpace(r.Stdout) != "run-profile" {
			t.Fatalf("enver %v: exit %d, WHO = %q, stderr: %s", args, r.ExitCode, r.Stdout, r.Stderr)
		}
	}
	r := s.run(append([]string{"run", "--"}, childPrinter("WHO")...)...)
	if r.ExitCode != 0 || strings.TrimSpace(r.Stdout) != "other-profile" {
		t.Fatalf("enver run -- with no profile must use the default, got %q, stderr: %s", r.Stdout, r.Stderr)
	}
	if r := s.run("ls"); r.ExitCode != 0 || !strings.Contains(r.Stdout, "run") {
		t.Fatalf("enver ls: exit %d, %s%s", r.ExitCode, r.Stdout, r.Stderr)
	}
	if r := s.run("cp", "other", "copy"); r.ExitCode != 0 {
		t.Fatalf("enver cp: %s", r.Stderr)
	}
	if r := s.run("mv", "copy", "moved"); r.ExitCode != 0 {
		t.Fatalf("enver mv: %s", r.Stderr)
	}
	if r := s.run("rm", "moved", "-y"); r.ExitCode != 0 {
		t.Fatalf("enver rm: %s", r.Stderr)
	}
	if r := s.run("show", "moved"); r.ExitCode == 0 {
		t.Fatal("rm did not remove the profile")
	}
}

// TestXExportsEnverProfile pins that the child learns which profiles it runs
// under, as the same label the tab title carries, and that enver's value
// beats one the profile sets itself, with a warning.
func TestXExportsEnverProfile(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("default: a\nprofiles:\n  a:\n    env:\n      A: \"1\"\n  b:\n    env:\n      ENVER_PROFILE: mine\n")
	cases := []struct {
		args       []string
		want, warn string
	}{
		{[]string{"x", "--"}, "a", ""},
		{[]string{"x", "a", "b", "--"}, "a+b", "profile sets ENVER_PROFILE"},
	}
	for _, c := range cases {
		s.setEnv("ENVER_PROFILE", "from-shell")
		r := s.run(append(c.args, childPrinter("ENVER_PROFILE")...)...)
		if r.ExitCode != 0 || strings.TrimSpace(r.Stdout) != c.want {
			t.Fatalf("enver %v: exit %d, ENVER_PROFILE = %q, stderr: %s", c.args, r.ExitCode, r.Stdout, r.Stderr)
		}
		if c.warn != "" && !strings.Contains(r.Stderr, c.warn) {
			t.Fatalf("enver %v must warn %q, stderr: %s", c.args, c.warn, r.Stderr)
		}
		if c.warn == "" && strings.Contains(r.Stderr, "ENVER_PROFILE") {
			t.Fatalf("enver %v must not warn, stderr: %s", c.args, r.Stderr)
		}
	}
}

// TestCompletionInstallBash installs the bash script into the sandbox data
// directory and runs it again: the second run changes nothing.
func TestCompletionInstallBash(t *testing.T) {
	s := newSandbox(t)
	data := filepath.Join(s.home, "data")
	s.setEnv("XDG_DATA_HOME", data)
	want := filepath.Join(data, "bash-completion", "completions", "enver")
	if r := s.run("completion", "install", "--shell", "bash", "--print-path"); strings.TrimSpace(r.Stdout) != want {
		t.Fatalf("--print-path = %q, stderr %s", r.Stdout, r.Stderr)
	}
	for range 2 {
		if r := s.run("completion", "install", "--shell", "bash"); r.ExitCode != 0 || !strings.Contains(r.Stdout, want) {
			t.Fatalf("install: exit %d, %s%s", r.ExitCode, r.Stdout, r.Stderr)
		}
	}
	if !strings.Contains(s.readFile(want), "complete") {
		t.Fatal("the installed file is not a bash completion script")
	}
}
