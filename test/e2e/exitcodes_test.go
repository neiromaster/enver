package e2e

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode"
)

// Every refusal leaves with the code of its class, so a script can tell a
// mistyped command from a broken config, a missing key and an unreachable
// remote. The tests of this file pin the code and the first line of the
// message — the fact. The second line, the next step, is rendered by one
// package for every command and is pinned where that package is tested.

// wantExit fails unless the run left with code want and printed fact on
// stderr as its first line.
func wantExit(t *testing.T, what string, r result, want int, fact string) {
	t.Helper()
	if r.ExitCode != want {
		t.Errorf("%s: exit %d, want %d; stderr: %s", what, r.ExitCode, want, r.Stderr)
	}
	if fact != "" && !strings.Contains(r.Stderr, fact) {
		t.Errorf("%s: stderr misses the fact %q; stderr: %s", what, fact, r.Stderr)
	}
}

// TestExitCodeUsage: a mistake in the invocation is usage, code 2.
func TestExitCodeUsage(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal("profiles:\n  p:\n    env:\n      A: \"1\"\n")
	s.writeFile(filepath.Join(s.project, "team.yaml"), "profiles:\n  t:\n    env:\n      A: \"1\"\n")
	for _, c := range []struct {
		what string
		args []string
		fact string
	}{
		{"unknown flag", []string{"encrypt", "--nope"}, "unknown flag: --nope"},
		{"unknown command", []string{"enver-unknown"}, `unknown command "enver-unknown"`},
		{"a flag without its value", []string{"keygen", "-f"}, "flag needs an argument"},
		{"no arguments", []string{"import"}, "usage: enver import <file> [profile]"},
		{"too many arguments", []string{"import", "a.env", "p", "extra"}, "usage: enver import <file> [profile]"},
		{"a bad flag value", []string{"show", "--format", "bogus", "p"}, `unsupported show format "bogus"`},
		{"conflicting flags", []string{"-g", "--local", "list"}, "--local and --global are mutually exclusive"},
		{"--file with a layer flag", []string{"--file", "team.yaml", "-g", "show", "t"}, "--file cannot be combined with --global"},
		{"pull --list with a source", []string{"pull", "--list", "llm"}, "--list takes no source or remote name"},
		{"pull --list with --as", []string{"pull", "--list", "--as", "llm"}, "--list only reads the registry; --as names a record being registered"},
		{"seal without --file", []string{"seal", "-o", "sealed.yaml"}, "seal works on one config file; pass --file <path>"},
		{"seal without --out", []string{"seal", "--file", "team.yaml"}, "--out is required: name the file to write"},
		{"completion install with an unknown shell", []string{"completion", "install", "--shell", "tcsh"}, `unsupported shell "tcsh"`},
		{"remove without --yes outside a terminal", []string{"remove", "p"}, "non-interactive; pass --yes to confirm removal"},
		{"keygen outside a terminal", []string{"keygen"}, "keygen requires a terminal"},
	} {
		r := s.run(c.args...)
		wantExit(t, c.what, r, 2, c.fact)
	}
}

// TestExitCodeUsageNoDash: x without the -- that ends the profile list is a
// usage mistake; the command line is re-read, not guessed.
func TestExitCodeUsageNoDash(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal("profiles:\n  dev:\n    env:\n      A: \"1\"\n")
	r := s.run("x", "dev", "claude")
	wantExit(t, "x without --", r, 2, "missing `--` before the command")
}

// TestXWithoutTheDashPrintsTheLineWithIt: a run line without the dash that
// ends the profile list is refused in two lines: the fact, then the same
// line with the dash in place, ready to be copied. It is read the one way it
// can be read, the first word as the profile and the rest as the command.
// The suggested line is a command, so it repeats the flags of the session
// after its verb.
func TestXWithoutTheDashPrintsTheLineWithIt(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal("profiles:\n  dev:\n    env:\n      A: \"1\"\n")
	for _, c := range []struct {
		what string
		args []string
		want string
	}{
		// A word that looks like a flag never reaches the use case: the command
		// line takes it for a flag first and refuses it in its own words, so the
		// words of the command here are plain ones.
		{"one word of the command", []string{"x", "dev", "claude"}, "enver x: missing `--` before the command\n  hint: enver x dev -- claude\n"},
		{"several words of the command", []string{"x", "dev", "git", "status"}, "enver x: missing `--` before the command\n  hint: enver x dev -- git status\n"},
	} {
		r := s.run(c.args...)
		wantExit(t, c.what, r, 2, "")
		if r.Stderr != c.want {
			t.Errorf("%s: stderr = %q, want %q", c.what, r.Stderr, c.want)
		}
		if r.Stdout != "" {
			t.Errorf("%s: stdout must stay empty on a refusal: %q", c.what, r.Stdout)
		}
	}

	// The flags of the session follow the verb of the suggested line, so it
	// reads the config the refused run read. The directory of the sandbox has
	// no whitespace in its name, so its path is spelled as it is.
	if strings.IndexFunc(s.project, unicode.IsSpace) >= 0 {
		t.Fatalf("the directory of the sandbox has whitespace in its name, so this case would need the quoted spelling: %q", s.project)
	}
	r := s.run("x", "--chdir", s.project, "dev", "claude")
	wantExit(t, "with a directory", r, 2, "")
	want := "enver x: missing `--` before the command\n  hint: enver x --chdir " + s.project + " dev -- claude\n"
	if r.Stderr != want {
		t.Errorf("with a directory: stderr = %q, want %q", r.Stderr, want)
	}

	// Nothing follows the profile list: there is no line to suggest, so the
	// refusal is the fact alone, on one line.
	for _, c := range []struct {
		what string
		args []string
	}{
		{"a profile and no command", []string{"x", "dev"}},
		{"nothing at all", []string{"x"}},
		{"a dash and nothing after it", []string{"x", "--"}},
	} {
		r := s.run(c.args...)
		wantExit(t, c.what, r, 2, "")
		if got, want := r.Stderr, "enver x: a command is required after `--`\n"; got != want {
			t.Errorf("%s: stderr = %q, want %q", c.what, got, want)
		}
	}
}

// TestExitCodeInteractiveOutsideTerminal: an interactive command started
// where it cannot ask is a usage mistake, not a failure.
func TestExitCodeInteractiveOutsideTerminal(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal("profiles:\n  p:\n    env:\n      A: \"1\"\n")
	wantExit(t, "edit", s.run("edit", "p"), 2, "enver: edit is interactive; run it in a terminal")
	wantExit(t, "add", s.run("add"), 2, "enver: add is interactive; run it in a terminal")
}

// TestExitCodeProfileNotFound: a name no layer defines is a configuration
// problem, and so is a name only a declared but unpulled record would supply.
func TestExitCodeProfileNotFound(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal("profiles:\n  anth:\n    env:\n      A: \"1\"\n  base-anthropic:\n    env:\n      A: \"1\"\n  glm:\n    env:\n      A: \"1\"\n")
	wantExit(t, "a near miss", s.run("show", "glmm"), 3, `enver: profile "glmm" not found`)
	wantExit(t, "no near miss", s.run("show", "nope"), 3, `enver: profile "nope" not found`)
	wantExit(t, "a mutator", s.run("rename", "ghost", "other"), 3, `enver: profile "ghost" not found`)
	wantExit(t, "encrypt", s.run("encrypt", "ghost"), 3, `enver: profile "ghost" not found`)

	unpulled := newSandbox(t)
	unpulled.writeGlobal("remotes:\n  llm:\n    url: https://example.com/llm.yaml\n")
	wantExit(t, "an unpulled record", unpulled.run("show", "llm/x"), 3, `enver: profile "llm/x" not found`)
}

// TestNotFoundPrintsTheNextStepOnItsOwnLine: a profile that is not there is
// refused in two lines, the fact and then the next step, and in nothing else.
// A guess, or the list of what is there, is a sentence and gets no flags; the
// pull that would supply the profile is a command and repeats the flags of the
// session after its verb, so it reads the config the run that refused read.
func TestNotFoundPrintsTheNextStepOnItsOwnLine(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal("profiles:\n  anth:\n    env:\n      A: \"1\"\n  base-anthropic:\n    env:\n      A: \"1\"\n  glm:\n    env:\n      A: \"1\"\n")
	for _, c := range []struct {
		what string
		args []string
		want string
	}{
		{"a near miss", []string{"show", "glmm"}, "enver: profile \"glmm\" not found\n  hint: did you mean \"glm\"?\n"},
		{"no near miss", []string{"show", "nope"}, "enver: profile \"nope\" not found\n  hint: available: anth, base-anthropic, glm\n"},
		{"under the command that runs a child", []string{"x", "glmm", "--", "true"}, "enver x: profile \"glmm\" not found\n  hint: did you mean \"glm\"?\n"},
	} {
		r := s.run(c.args...)
		wantExit(t, c.what, r, 3, "")
		if r.Stderr != c.want {
			t.Errorf("%s: stderr = %q, want %q", c.what, r.Stderr, c.want)
		}
		if r.Stdout != "" {
			t.Errorf("%s: stdout must stay empty on a refusal: %q", c.what, r.Stdout)
		}
	}

	// A record that is declared but was never pulled: the pull is the next step.
	unpulled := newSandbox(t)
	unpulled.writeGlobal("remotes:\n  llm:\n    url: https://example.com/llm.yaml\n")
	r := unpulled.run("show", "llm/x")
	wantExit(t, "an unpulled record", r, 3, "")
	if strings.TrimSpace(r.Stderr) != "enver: profile \"llm/x\" not found\n  hint: enver pull llm" {
		t.Errorf("an unpulled record: stderr = %q", r.Stderr)
	}

	// The machine-readable form of a refusal is no refusal at all: stdout stays
	// empty and stderr carries the same two lines.
	r = unpulled.run("show", "--format", "json", "llm/x")
	wantExit(t, "an unpulled record, json", r, 3, "")
	if strings.TrimSpace(r.Stderr) != "enver: profile \"llm/x\" not found\n  hint: enver pull llm" {
		t.Errorf("an unpulled record, json: stderr = %q", r.Stderr)
	}
	if r.Stdout != "" {
		t.Errorf("an unpulled record, json: stdout must stay empty: %q", r.Stdout)
	}

	// The flags of the session follow the verb of the next step.
	withFlags := unpulled.run("--chdir", unpulled.project, "--config", unpulled.configPath(), "--key", filepath.Join(unpulled.home, "k"), "show", "llm/x")
	wantExit(t, "with the flags of the session", withFlags, 3, "")
	if !strings.HasPrefix(withFlags.Stderr, "enver: profile \"llm/x\" not found\n  hint: enver pull --chdir ") {
		t.Errorf("with the flags of the session: stderr = %q", withFlags.Stderr)
	}
	if !strings.HasSuffix(withFlags.Stderr, " --config "+unpulled.configPath()+" --key "+filepath.Join(unpulled.home, "k")+" llm\n") {
		t.Errorf("with the flags of the session: the flags follow the verb, in the order they are applied: %q", withFlags.Stderr)
	}
}

// TestExitCodeConfigFile: a file that cannot be read as a config, and a
// config that names no profile at all, are configuration problems.
func TestExitCodeConfigFile(t *testing.T) {
	broken := newSandbox(t)
	broken.writeGlobal("profiles: [\n")
	r := broken.run("show", "p")
	wantExit(t, "a file that is not YAML", r, 3, "enver: ")
	if strings.TrimSpace(r.Stdout) != "" {
		t.Errorf("stdout must stay empty on a refusal: %q", r.Stdout)
	}

	missing := newSandbox(t)
	missing.writeGlobal("profiles:\n  p:\n    env:\n      A: \"1\"\n")
	wantExit(t, "a --file that does not exist", missing.run("list", "--file", "new.yaml"), 3, "enver: config file new.yaml does not exist")
	wantExit(t, "a directory as --file", missing.run("show", "--file", missing.project, "p"), 2, "is a directory")

	none := newSandbox(t)
	wantExit(t, "a config with no profile", none.run("show", "p"), 3, "enver: no profiles defined yet")
	wantExit(t, "no default", missing.run("show"), 3, "enver: no profile specified and no default set in config")
}

// TestExitCodeExtendsCycle: a chain that loops back on itself is a
// configuration problem.
func TestExitCodeExtendsCycle(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal("profiles:\n  a:\n    extends: b\n    env:\n      A: \"1\"\n  b:\n    extends: a\n    env:\n      B: \"2\"\n")
	wantExit(t, "show a", s.run("show", "a"), 3, "extends cycle")
}

// TestExitCodeRetiredValue: a value in a format this build does not read is a
// configuration problem; no key would open it, so it is not a key problem.
func TestExitCodeRetiredValue(t *testing.T) {
	s := newSandbox(t)
	s.setEnv("ENVER_KEY", retiredKey)
	s.writeGlobal(retiredConfig)
	wantExit(t, "show p", s.run("show", "p"), 3, retiredRefusal)
	if r := s.run("validate"); r.ExitCode != 3 {
		t.Errorf("validate: exit %d, want 3; stderr: %s", r.ExitCode, r.Stderr)
	}
}

// TestExitCodeUntrustedWrite: a write to a local file the user has not
// allowed is a configuration problem: the trust state lives in the config.
func TestExitCodeUntrustedWrite(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal(trustGlobal)
	s.writeLocalUntrusted(trustLocal)
	s.writeFile(filepath.Join(s.project, "in.env"), "B=2\n")
	wantExit(t, "import --local", s.run("import", "--local", "in.env", "mine"), 3, "is not trusted, so enver will not write to it")
}

// TestExitCodePolicy: a profile whose remote values break the rules for
// pulled content is refused with the configuration code, as before.
func TestExitCodePolicy(t *testing.T) {
	s := newSandbox(t)
	seedPolicyRemote(s, "profiles:\n  p:\n    env:\n      H: \"k=${API}\"\n", "", "profiles:\n  llm/p:\n    env:\n      ~API: s3cr3t\n")
	r := s.run("show", "llm/p")
	wantExit(t, "show", r, 3, "references secret API")
	r = s.run(append([]string{"x", "llm/p", "--"}, childPrinter("H")...)...)
	wantExit(t, "x", r, 3, "remote value of H")
}

// encryptedProfile returns a sandbox whose global config is body with every
// marked value encrypted, and no key left to open them.
func encryptedProfile(t *testing.T, body string) *sandbox {
	t.Helper()
	s := newSandbox(t)
	s.writeGlobal(body)
	requireKeygen(t, s)
	if r := s.run("encrypt", "-g", "p"); r.ExitCode != 0 {
		t.Fatalf("encrypt: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if err := os.Remove(s.keyPath()); err != nil {
		t.Fatal(err)
	}
	return s
}

// TestExitCodeKey: a missing key, a wrong one and an unusable --key file are
// key problems, code 4. The text form of show is not here on purpose: with no
// key it still prints the profile and names what it could not read.
func TestExitCodeKey(t *testing.T) {
	// A marked, encrypted value with no key at hand: the cache that encrypted
	// it is removed, so nothing can open it.
	noKey := encryptedProfile(t, "profiles:\n  p:\n    env:\n      ~API_KEY: s3cr3t\n      ~DB_PASS: dbpass\n")
	// The wording of the fact is the message change's own; here only the class.
	wantExit(t, "no key", noKey.run("x", "p", "--", "true"), 4, "no key found")
	wantExit(t, "no key, json", noKey.run("show", "--format", "json", "p"), 4, "no key found")

	// ENVER_KEY with the wrong length.
	short := encryptedProfile(t, "profiles:\n  p:\n    env:\n      ~TOKEN: s3cr3t\n")
	short.setEnv("ENVER_KEY", "tooshort")
	wantExit(t, "a short ENVER_KEY", short.run("x", "p", "--", "true"), 4, "invalid key length")

	// A --key file that is not there.
	absent := encryptedProfile(t, "profiles:\n  p:\n    env:\n      ~TOKEN: s3cr3t\n")
	absent.setEnv("ENVER_KEY", "")
	wantExit(t, "a missing --key file", absent.run("x", "p", "--key", filepath.Join(absent.home, "nokey"), "--", "true"), 4, "nokey")
}

// TestExitCodeRemote: a fetch that fails and content the gate refuses are
// remote problems, code 5.
func TestExitCodeRemote(t *testing.T) {
	s := newSandbox(t)
	r := s.run("pull", "https://127.0.0.1:9/none.yaml", "--as", "r")
	wantExit(t, "an unreachable source", r, 5, "enver: remote \"r\": ")
}

// TestExitCodeXPassesChildCode: x leaves with the child's own code, and
// prints nothing of its own when the child fails.
func TestExitCodeXPassesChildCode(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal("profiles:\n  p:\n    env:\n      A: \"1\"\n")
	child := []string{"sh", "-c", "exit 7"}
	if runtime.GOOS == "windows" {
		child = []string{"cmd", "/c", "exit", "7"}
	}
	r := s.run(append([]string{"x", "p", "--"}, child...)...)
	if r.ExitCode != 7 {
		t.Errorf("x must leave with the child's code: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if r.Stderr != "" {
		t.Errorf("a child's failure prints nothing of enver's own: %q", r.Stderr)
	}
}

// TestExitCodeValidate: validate leaves with the configuration code when it
// found errors, and under --strict when it found warnings.
func TestExitCodeValidate(t *testing.T) {
	s := newSandbox(t)
	s.writeFile(filepath.Join(s.project, "bad.yaml"), "profiles:\n  p:\n    extends: ghost\n    env:\n      A: \"1\"\n")
	r := s.run("validate", "bad.yaml")
	wantExit(t, "an error", r, 3, "enver: 1 of 1 files failed")

	s.writeFile(filepath.Join(s.project, "warn.yaml"), "profiles:\n  p:\n    env:\n      ~K: \"1\"\n")
	wantExit(t, "a warning under --strict", s.run("validate", "--strict", "warn.yaml"), 3, "enver: 1 of 1 files failed (warnings treated as errors)")

	if r := s.run("validate", "warn.yaml"); r.ExitCode != 0 {
		t.Errorf("a warning alone does not fail: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
}

// TestExitCodeValidateMerged: the merged form of validate leaves with the
// same code.
func TestExitCodeValidateMerged(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal("profiles:\n  p:\n    extends: ghost\n    env:\n      A: \"1\"\n")
	wantExit(t, "validate", s.run("validate"), 3, "enver: config has errors")
	wantExit(t, "validate --strict on warnings only", newWarnOnly(t).run("validate", "--strict"), 3, "enver: config has warnings treated as errors")
}

// newWarnOnly returns a sandbox whose only finding is a warning.
func newWarnOnly(t *testing.T) *sandbox {
	t.Helper()
	s := newSandbox(t)
	s.writeGlobal("profiles:\n  p:\n    env:\n      ~K: \"1\"\n")
	return s
}

// TestExitCodeWriteFailure: a config directory that cannot be written is an
// ordinary failure, code 1.
func TestExitCodeWriteFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("chmod does not make a directory read-only on windows")
	}
	if os.Getuid() == 0 {
		t.Skip("root writes into a read-only directory")
	}
	s := newSandbox(t)
	cfg := s.configPath()
	if err := os.MkdirAll(filepath.Dir(cfg), 0o700); err != nil {
		t.Fatal(err)
	}
	s.writeFile(cfg, "profiles:\n  p:\n    env:\n      A: \"1\"\n")
	s.writeFile(filepath.Join(s.project, "in.env"), "B=2\n")
	if err := os.Chmod(filepath.Dir(cfg), 0o500); err != nil { //nolint:gosec // the case under test is a directory that cannot be written
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Dir(cfg), 0o700) }) //nolint:gosec // puts the temp directory back
	r := s.run("import", "in.env", "newp")
	wantExit(t, "import into a read-only directory", r, 1, "enver: ")
	if !strings.Contains(r.Stderr, "permission denied") {
		t.Errorf("the refusal must carry the system's reason: %s", r.Stderr)
	}
}
