package e2e

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// hookFixture is the config the shell hook scenarios run against.
const hookFixture = `profiles:
  anth:
    env:
      ANTHROPIC_API_KEY: sk-anth
      ANTHROPIC_SMALL_FAST_MODEL: claude-haiku
      ONLY_ANTH: "1"
  glm:
    env:
      ANTHROPIC_API_KEY: sk-glm
    unset:
      - ANTHROPIC_SMALL_FAST_MODEL
  plain:
    env:
      A: "1 $HOME"
      B: "two"
  p:
    env:
      CHILD_ONLY: pval
`

func hookSandbox(t *testing.T) *sandbox {
	t.Helper()
	s := newSandbox(t)
	s.writeGlobal(hookFixture)
	return s
}

func TestBashHookUseKeepsStatePrivateWithAllexport(t *testing.T) {
	for _, tc := range []struct{ name, shell, setup, mode string }{
		{"allexport", "bash", "set -a", "[[ $- == *a* ]]"},
		{"default", "bash", "", "[[ $- != *a* ]]"},
		{"zsh", "zsh", "export BASH_VERSION=5.3", "[[ $- != *a* ]]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin, err := exec.LookPath(tc.shell)
			if err != nil {
				t.Skipf("%s not found", tc.shell)
			}
			h := hookShell{name: tc.shell, bin: bin}
			s := hookSandbox(t)
			s.writeGlobal(`profiles:
  p: {env: {A: new}}
  q: {env: {A: next}}
`)
			script := h.connect() + tc.setup + `
A=old
check() {
  ` + tc.mode + ` || exit 10
  [[ $(enver current) == "$1" ]] || exit 11
  [[ $A == "$2" ]] || exit 12
  sh -c 'test "$A" = "$1"' sh "$2" || exit 13
  sh -c 'test -z "${ENVER_PROFILE+x}${ENVER_EXPORTED+x}${ENVER_SAVED+x}"' || exit 14
}
enver use p || exit 20
check p new
enver use q || exit 21
check q next
enver off || exit 22
check none old
`
			r := h.run(t, s, script)
			if r.code == 14 {
				t.Fatal("child inherited hook state")
			}
			if r.code != 0 || r.stderr != "" {
				t.Fatalf("hook scenario failed (exit %d, stderr present: %t)", r.code, r.stderr != "")
			}
		})
	}
}

type hookShell struct {
	name string
	bin  string
}

// hookShells lists the shells installed on this host that the hook supports.
func hookShells(t *testing.T) []hookShell {
	t.Helper()
	var shells []hookShell
	for _, name := range []string{"bash", "zsh", "fish", "pwsh"} {
		path, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		shells = append(shells, hookShell{name: name, bin: path})
	}
	if len(shells) == 0 {
		t.Skip("no supported shell found on this host")
	}
	return shells
}

func forEachHookShell(t *testing.T, body func(t *testing.T, h hookShell)) {
	t.Helper()
	for _, h := range hookShells(t) {
		t.Run(h.name, func(t *testing.T) {
			body(t, h)
		})
	}
}

// hookShellEnv is the clean environment a hook scenario runs in: no inherited
// ENVER_ variables or fixture values, only the home and config root of the
// sandbox.
func hookShellEnv(s *sandbox) []string {
	env := []string{
		"HOME=" + s.home,
		"USERPROFILE=" + s.home,
		"XDG_CONFIG_HOME=" + filepath.Join(s.home, ".config"),
	}
	if runtime.GOOS == "windows" {
		for _, k := range []string{"SystemRoot", "ComSpec", "PATHEXT", "TEMP", "TMP", "WINDIR", "APPDATA", "LOCALAPPDATA"} {
			if v := os.Getenv(k); v != "" {
				env = append(env, k+"="+v)
			}
		}
		if v := os.Getenv("PATH"); v != "" {
			env = append(env, pathEnvKey()+"="+v)
		}
	} else {
		env = append(env, "PATH=/usr/bin:/bin:/usr/sbin:/sbin")
	}
	// The coverage-instrumented binary of the coverage run flushes through
	// GOCOVERDIR; dropping it would print a warning into the redirected
	// stderr these tests read.
	if v := os.Getenv("GOCOVERDIR"); v != "" {
		env = append(env, "GOCOVERDIR="+v)
	}
	return env
}

type hookResult struct {
	stdout string
	stderr string
	code   int
}

func (h hookShell) command(ctx context.Context, t *testing.T, script string) *exec.Cmd {
	t.Helper()
	switch h.name {
	case "bash":
		return exec.CommandContext(ctx, h.bin, "--norc", "--noprofile", "-c", script)
	case "zsh":
		return exec.CommandContext(ctx, h.bin, "-f", "-c", script)
	case "fish":
		return exec.CommandContext(ctx, h.bin, "--no-config", "-c", script)
	case "pwsh":
		dir := t.TempDir()
		file := filepath.Join(dir, "scenario.ps1")
		if err := os.WriteFile(file, []byte("\uFEFF"+script), 0o600); err != nil {
			t.Fatal(err)
		}
		return exec.CommandContext(ctx, h.bin, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", file)
	}
	t.Fatalf("unknown hook shell %q", h.name)
	return nil
}

func (h hookShell) run(t *testing.T, s *sandbox, script string) hookResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := h.command(ctx, t, script)
	cmd.Dir = s.project
	cmd.Env = hookShellEnv(s)
	var out, errB bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errB
	err := cmd.Run()
	if ctx.Err() != nil {
		t.Fatalf("%s script hung past the timeout", h.name)
	}
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("%s: %v", h.name, err)
		}
		code = ee.ExitCode()
	}
	return hookResult{stdout: ansiCSI.ReplaceAllString(out.String(), ""), stderr: errB.String(), code: code}
}

func posixQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func fishQuoteE2E(value string) string {
	return "'" + strings.ReplaceAll(strings.ReplaceAll(value, `\`, `\\`), "'", `\'`) + "'"
}

func (h hookShell) connect() string {
	switch h.name {
	case "bash":
		return "eval \"$(" + posixQuote(filepath.ToSlash(enverBin)) + " hook bash)\"\n"
	case "zsh":
		return "eval \"$(" + posixQuote(filepath.ToSlash(enverBin)) + " hook zsh)\"\n"
	case "fish":
		return "eval \"$(" + fishQuoteE2E(filepath.ToSlash(enverBin)) + " hook fish)\"\n"
	default:
		return "Invoke-Expression ((& " + psQuote(enverBin) + " hook pwsh) -join \"`n\")\n"
	}
}

// mustRun is the command followed by an exit with its status when it failed,
// so a broken step ends the scenario with its own code.
func (h hookShell) mustRun(cmd string) string {
	switch h.name {
	case "bash", "zsh":
		return cmd + " || exit $?\n"
	case "fish":
		return cmd + "; or exit $status\n"
	default:
		return cmd + "\nif ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }\n"
	}
}

// captureRun runs cmd with its streams in out.txt and err.txt of the project
// directory and records its exit code under "rc".
func (h hookShell) captureRun(cmd string) string {
	switch h.name {
	case "bash", "zsh":
		return cmd + " >out.txt 2>err.txt\n" +
			"printf '%s' $'\\x1e' 'rc' $'\\x1f' 1 $'\\x1f' \"$?\" $'\\x1e'\n"
	case "fish":
		return cmd + " >out.txt 2>err.txt\n" +
			"set -l __rc $status\n" +
			"printf '%s' \\x1e 'rc' \\x1f 1 \\x1f \"$__rc\" \\x1e\n"
	default:
		return cmd + " >out.txt 2>err.txt\n" +
			"$__rc = $LASTEXITCODE\n" +
			"[Console]::Out.Write([char]30 + 'rc' + [char]31 + '1' + [char]31 + [string]$__rc + [char]30)\n"
	}
}

// exportVar gives the shell an exported variable before the hook is loaded.
func (h hookShell) exportVar(key, value string) string {
	switch h.name {
	case "bash", "zsh":
		return "export " + key + "=" + posixQuote(value) + "\n"
	case "fish":
		return "set -gx " + key + " " + fishQuoteE2E(value) + "\n"
	default:
		return "$env:" + key + " = " + psQuote(value) + "\n"
	}
}

func (h hookShell) emitVar(key string) string {
	return h.emitVarLabel(key, key)
}

func (h hookShell) emitVarLabel(label, key string) string {
	switch h.name {
	case "bash", "zsh":
		return "printf '%s' $'\\x1e' '" + label + "' $'\\x1f' \"${" + key + "+1}\" $'\\x1f' \"${" + key + "-}\" $'\\x1e'\n"
	case "fish":
		return "printf '%s' \\x1e '" + label + "' \\x1f \"$(set -q " + key + "; and echo 1; or echo 0)\" \\x1f \"$" + key + "\" \\x1e\n"
	default:
		return "[Console]::Out.Write([char]30 + '" + label + "' + [char]31 + [string](Test-Path Env:" + key + ") + [char]31 + [string]$env:" + key + " + [char]30)\n"
	}
}

func (h hookShell) emitState(key string) string {
	return h.emitStateLabel(key, key)
}

func (h hookShell) emitStateLabel(label, key string) string {
	if h.name != "pwsh" {
		return h.emitVarLabel(label, key)
	}
	return "[Console]::Out.Write([char]30 + '" + label + "' + [char]31 + [string]($null -ne (Get-Variable -Name '" + key + "' -Scope Global -ErrorAction SilentlyContinue)) + [char]31 + [string]((Get-Variable -Name '" + key + "' -Scope Global -ErrorAction SilentlyContinue).Value) + [char]30)\n"
}

// dumpState writes the raw state variable to a file of the project: the
// observation records cannot carry it, since its bytes include the record
// separators.
func (h hookShell) dumpState(file string) string {
	if h.name == "pwsh" {
		return "[System.IO.File]::WriteAllText('" + file + "', [string]$global:ENVER_SAVED)\n"
	}
	return "printf '%s' \"$ENVER_SAVED\" > " + file + "\n"
}

// captureValue runs cmd, trims its trailing newline and records its stdout
// under label.
func (h hookShell) captureValue(label, cmd string) string {
	switch h.name {
	case "bash", "zsh":
		return "__val=$(" + cmd + " 2>/dev/null)\n" +
			"printf '%s' $'\\x1e' '" + label + "' $'\\x1f' 1 $'\\x1f' \"$__val\" $'\\x1e'\n"
	case "fish":
		return "set -l __val (" + cmd + " 2>/dev/null)\n" +
			"printf '%s' \\x1e '" + label + "' \\x1f 1 \\x1f \"$__val\" \\x1e\n"
	default:
		return "$__val = (& { " + cmd + " } 2>$null)\n" +
			"[Console]::Out.Write([char]30 + '" + label + "' + [char]31 + '1' + [char]31 + [string]$__val + [char]30)\n"
	}
}

// typeCheck is a command that prints "present" or "absent" for the named
// shell command.
func (h hookShell) typeCheck(cmd string) string {
	switch h.name {
	case "bash", "zsh":
		return "if type " + cmd + " >/dev/null 2>&1; then echo present; else echo absent; fi"
	case "fish":
		return "if type -q " + cmd + "; echo present; else; echo absent; end"
	default:
		return "if (Get-Command " + cmd + " -ErrorAction SilentlyContinue) { 'present' } else { 'absent' }"
	}
}

// envDumpCommand is a child command that prints its environment. In the
// Windows shells other than pwsh, sh is the POSIX shell Git for Windows ships:
// cmd's /c would be rewritten to a drive path by the shell's argument
// conversion.
func (h hookShell) envDumpCommand() string {
	if h.name == "pwsh" && runtime.GOOS == "windows" {
		return "cmd /c set"
	}
	return "sh -c env"
}

// failCommand is a child command that exits with code 7.
func (h hookShell) failCommand() string {
	if h.name == "pwsh" && runtime.GOOS == "windows" {
		return "cmd /c exit 7"
	}
	return `sh -c "exit 7"`
}

const (
	hookRecSep = "\x1e"
	hookFldSep = "\x1f"
)

type hookObs struct {
	set   bool
	value string
}

func parseHookObs(t *testing.T, raw string) map[string]hookObs {
	t.Helper()
	obs := map[string]hookObs{}
	for _, rec := range strings.Split(raw, hookRecSep) {
		if rec == "" {
			continue
		}
		key, rest, ok := strings.Cut(rec, hookFldSep)
		if !ok {
			t.Fatalf("record %q has no field separator", rec)
		}
		flag, value, ok := strings.Cut(rest, hookFldSep)
		if !ok {
			t.Fatalf("record %q has no value", rec)
		}
		var set bool
		switch flag {
		case "1", "True", "true", "present":
			set = true
		case "0", "False", "false", "":
			set = false
		default:
			t.Fatalf("record %q: unknown presence flag %q", key, flag)
		}
		obs[key] = hookObs{set: set, value: value}
	}
	return obs
}

func runHookScript(t *testing.T, h hookShell, s *sandbox, script string) (hookResult, map[string]hookObs) {
	t.Helper()
	r := h.run(t, s, script)
	if r.code != 0 {
		t.Fatalf("%s script exited %d\nstdout:\n%s\nstderr:\n%s", h.name, r.code, r.stdout, r.stderr)
	}
	return r, parseHookObs(t, r.stdout)
}

func checkObsValue(t *testing.T, obs map[string]hookObs, key, want string) {
	t.Helper()
	got, ok := obs[key]
	if !ok {
		t.Fatalf("no observation %q", key)
	}
	if !got.set || got.value != want {
		t.Errorf("%s = %q (set %v), want %q", key, got.value, got.set, want)
	}
}

func checkObsUnset(t *testing.T, obs map[string]hookObs, key string) {
	t.Helper()
	got, ok := obs[key]
	if !ok {
		t.Fatalf("no observation %q", key)
	}
	if got.set {
		t.Errorf("%s is set to %q, want unset", key, got.value)
	}
}

func sandboxFile(t *testing.T, s *sandbox, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(s.project, name))
	if err != nil {
		if os.IsNotExist(err) {
			return ""
		}
		t.Fatal(err)
	}
	// PowerShell on Windows writes CRLF to a redirected stderr; the messages
	// are compared as written.
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}

func parseEnvLines(raw string) map[string]string {
	env := map[string]string{}
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok && k != "" {
			env[k] = v
		}
	}
	return env
}

// parseExportBash reads the simple `export K='V'` lines the export command
// prints for the fixture.
func parseExportBash(t *testing.T, out string) map[string]string {
	t.Helper()
	env := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		rest, ok := strings.CutPrefix(line, "export ")
		if !ok {
			continue
		}
		k, v, ok := strings.Cut(rest, "=")
		if !ok || len(v) < 2 || v[0] != '\'' || v[len(v)-1] != '\'' {
			t.Fatalf("unexpected export line %q", line)
		}
		env[k] = strings.ReplaceAll(v[1:len(v)-1], `'\''`, "'")
	}
	return env
}

// parseSavedState decodes ENVER_SAVED into key/value pairs, refusing a
// duplicated key: a second use must not append the same entry again.
func parseSavedState(t *testing.T, raw string) map[string]string {
	t.Helper()
	saved := map[string]string{}
	for _, entry := range strings.Split(raw, hookRecSep) {
		if entry == "" {
			continue
		}
		k, v, ok := strings.Cut(entry, hookFldSep)
		if !ok {
			t.Fatalf("ENVER_SAVED entry %q has no separator", entry)
		}
		if _, dup := saved[k]; dup {
			t.Fatalf("ENVER_SAVED repeats key %q: %q", k, raw)
		}
		saved[k] = v
	}
	return saved
}

func TestShellHookUseSwitchesProfiles(t *testing.T) {
	forEachHookShell(t, func(t *testing.T, h hookShell) {
		s := hookSandbox(t)
		script := h.connect() +
			h.mustRun("enver use anth") +
			h.mustRun("enver use glm") +
			h.emitVar("ANTHROPIC_API_KEY") +
			h.emitVar("ANTHROPIC_SMALL_FAST_MODEL") +
			h.emitVar("ONLY_ANTH") +
			h.captureValue("current", "enver current")
		_, obs := runHookScript(t, h, s, script)
		checkObsValue(t, obs, "ANTHROPIC_API_KEY", "sk-glm")
		checkObsUnset(t, obs, "ANTHROPIC_SMALL_FAST_MODEL")
		checkObsUnset(t, obs, "ONLY_ANTH")
		checkObsValue(t, obs, "current", "glm")
	})
}

func TestShellHookOffRestoresShellValue(t *testing.T) {
	forEachHookShell(t, func(t *testing.T, h hookShell) {
		s := hookSandbox(t)
		script := h.exportVar("ANTHROPIC_API_KEY", "my-own-key") +
			h.connect() +
			h.mustRun("enver use glm") +
			h.mustRun("enver off") +
			h.emitVar("ANTHROPIC_API_KEY") +
			h.emitState("ENVER_PROFILE") +
			h.emitState("ENVER_EXPORTED") +
			h.emitState("ENVER_SAVED")
		_, obs := runHookScript(t, h, s, script)
		checkObsValue(t, obs, "ANTHROPIC_API_KEY", "my-own-key")
		for _, k := range []string{"ENVER_PROFILE", "ENVER_EXPORTED", "ENVER_SAVED"} {
			checkObsUnset(t, obs, k)
		}
	})
}

func TestShellHookOffDropsState(t *testing.T) {
	forEachHookShell(t, func(t *testing.T, h hookShell) {
		s := hookSandbox(t)
		script := h.connect() +
			h.mustRun("enver use glm") +
			h.mustRun("enver off") +
			h.emitState("ENVER_PROFILE") +
			h.emitState("ENVER_EXPORTED") +
			h.emitState("ENVER_SAVED")
		_, obs := runHookScript(t, h, s, script)
		for _, k := range []string{"ENVER_PROFILE", "ENVER_EXPORTED", "ENVER_SAVED"} {
			checkObsUnset(t, obs, k)
		}
	})
}

func TestShellHookOffWithoutUseChangesNothing(t *testing.T) {
	forEachHookShell(t, func(t *testing.T, h hookShell) {
		s := hookSandbox(t)
		script := h.exportVar("KEEP_ME", "1") +
			h.connect() +
			h.captureRun("enver off") +
			h.emitVar("KEEP_ME") +
			h.emitState("ENVER_PROFILE") +
			h.emitState("ENVER_EXPORTED") +
			h.emitState("ENVER_SAVED")
		_, obs := runHookScript(t, h, s, script)
		if rc := obs["rc"].value; rc != "0" {
			t.Errorf("off exit = %s, want 0; stderr: %s", rc, sandboxFile(t, s, "err.txt"))
		}
		if out := sandboxFile(t, s, "out.txt"); out != "" {
			t.Errorf("off stdout = %q, want empty", out)
		}
		if errText := sandboxFile(t, s, "err.txt"); errText != "" {
			t.Errorf("off stderr = %q, want empty", errText)
		}
		checkObsValue(t, obs, "KEEP_ME", "1")
		for _, k := range []string{"ENVER_PROFILE", "ENVER_EXPORTED", "ENVER_SAVED"} {
			checkObsUnset(t, obs, k)
		}
	})
}

func TestShellHookUseFailureLeavesStateAlone(t *testing.T) {
	forEachHookShell(t, func(t *testing.T, h hookShell) {
		s := newSandbox(t)
		s.writeGlobal("profiles:\n  anth:\n    env:\n      ANTHROPIC_API_KEY: sk-anth\n")
		script := h.connect() +
			h.mustRun("enver use anth") +
			h.captureRun("enver use glm") +
			h.emitVar("ANTHROPIC_API_KEY") +
			h.captureValue("current", "enver current")
		_, obs := runHookScript(t, h, s, script)
		if rc := obs["rc"].value; rc == "0" {
			t.Errorf("failed use exited 0")
		}
		if out := sandboxFile(t, s, "out.txt"); out != "" {
			t.Errorf("failed use wrote stdout: %q", out)
		}
		if errText := sandboxFile(t, s, "err.txt"); !strings.Contains(errText, `profile "glm" not found`) {
			t.Errorf("stderr = %q, want the missing profile message", errText)
		}
		checkObsValue(t, obs, "ANTHROPIC_API_KEY", "sk-anth")
		checkObsValue(t, obs, "current", "anth")
	})
}

func TestShellHookUseIsQuietAboutUntrustedFile(t *testing.T) {
	forEachHookShell(t, func(t *testing.T, h hookShell) {
		s := hookSandbox(t)
		s.writeLocalUntrusted("profiles:\n  proj:\n    env:\n      LOCAL_ONLY: \"1\"\n")
		script := h.connect() +
			h.captureRun("enver use glm") +
			h.emitVar("ANTHROPIC_API_KEY")
		_, obs := runHookScript(t, h, s, script)
		if rc := obs["rc"].value; rc != "0" {
			t.Errorf("use exit = %s, want 0; stderr: %s", rc, sandboxFile(t, s, "err.txt"))
		}
		if out := sandboxFile(t, s, "out.txt"); out != "" {
			t.Errorf("use stdout = %q, want empty", out)
		}
		if errText := sandboxFile(t, s, "err.txt"); errText != "" {
			t.Errorf("use stderr = %q, want empty", errText)
		}
		checkObsValue(t, obs, "ANTHROPIC_API_KEY", "sk-glm")
	})
}

func TestShellHookUseRefusesProfileOnlyInUntrustedFile(t *testing.T) {
	forEachHookShell(t, func(t *testing.T, h hookShell) {
		s := hookSandbox(t)
		s.writeLocalUntrusted("profiles:\n  proj:\n    env:\n      LOCAL_ONLY: \"1\"\n")
		script := h.connect() +
			h.captureRun("enver use proj") +
			h.emitVar("ANTHROPIC_API_KEY") +
			h.emitState("ENVER_PROFILE")
		_, obs := runHookScript(t, h, s, script)
		if rc := obs["rc"].value; rc != "3" {
			t.Errorf("use exit = %s, want 3; stderr: %s", rc, sandboxFile(t, s, "err.txt"))
		}
		if out := sandboxFile(t, s, "out.txt"); out != "" {
			t.Errorf("use stdout = %q, want empty", out)
		}
		errText := sandboxFile(t, s, "err.txt")
		if want := "enver: profile \"proj\" not found\n  hint: enver allow\n"; errText != want {
			t.Errorf("use stderr = %q, want %q", errText, want)
		}
		if strings.Contains(errText, "ignoring untrusted") {
			t.Errorf("stderr still carries the untrusted notice: %q", errText)
		}
		checkObsUnset(t, obs, "ANTHROPIC_API_KEY")
		checkObsUnset(t, obs, "ENVER_PROFILE")
	})
}

func TestShellHookUseComposesProfilesLikeX(t *testing.T) {
	forEachHookShell(t, func(t *testing.T, h hookShell) {
		s := hookSandbox(t)
		script := h.connect() +
			h.mustRun("enver use anth glm") +
			h.emitVar("ANTHROPIC_API_KEY") +
			h.emitVar("ANTHROPIC_SMALL_FAST_MODEL") +
			h.emitVar("ONLY_ANTH") +
			h.captureValue("current", "enver current")
		_, obs := runHookScript(t, h, s, script)
		checkObsValue(t, obs, "current", "anth+glm")
		xr := s.run("export", "anth", "glm")
		if xr.ExitCode != 0 {
			t.Fatalf("export anth glm: exit %d, stderr: %s", xr.ExitCode, xr.Stderr)
		}
		want := parseExportBash(t, xr.Stdout)
		for _, k := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_SMALL_FAST_MODEL", "ONLY_ANTH"} {
			if v, ok := want[k]; ok {
				checkObsValue(t, obs, k, v)
			} else {
				checkObsUnset(t, obs, k)
			}
		}
	})
}

func TestShellHookUseExpandsHomeLikeExport(t *testing.T) {
	forEachHookShell(t, func(t *testing.T, h hookShell) {
		s := hookSandbox(t)
		script := h.connect() +
			h.mustRun("enver use plain") +
			h.emitVar("A") +
			h.emitVar("B")
		_, obs := runHookScript(t, h, s, script)
		checkObsValue(t, obs, "A", "1 "+s.home)
		checkObsValue(t, obs, "B", "two")
	})
}

func TestShellHookUseAndOffKeepSpecialValues(t *testing.T) {
	forEachHookShell(t, func(t *testing.T, h hookShell) {
		s := newSandbox(t)
		s.writeGlobal("profiles:\n  nasty:\n    env:\n      V: \"it's\\ntwo\"\n")
		before := "prev 'x'\nline"
		script := h.exportVar("V", before) +
			h.connect() +
			h.mustRun("enver use nasty") +
			h.emitVarLabel("used", "V") +
			h.mustRun("enver off") +
			h.emitVarLabel("restored", "V")
		_, obs := runHookScript(t, h, s, script)
		checkObsValue(t, obs, "used", "it's\ntwo")
		checkObsValue(t, obs, "restored", before)
	})
}

func TestShellHookUseTwiceKeepsSavedValues(t *testing.T) {
	forEachHookShell(t, func(t *testing.T, h hookShell) {
		s := hookSandbox(t)
		script := h.exportVar("ANTHROPIC_API_KEY", "my-own-key") +
			h.connect() +
			h.mustRun("enver use glm") +
			h.dumpState("saved1.bin") +
			h.mustRun("enver use glm") +
			h.dumpState("saved2.bin") +
			h.emitVar("ANTHROPIC_API_KEY") +
			h.captureValue("current", "enver current")
		_, obs := runHookScript(t, h, s, script)
		saved1 := sandboxFile(t, s, "saved1.bin")
		saved2 := sandboxFile(t, s, "saved2.bin")
		if saved1 != saved2 {
			t.Errorf("second use changed ENVER_SAVED:\nfirst:  %q\nsecond: %q", saved1, saved2)
		}
		saved := parseSavedState(t, saved2)
		if len(saved) != 2 {
			t.Errorf("ENVER_SAVED has %d keys, want 2: %q", len(saved), saved)
		}
		if saved["ANTHROPIC_API_KEY"] != "my-own-key" {
			t.Errorf("saved ANTHROPIC_API_KEY = %q, want my-own-key", saved["ANTHROPIC_API_KEY"])
		}
		if v, ok := saved["ANTHROPIC_SMALL_FAST_MODEL"]; !ok || v != "" {
			t.Errorf("saved ANTHROPIC_SMALL_FAST_MODEL = %q (present %v), want empty", v, ok)
		}
		checkObsValue(t, obs, "ANTHROPIC_API_KEY", "sk-glm")
		checkObsValue(t, obs, "current", "glm")
	})
}

func TestShellHookPassesXThrough(t *testing.T) {
	forEachHookShell(t, func(t *testing.T, h hookShell) {
		s := hookSandbox(t)
		script := h.connect() +
			h.mustRun("enver use anth") +
			h.mustRun("enver x p -- "+h.envDumpCommand()+" > childenv.txt") +
			h.captureRun("enver x p -- "+h.failCommand()) +
			h.emitVar("ANTHROPIC_API_KEY")
		_, obs := runHookScript(t, h, s, script)
		child := parseEnvLines(sandboxFile(t, s, "childenv.txt"))
		if child["ENVER_PROFILE"] != "p" {
			t.Errorf("child ENVER_PROFILE = %q, want p", child["ENVER_PROFILE"])
		}
		if rc := obs["rc"].value; rc != "7" {
			t.Errorf("child exit code = %s, want 7; stderr: %s", rc, sandboxFile(t, s, "err.txt"))
		}
		checkObsValue(t, obs, "ANTHROPIC_API_KEY", "sk-anth")
	})
}

func TestShellHookUseWithoutProfileUsesDefault(t *testing.T) {
	forEachHookShell(t, func(t *testing.T, h hookShell) {
		s := newSandbox(t)
		s.writeGlobal("default: glm\n" + hookFixture)
		script := h.connect() +
			h.mustRun("enver use") +
			h.emitVar("ANTHROPIC_API_KEY") +
			h.emitVar("ANTHROPIC_SMALL_FAST_MODEL") +
			h.captureValue("current", "enver current")
		_, obs := runHookScript(t, h, s, script)
		checkObsValue(t, obs, "ANTHROPIC_API_KEY", "sk-glm")
		checkObsUnset(t, obs, "ANTHROPIC_SMALL_FAST_MODEL")
		checkObsValue(t, obs, "current", "glm")
	})
}

func TestShellHookUseWithoutDefaultIsRefused(t *testing.T) {
	forEachHookShell(t, func(t *testing.T, h hookShell) {
		s := hookSandbox(t)
		script := h.connect() +
			h.captureRun("enver use") +
			h.emitVar("ANTHROPIC_API_KEY") +
			h.emitState("ENVER_PROFILE") +
			h.emitState("ENVER_EXPORTED") +
			h.emitState("ENVER_SAVED")
		_, obs := runHookScript(t, h, s, script)
		if rc := obs["rc"].value; rc != "3" {
			t.Errorf("use exit = %s, want 3; stderr: %s", rc, sandboxFile(t, s, "err.txt"))
		}
		if out := sandboxFile(t, s, "out.txt"); out != "" {
			t.Errorf("use stdout = %q, want empty", out)
		}
		if want := "enver: no default profile\n  hint: enver default <profile>\n"; sandboxFile(t, s, "err.txt") != want {
			t.Errorf("use stderr = %q, want %q", sandboxFile(t, s, "err.txt"), want)
		}
		checkObsUnset(t, obs, "ANTHROPIC_API_KEY")
		for _, k := range []string{"ENVER_PROFILE", "ENVER_EXPORTED", "ENVER_SAVED"} {
			checkObsUnset(t, obs, k)
		}
	})
}

func TestShellHookStateStaysOutOfChildEnv(t *testing.T) {
	forEachHookShell(t, func(t *testing.T, h hookShell) {
		s := hookSandbox(t)
		script := h.connect() +
			h.mustRun("enver use glm") +
			h.mustRun(h.envDumpCommand()+" > childenv.txt") +
			h.dumpState("saved.bin")
		runHookScript(t, h, s, script)
		child := parseEnvLines(sandboxFile(t, s, "childenv.txt"))
		for _, k := range []string{"ENVER_PROFILE", "ENVER_EXPORTED", "ENVER_SAVED"} {
			if _, ok := child[k]; ok {
				t.Errorf("child env carries the state variable %s", k)
			}
		}
		if child["ANTHROPIC_API_KEY"] != "sk-glm" {
			t.Errorf("child ANTHROPIC_API_KEY = %q, want sk-glm", child["ANTHROPIC_API_KEY"])
		}
		if sandboxFile(t, s, "saved.bin") == "" {
			t.Errorf("the shell itself lost ENVER_SAVED")
		}
	})
}

func TestShellHookUseQuietWithoutTerminal(t *testing.T) {
	forEachHookShell(t, func(t *testing.T, h hookShell) {
		s := hookSandbox(t)
		script := h.connect() +
			h.captureRun("enver use glm") +
			h.emitVar("ANTHROPIC_API_KEY")
		_, obs := runHookScript(t, h, s, script)
		if rc := obs["rc"].value; rc != "0" {
			t.Errorf("use exit = %s, want 0; stderr: %s", rc, sandboxFile(t, s, "err.txt"))
		}
		if out := sandboxFile(t, s, "out.txt"); out != "" {
			t.Errorf("use stdout = %q, want empty", out)
		}
		if errText := sandboxFile(t, s, "err.txt"); errText != "" {
			t.Errorf("use stderr = %q, want empty off a terminal", errText)
		}
		checkObsValue(t, obs, "ANTHROPIC_API_KEY", "sk-glm")
	})
}

func TestShellHookDefinesOnlyEnverFunction(t *testing.T) {
	forEachHookShell(t, func(t *testing.T, h hookShell) {
		s := hookSandbox(t)
		script := h.connect() +
			h.captureValue("type-use", h.typeCheck("use")) +
			h.captureValue("type-off", h.typeCheck("off")) +
			h.captureValue("type-current", h.typeCheck("current"))
		_, obs := runHookScript(t, h, s, script)
		for _, k := range []string{"type-use", "type-off", "type-current"} {
			if got := obs[k].value; got != "absent" {
				t.Errorf("%s = %q, want absent", k, got)
			}
		}
	})
}

func TestShellHookUnsupportedShell(t *testing.T) {
	s := newSandbox(t)
	r := s.run("hook", "csh")
	if r.ExitCode != 2 || r.Stdout != "" {
		t.Fatalf("hook csh: exit %d, stdout %q, stderr %q", r.ExitCode, r.Stdout, r.Stderr)
	}
	if want := "enver: unsupported shell \"csh\": want bash, zsh, fish, or pwsh\n"; r.Stderr != want {
		t.Fatalf("hook csh stderr = %q, want %q", r.Stderr, want)
	}
}

func TestShellHookScriptsParse(t *testing.T) {
	s := newSandbox(t)
	hook := func(shell string) string {
		t.Helper()
		r := s.run("hook", shell)
		if r.ExitCode != 0 || strings.TrimSpace(r.Stdout) == "" {
			t.Fatalf("hook %s: exit %d, stderr: %s", shell, r.ExitCode, r.Stderr)
		}
		return r.Stdout
	}
	t.Run("bash", func(t *testing.T) {
		bash, err := exec.LookPath("bash")
		if err != nil {
			t.Skip("bash not found")
		}
		for _, shell := range []string{"bash", "zsh"} {
			cmd := exec.Command(bash, "--norc", "--noprofile", "-n")
			cmd.Stdin = strings.NewReader(hook(shell))
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if err := cmd.Run(); err != nil {
				t.Errorf("bash -n on hook %s: %v\n%s", shell, err, stderr.String())
			}
		}
	})
	t.Run("fish", func(t *testing.T) {
		fish, err := exec.LookPath("fish")
		if err != nil {
			t.Skip("fish not found")
		}
		cmd := exec.Command(fish, "--no-config", "-n")
		cmd.Stdin = strings.NewReader(hook("fish"))
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			t.Errorf("fish -n on hook fish: %v\n%s", err, stderr.String())
		}
	})
	t.Run("pwsh", func(t *testing.T) {
		pwsh, err := exec.LookPath("pwsh")
		if err != nil {
			t.Skip("pwsh not found")
		}
		dir := t.TempDir()
		hookFile := filepath.Join(dir, "hook.ps1")
		if err := os.WriteFile(hookFile, []byte(hook("pwsh")), 0o600); err != nil {
			t.Fatal(err)
		}
		driver := "$t = $null; $e = $null\n" +
			"[System.Management.Automation.Language.Parser]::ParseFile(" + psQuote(hookFile) + ", [ref]$t, [ref]$e) | Out-Null\n" +
			"if ($e.Count -eq 0) { 'PARSE OK' } else { $e | ForEach-Object { $_.Message } }\n"
		driverFile := filepath.Join(dir, "check.ps1")
		if err := os.WriteFile(driverFile, []byte(driver), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command(pwsh, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", driverFile).CombinedOutput()
		if err != nil {
			t.Fatalf("pwsh parser: %v\n%s", err, out)
		}
		if !strings.Contains(string(out), "PARSE OK") {
			t.Errorf("hook pwsh has syntax errors:\n%s", out)
		}
	})
}

// TestShellHookChildCurrent shows the binary's own current command: the state
// variable is not exported, so enver only knows the profile when it is handed
// it through the environment, as enver x does for its child.
func TestShellHookChildCurrent(t *testing.T) {
	s := newSandbox(t)
	s.dropEnv("ENVER_PROFILE", "ENVER_EXPORTED", "ENVER_SAVED")
	if r := s.run("current"); r.ExitCode != 0 || r.Stdout != "none\n" {
		t.Errorf("current without ENVER_PROFILE: exit %d, stdout %q", r.ExitCode, r.Stdout)
	}
	s.setEnv("ENVER_PROFILE", "anth+glm")
	if r := s.run("current"); r.ExitCode != 0 || r.Stdout != "anth+glm\n" {
		t.Errorf("current with ENVER_PROFILE: exit %d, stdout %q", r.ExitCode, r.Stdout)
	}
}
