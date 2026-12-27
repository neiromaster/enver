package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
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
		{"pull --list", []string{"pull", "--list"}, "pull is an alias of remote update; list records with enver remote list"},
		{"pull --rm", []string{"pull", "--rm", "presets"}, "pull is an alias of remote update; remove a record with enver remote rm"},
		{"pull --as", []string{"pull", "--as", "llm"}, "unknown flag: --as"},
		{"pull --no-prefix", []string{"pull", "--no-prefix", "llm"}, "unknown flag: --no-prefix"},
		{"remote add an https source without --as", []string{"remote", "add", "https://example.com/x.yaml"}, "a name is required for an https: source; pass --as <name>"},
		{"remote add a file source without --as", []string{"remote", "add", "file:./enver.yaml"}, "a name is required for a file: source; pass --as <name>"},
		{"seal without --file", []string{"seal", "-o", "sealed.yaml"}, "seal works on one config file; pass --file <path>"},
		{"seal without --out", []string{"seal", "--file", "team.yaml"}, "--out is required: name the file to write"},
		{"completion install with an unknown shell", []string{"completion", "install", "--shell", "tcsh"}, `unsupported shell "tcsh"`},
		{"remove without --yes outside a terminal", []string{"remove", "p"}, "non-interactive; pass --yes to confirm removal"},
		{"keygen outside a terminal", []string{"keygen"}, "keygen is interactive; use --random"},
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

// TestXWithoutTheDashPrintsTheShapeOfTheLine: a run line without the dash
// that ends the profile list is refused in two lines: the fact, then the
// shape of the line, the profile before the dash and the command after it.
// The shape is a sentence, not a command to copy, so it is the same whatever
// words were typed and it repeats no flag of the session.
func TestXWithoutTheDashPrintsTheShapeOfTheLine(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal("profiles:\n  dev:\n    env:\n      A: \"1\"\n")
	want := "enver x: missing `--` before the command\n  hint: enver x <profile> -- <command>\n"
	for _, c := range []struct {
		what string
		args []string
	}{
		// A word that looks like a flag never reaches the use case: the command
		// line takes it for a flag first and refuses it in its own words.
		{"one word of the command", []string{"x", "dev", "claude"}},
		{"several words of the command", []string{"x", "dev", "git", "status"}},
		{"a word with a space", []string{"x", "dev", "echo", "a b"}},
		// The flags of the session do not appear in the shape.
		{"a directory", []string{"x", "--chdir", s.project, "dev", "claude"}},
	} {
		r := s.run(c.args...)
		wantExit(t, c.what, r, 2, "")
		if r.Stderr != want {
			t.Errorf("%s: stderr = %q, want %q", c.what, r.Stderr, want)
		}
		if r.Stdout != "" {
			t.Errorf("%s: stdout must stay empty on a refusal: %q", c.what, r.Stdout)
		}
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

	// A value of a flag that a shell would not read back as it is spelled is
	// quoted in the hint, so the copied line passes the same value.
	named := newSandbox(t)
	namedPath := filepath.Join(named.home, "it's.yaml")
	named.writeFile(namedPath, "remotes:\n  llm:\n    url: https://example.com/llm.yaml\n")
	r = named.run("--config", namedPath, "show", "llm/x")
	wantExit(t, "a config under a name with an apostrophe", r, 3, "")
	if want := "enver: profile \"llm/x\" not found\n  hint: enver pull --config \"" + namedPath + "\" llm\n"; r.Stderr != want {
		t.Errorf("a config under a name with an apostrophe: stderr = %q, want %q", r.Stderr, want)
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
// key problems, code 4.
func TestExitCodeKey(t *testing.T) {
	// A marked, encrypted value with no key at hand: the cache that encrypted
	// it is removed, so nothing can open it.
	noKey := encryptedProfile(t, "profiles:\n  p:\n    env:\n      ~API_KEY: s3cr3t\n      ~DB_PASS: dbpass\n")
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

// TestExitCodeKeyOfTheCryptCommands: what encrypt and decrypt refuse about the
// key is a key problem too. Each refusal used to leave with the general code.
func TestExitCodeKeyOfTheCryptCommands(t *testing.T) {
	// A key passed inline carries no salt, so nothing can be sealed under it.
	saltless := newSandbox(t)
	saltless.writeGlobal("profiles:\n  p:\n    env:\n      ~TOKEN: s3cr3t\n")
	requireKeygen(t, saltless)
	saltless.setEnv("ENVER_KEY", cachedKey(t, saltless.readFile(saltless.keyPath())))
	if err := os.Remove(saltless.keyPath()); err != nil {
		t.Fatal(err)
	}
	wantExit(t, "encrypt under a key that carries no salt", saltless.run("encrypt", "p"), 4, "carries no salt")

	// Values sealed under one key, and another key at hand. decrypt refuses the
	// same way whichever way the wrong key is brought. encrypt answers the key
	// it cannot seal under before it looks at the values when that key is
	// inline, and finds the other key in the values when it is a file.
	for _, c := range []struct {
		what         string
		bring        func(s *sandbox, other *sandbox) []string
		encryptFacts []string
	}{
		{"given in ENVER_KEY", func(s, other *sandbox) []string {
			s.setEnv("ENVER_KEY", cachedKey(t, other.readFile(other.keyPath())))
			return nil
		}, []string{"carries no salt"}},
		{"given as a --key file", func(s, other *sandbox) []string {
			path := filepath.Join(s.home, "other-key")
			s.writeFile(path, other.readFile(other.keyPath()))
			return []string{"--key", path}
		}, []string{"use a different key"}},
	} {
		other := newSandbox(t)
		requireKeygen(t, other)
		sealed := encryptedProfile(t, "profiles:\n  p:\n    env:\n      ~TOKEN: s3cr3t\n")
		flags := c.bring(sealed, other)
		wantExit(t, "decrypt with a wrong key "+c.what, sealed.run(append(flags, "decrypt", "p")...), 4, "does not decrypt the existing values")
		for _, fact := range c.encryptFacts {
			wantExit(t, "encrypt with a wrong key "+c.what, sealed.run(append(flags, "encrypt", "p")...), 4, fact)
		}
	}
}

// cachedKey is the key a key cache holds, as ENVER_KEY spells it.
func cachedKey(t *testing.T, cache string) string {
	t.Helper()
	var c struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal([]byte(cache), &c); err != nil {
		t.Fatalf("read the key cache: %v", err)
	}
	return c.Key
}

// TestExitCodeOfARefusedConfigWrite: a named config file that cannot be edited
// as it stands, and an import whose file is not there, are problems in the
// user's files. Each used to leave with the general code.
func TestExitCodeOfARefusedConfigWrite(t *testing.T) {
	s := newSandbox(t)
	s.writeFile(filepath.Join(s.project, "two-docs.yaml"), "profiles:\n  p:\n    env:\n      A: \"1\"\n---\nremotes: {}\n")
	wantExit(t, "publish --set on a file of two documents", s.run("publish", "--file", "two-docs.yaml", "--set"), 3, "holds more than one YAML document")

	s.writeFile(filepath.Join(s.project, "broken.yaml"), "profiles: [\n")
	wantExit(t, "publish --set on a file that does not parse", s.run("publish", "--file", "broken.yaml", "--set"), 3, "did not find expected node content")

	// The system words the missing file its own way on each platform, so the
	// fact pinned is the part enver writes: the file it could not open.
	wantExit(t, "import of a file that is not there", s.run("import", "no-such-file.env", "p"), 3, "open no-such-file.env:")
}

// TestExitCodeRemote: a fetch that fails and content the gate refuses are
// remote problems, code 5. --allow-private lets the fetch past the address
// policy so the failure exercised is the connection itself.
func TestExitCodeRemote(t *testing.T) {
	s := newSandbox(t)
	r := s.run("remote", "add", "https://127.0.0.1:9/none.yaml", "--as", "r", "--allow-private")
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

// TestKeyRefusalsPrintTheNextStepOnTheirOwnLine: a refusal about a key is
// two lines, the fact and then the next step, and nothing else. The next
// step is a sentence and gets no flags of the session: it names several
// ways, not one command, so there is no line to copy.
func TestKeyRefusalsPrintTheNextStepOnTheirOwnLine(t *testing.T) {
	noKey := encryptedProfile(t, "profiles:\n  p:\n    env:\n      ~API_KEY: s3cr3t\n      ~DB_PASS: dbpass\n      PLAIN: visible\n")
	const fact = "enver: no key found (encrypted: API_KEY, DB_PASS)\n"
	const step = "  hint: enver keygen, or pass --key <file>, or set ENVER_KEY\n"
	for _, c := range []struct {
		what string
		args []string
		want string
	}{
		{"under the command that runs a child", []string{"x", "p", "--", "true"}, "enver x: no key found (encrypted: API_KEY, DB_PASS)\n" + step},
		{"the machine-readable form", []string{"show", "--format", "json", "p"}, fact + step},
		{"export", []string{"export", "p"}, fact + step},
		{"dotenv", []string{"dotenv", "p"}, fact + step},
	} {
		r := noKey.run(c.args...)
		wantExit(t, c.what, r, 4, "")
		if r.Stderr != c.want {
			t.Errorf("%s: stderr = %q, want %q", c.what, r.Stderr, c.want)
		}
		if r.Stdout != "" {
			t.Errorf("%s: stdout must stay empty on a refusal: %q", c.what, r.Stdout)
		}
	}

	// The text form of show used to print the profile and name the key it could
	// not read inside the line of that key. A marked value that cannot be read
	// is not a profile to work from, so show refuses the way the other forms do.
	r := noKey.run("show", "p")
	wantExit(t, "the text form of show", r, 4, "")
	if want := fact + step; r.Stderr != want {
		t.Errorf("the text form of show: stderr = %q, want %q", r.Stderr, want)
	}
	if r.Stdout != "" {
		t.Errorf("the text form of show: stdout must stay empty on a refusal: %q", r.Stdout)
	}

	// A key that is there but does not open the values: the fact names every
	// value that stayed closed, in order, and the next step names the key the
	// values were written for first, because a new key leaves them closed for
	// good. Two values are sealed, and the fact names both whichever the run
	// met first.
	wrong := encryptedProfile(t, "profiles:\n  p:\n    env:\n      ~SECOND: s3cr3t\n      ~API_KEY: dbpass\n")
	other := newSandbox(t)
	requireKeygen(t, other)
	r = wrong.run("--key", other.keyPath(), "show", "--format", "json", "p")
	wantExit(t, "a key that does not open the values", r, 4, "")
	const wrongHead = "enver: decryption failed: wrong key, or the values were encrypted for a different key name (encrypted: API_KEY, SECOND; cipher: "
	const wrongStep = ")\n  hint: pass the key that encrypted it with --key, or set it in ENVER_KEY; a new key (enver keygen --force) will not open it\n"
	if !strings.HasPrefix(r.Stderr, wrongHead) || !strings.HasSuffix(r.Stderr, wrongStep) || strings.Count(r.Stderr, "\n") != 2 {
		t.Errorf("a key that does not open the values: stderr = %q", r.Stderr)
	}
	if r.Stdout != "" {
		t.Errorf("a key that does not open the values: stdout must stay empty: %q", r.Stdout)
	}

	// A key of the wrong length states its fact alone: no next step fits it.
	// Eight characters of base64 are six bytes of key.
	short := encryptedProfile(t, "profiles:\n  p:\n    env:\n      ~TOKEN: s3cr3t\n")
	short.setEnv("ENVER_KEY", "tooshort")
	r = short.run("x", "p", "--", "true")
	wantExit(t, "a short ENVER_KEY", r, 4, "")
	if want := "enver x: invalid key length: got 6 bytes, want 32\n"; r.Stderr != want {
		t.Errorf("a short ENVER_KEY: stderr = %q, want %q", r.Stderr, want)
	}
}
