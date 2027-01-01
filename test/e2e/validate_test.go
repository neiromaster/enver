package e2e

import (
	"encoding/base64"
	"path/filepath"
	"strings"
	"testing"
)

// Every failing run of validate in this file leaves with the configuration
// code: what validate reports is by definition a problem in the config, and
// the code says so to a script without it reading the report.

func TestValidateSealedSnapshot(t *testing.T) {
	frame := func(size int) string {
		return "enc:v4:argon2id:3:65536:1:" + base64.StdEncoding.EncodeToString(make([]byte, size))
	}
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"named", []string{"validate", "snapshot.yaml"}},
		{"file", []string{"validate", "--file", "snapshot.yaml"}},
		{"named-strict", []string{"validate", "--strict", "snapshot.yaml"}},
		{"file-strict", []string{"validate", "--strict", "--file", "snapshot.yaml"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSandbox(t)
			path := filepath.Join(s.project, "snapshot.yaml")
			const prefix = "sealed: 1\nprofiles:\n  build:\n    env:\n      "
			for _, invalid := range []struct{ name, entry, reason string }{
				{"header", "TOKEN: enc:v4:AAAA", "malformed encrypted value"},
				{"salt-only", "TOKEN: enc:v4:argon2id:3:65536:1:AAAAAAAAAAAAAAAAAAAAAA==", "malformed encrypted value"},
				{"short-tag", "TOKEN: " + frame(43), "malformed encrypted value"},
				{"foreign", "~TOKEN: enc:CANARY", "unsupported encrypted value"},
				{"foreign-prefix", "~TOKEN: enc:CANARY:payload", "unsupported encrypted value"},
				{"retired", "~TOKEN: enc:v3:CANARY", "unsupported encrypted value; this enver version no longer reads enc:v3"},
			} {
				t.Run(invalid.name, func(t *testing.T) {
					s.writeFile(path, prefix+invalid.entry+"\n")
					bad := s.run(tc.args...)
					if bad.ExitCode != 3 || !strings.Contains(bad.Stdout, `snapshot.yaml: error: build: "TOKEN": `+invalid.reason) {
						t.Errorf("expected snapshot ciphertext diagnostic and exit 3, got exit %d", bad.ExitCode)
					}
					output := bad.Stdout + bad.Stderr
					if strings.Contains(output, "AAAA") || strings.Contains(output, "CANARY") {
						t.Error("diagnostic exposed ciphertext")
					}
				})
			}
			s.writeFile(path, prefix+"TOKEN: "+frame(44)+"\n")
			good := s.run(tc.args...)
			if good.ExitCode != 0 || strings.TrimSpace(good.Stdout) != "snapshot.yaml: ✓ valid as a sealed snapshot" || good.Stderr != "" {
				t.Errorf("expected clean sealed snapshot verdict without a key, got exit %d", good.ExitCode)
			}
		})
	}
}

func TestValidateSealedHelp(t *testing.T) {
	r := newSandbox(t).run("validate", "--help")
	for _, want := range []string{"sealed: 1", "ciphertext structure", "without decrypting", "valid as a sealed snapshot"} {
		if r.ExitCode != 0 || !strings.Contains(r.Stdout, want) {
			t.Errorf("validate help missing %q", want)
		}
	}
}

// TestValidateNamedFiles pins the named-files mode: every file is reported in
// argument order under the path as given, publish-marked files are judged by
// the rules a pull applies, unmarked ones as local configs, a foreign file is
// skipped without counting, and the summary counts checked and failed files
// with the strict cause named only when a warning turned into a failure.
func TestValidateNamedFiles(t *testing.T) {
	s := newSandbox(t)
	s.writeFile(filepath.Join(s.project, "team.yaml"), "publish: true\nprofiles:\n  \"llm/qwen\":\n    env:\n      K: v\n  work:\n    env:\n      ~API_TOKEN: sk-live\n")
	s.writeFile(filepath.Join(s.project, "ci.yaml"), "profiles:\n  \"llm/qwen\":\n    env:\n      K: v\n")
	s.writeFile(filepath.Join(s.project, "other.yaml"), "name: ci\non: [push]\n")
	s.writeFile(filepath.Join(s.project, "typo.yaml"), "publish: true\nprofile:\n  base: {}\n")
	s.writeFile(filepath.Join(s.project, "empty-marked.yaml"), "publish: true\n")
	files := []string{"team.yaml", "ci.yaml", "other.yaml", "typo.yaml", "empty-marked.yaml"}
	r := s.run(append([]string{"validate", "--strict"}, files...)...)
	if r.ExitCode != 3 {
		t.Fatalf("exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	for _, want := range []string{
		`team.yaml: error: profile "llm/qwen" is not a bare upstream profile name`,
		`team.yaml: warning: work: "API_TOKEN" is marked secret but stored in plaintext`,
		"ci.yaml: ✓ valid as a local config",
		"other.yaml: skipped: not an enver config",
		`typo.yaml: error: unknown top-level key "profile"`,
		"typo.yaml: warning: marked for publication but declares neither profiles nor remotes",
		"empty-marked.yaml: warning: marked for publication but declares neither profiles nor remotes",
	} {
		if !strings.Contains(r.Stdout, want) {
			t.Fatalf("stdout misses %q:\n%s", want, r.Stdout)
		}
	}
	if !strings.Contains(r.Stderr, "3 of 4 files failed (warnings treated as errors)") {
		t.Fatalf("summary: %s", r.Stderr)
	}
	first := []string{
		`team.yaml: error: profile "llm/qwen" is not a bare upstream profile name`,
		"ci.yaml: ✓ valid as a local config",
		"other.yaml: skipped: not an enver config",
		`typo.yaml: error: unknown top-level key "profile"`,
		"empty-marked.yaml: warning: marked for publication",
	}
	at := 0
	for _, line := range first {
		i := strings.Index(r.Stdout[at:], line)
		if i < 0 {
			t.Fatalf("%q does not come after the previous file's first line:\n%s", line, r.Stdout)
		}
		at += i
	}
	lax := s.run(append([]string{"validate"}, files...)...)
	if lax.ExitCode != 3 || !strings.Contains(lax.Stderr, "2 of 4 files failed") || strings.Contains(lax.Stderr, "treated as errors") {
		t.Fatalf("without --strict: exit %d, stderr: %s", lax.ExitCode, lax.Stderr)
	}
	if !strings.Contains(lax.Stdout, "empty-marked.yaml: warning: marked for publication") {
		t.Fatalf("the warning line must still print without --strict:\n%s", lax.Stdout)
	}
}

// TestValidateStrictMergedMode pins the no-files mode under --strict: a
// warning in the merged config fails the run and stderr names the strict
// cause, while the same config passes without the flag.
func TestValidateStrictMergedMode(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  e:\n")
	r := s.run("validate", "--strict")
	if r.ExitCode != 3 || !strings.Contains(r.Stderr, "warnings treated as errors") {
		t.Fatalf("exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if r := s.run("validate"); r.ExitCode != 0 {
		t.Fatalf("a warning alone must not fail without --strict: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
}

// TestValidateFileNamesTheFileOnce pins the file label on both argument forms:
// a positional and a --file value are reported under the path itself, never
// re-labelled as a remote record, and the path is named exactly once across
// stdout and stderr — for a file the check refuses and for one nothing can
// read at all.
func TestValidateFileNamesTheFileOnce(t *testing.T) {
	s := newSandbox(t)
	s.writeFile(filepath.Join(s.project, "team.yaml"), "publish: true\nprofiles:\n  \"a/b\":\n    env:\n      K: v\n")
	for _, c := range []struct {
		name string
		args []string
		path string
	}{
		{"positional", []string{"validate", "team.yaml"}, "team.yaml"},
		{"file flag", []string{"validate", "--file", "team.yaml"}, "team.yaml"},
		{"missing file", []string{"validate", "missing.yaml"}, "missing.yaml"},
	} {
		r := s.run(c.args...)
		if r.ExitCode != 3 || strings.Contains(r.Stdout, `remote "team.yaml"`) {
			t.Fatalf("%s: exit %d, stdout: %s", c.name, r.ExitCode, r.Stdout)
		}
		if got := strings.Count(strings.TrimSpace(r.Stdout)+"\n"+strings.TrimSpace(r.Stderr), c.path); got != 1 {
			t.Fatalf("%s: %s is named %d times:\n%s%s", c.name, c.path, got, r.Stdout, r.Stderr)
		}
	}
}

// TestValidateFileFlagPlusArgDedup pins the overlapping naming forms: one file
// named by --file and again as a positional is judged once, so its verdict
// prints one line.
func TestValidateFileFlagPlusArgDedup(t *testing.T) {
	s := newSandbox(t)
	s.writeFile(filepath.Join(s.project, "team.yaml"), "profiles:\n  dev:\n    env:\n      K: v\n")
	r := s.run("validate", "--file", "team.yaml", "team.yaml")
	if r.ExitCode != 0 {
		t.Fatalf("exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if got := strings.Count(r.Stdout, "team.yaml: ✓ valid as a local config"); got != 1 {
		t.Fatalf("verdict printed %d times, want 1:\n%s", got, r.Stdout)
	}
}

// TestValidateEmptyFileIsSkipped pins the empty document: it declares nothing
// enver-shaped, so the file is skipped and the run still succeeds.
func TestValidateEmptyFileIsSkipped(t *testing.T) {
	s := newSandbox(t)
	s.writeFile(filepath.Join(s.project, "empty.yaml"), "")
	r := s.run("validate", "empty.yaml")
	if r.ExitCode != 0 || !strings.Contains(r.Stdout, "empty.yaml: skipped: not an enver config") {
		t.Fatalf("exit %d, stdout: %s, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
}

// TestValidateDuplicateMark pins the duplicate-key refusal: a publish mark
// stated twice is an error in the file, while a clean file next to it is still
// reported valid and the run fails with exit 1.
func TestValidateDuplicateMark(t *testing.T) {
	s := newSandbox(t)
	s.writeFile(filepath.Join(s.project, "dup.yaml"), "publish: true\npublish: true\nprofiles: {}\n")
	s.writeFile(filepath.Join(s.project, "ok.yaml"), "profiles:\n  p:\n    env:\n      K: v\n")
	r := s.run("validate", "dup.yaml", "ok.yaml")
	if r.ExitCode != 3 || !strings.Contains(r.Stdout, "dup.yaml: error:") || !strings.Contains(r.Stdout, "ok.yaml: ✓ valid as a local config") {
		t.Fatalf("exit %d, stdout: %s, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
}

// TestValidateStrictWarnsOnEmptyProfile pins the severity ladder for one file:
// an empty profile is a warning that passes plain and fails under --strict
// with the strict cause on stderr.
func TestValidateStrictWarnsOnEmptyProfile(t *testing.T) {
	s := newSandbox(t)
	s.writeFile(filepath.Join(s.project, "p.yaml"), "publish: true\nprofiles:\n  e:\n")
	if r := s.run("validate", "p.yaml"); r.ExitCode != 0 || !strings.Contains(r.Stdout, "p.yaml: warning: e: no env vars, no extends, and no unset") {
		t.Fatalf("exit %d, stdout: %s, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
	if r := s.run("validate", "--strict", "p.yaml"); r.ExitCode != 3 || !strings.Contains(r.Stderr, "warnings treated as errors") {
		t.Fatalf("exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
}

// TestValidatePublishRefusesUnusableRecord pins the record refusal: a marked
// file declaring a remote whose source cannot resolve is an error, so the file
// is never reported clean and the run fails.
func TestValidatePublishRefusesUnusableRecord(t *testing.T) {
	s := newSandbox(t)
	s.writeFile(filepath.Join(s.project, "p.yaml"), "publish: true\nremotes:\n  r:\n    url: not a source\n")
	r := s.run("validate", "p.yaml")
	if r.ExitCode != 3 || !strings.Contains(r.Stdout, "p.yaml: error:") {
		t.Fatalf("exit %d, stdout: %s, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
}

// TestValidateUnreadablePath pins the unreadable path: a named path nothing can
// be read from is checked, failed, and reported as a cannot-read error.
func TestValidateUnreadablePath(t *testing.T) {
	s := newSandbox(t)
	r := s.run("validate", s.project)
	if r.ExitCode != 3 || !strings.Contains(r.Stdout, "error: cannot read") {
		t.Fatalf("exit %d, stdout: %s, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
}

// TestValidatePublishRefusesNoPrefixExtends pins the publish-mode rule the pull
// applies one stage later: an extends target spelled record/profile under a
// declared no_prefix record never resolves for a consumer, so validate refuses
// the file where the author can act on the finding.
func TestValidatePublishRefusesNoPrefixExtends(t *testing.T) {
	s := newSandbox(t)
	s.writeFile(filepath.Join(s.project, "f.yaml"),
		"publish: true\nremotes:\n  r: { url: https://example.invalid/r.yaml, no_prefix: true }\nprofiles:\n  a: { extends: r/x, env: { K: v } }\n")
	r := s.run("validate", "--strict", "f.yaml")
	if r.ExitCode != 3 {
		t.Fatalf("exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if !strings.Contains(r.Stdout, `f.yaml: error: profile "a" extends "r/x", but record "r" is declared with no_prefix`) {
		t.Fatalf("stdout misses the no-prefix extends refusal:\n%s", r.Stdout)
	}
}

// TestValidateNotePassesStrict pins the bottom rung of the severity ladder: a
// file whose only finding is a note passes even under --strict, and the note
// line takes the verdict line's place.
func TestValidateNotePassesStrict(t *testing.T) {
	s := newSandbox(t)
	s.writeFile(filepath.Join(s.project, "p.yaml"),
		"remotes:\n  r:\n    url: https://example.invalid/r.yaml\n    no_prefix: true\nprofiles:\n  a:\n    extends: ghost\n")
	r := s.run("validate", "--strict", "p.yaml")
	if r.ExitCode != 0 ||
		!strings.Contains(r.Stdout, "p.yaml: note:") ||
		strings.Contains(r.Stdout, "✓ valid") {
		t.Fatalf("exit %d, stdout: %s, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
}

// TestValidateUnreadablePathsDoNotStopTheRest pins the per-file error: paths
// nothing can be read from fail their own check while the healthy file beside
// them is still reported, and the summary counts both failures.
func TestValidateUnreadablePathsDoNotStopTheRest(t *testing.T) {
	s := newSandbox(t)
	s.writeFile(filepath.Join(s.project, "ok.yaml"), "profiles:\n  p:\n    env:\n      K: v\n")
	r := s.run("validate", s.project, "missing.yaml", "ok.yaml")
	if r.ExitCode != 3 ||
		!strings.Contains(r.Stdout, s.project+": error: cannot read:") ||
		// A missing file says so plainly; other read failures keep the OS text.
		!strings.Contains(r.Stdout, "missing.yaml: error: config file does not exist") ||
		!strings.Contains(r.Stdout, "ok.yaml: ✓ valid as a local config") ||
		!strings.Contains(r.Stderr, "2 of 3 files failed") {
		t.Fatalf("exit %d, stdout: %s, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
}

// TestValidateNamedFileDanglingDefaultFails pins the named-file default check
// end to end: a default naming no profile fails the file as an error, not a
// warning that only --strict would catch.
func TestValidateNamedFileDanglingDefaultFails(t *testing.T) {
	s := newSandbox(t)
	s.writeFile(filepath.Join(s.project, "ci.yaml"), "profiles:\n  dev:\n    env:\n      K: v\ndefault: ghost\n")
	r := s.run("validate", "ci.yaml")
	if r.ExitCode != 3 || !strings.Contains(r.Stdout, `ci.yaml: error: default "ghost" names no profile`) {
		t.Fatalf("exit %d, stdout: %s, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
}

// TestValidateMergedDanglingDefault pins the same finding in the no-files mode:
// the merged view's default names no profile, so the run fails with the line
// carrying no profile label.
func TestValidateMergedDanglingDefault(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  dev:\n    env:\n      K: v\ndefault: ghost\n")
	r := s.run("validate")
	if r.ExitCode != 3 || !strings.Contains(r.Stdout, `error: default "ghost" names no profile`) {
		t.Fatalf("exit %d, stdout: %s, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
}

// TestValidateStrictCatchesPlaintextURLCredential pins the publish gate on a
// value that embeds credentials under a generic key: --strict fails and names
// the key, so a forgotten encrypt cannot ship in a publish file.
func TestValidateStrictCatchesPlaintextURLCredential(t *testing.T) {
	s := newSandbox(t)
	s.writeFile(filepath.Join(s.project, "team.yaml"), "publish: true\nprofiles:\n  work:\n    env:\n      DATABASE_URL: postgres://user:pass@db.internal:5432/app\n")
	r := s.run("validate", "--strict", "team.yaml")
	if r.ExitCode != 3 {
		t.Fatalf("exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if !strings.Contains(r.Stdout, `team.yaml: warning: work: "DATABASE_URL" embeds URL credentials but is stored in plaintext`) {
		t.Fatalf("stdout misses the warning:\n%s", r.Stdout)
	}
}

// TestValidateExplainsASetAndUnsetCopy pins the upgrade path for a profile
// that sets and unsets one key: the loader refuses the file, and validate
// names the file, the profile and the key before failing with the refusal.
// Named alone, the same file fails the check with the refusal as an error.
func TestValidateExplainsASetAndUnsetCopy(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  dev:\n    env:\n      K: v\n    unset: [K]\n")
	r := s.run("validate")
	if r.ExitCode != 3 {
		t.Fatalf("exit %d, stdout: %s, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
	if !strings.Contains(r.Stdout, `local: warning: dev: sets and unsets "K" in one copy`) {
		t.Fatalf("stdout misses the explanation:\n%s", r.Stdout)
	}
	if !strings.Contains(r.Stderr, `profile "dev" both sets and unsets "K"`) {
		t.Fatalf("stderr misses the load refusal:\n%s", r.Stderr)
	}

	s.writeFile(filepath.Join(s.project, "team.yaml"), "profiles:\n  dev:\n    env:\n      K: v\n    unset: [K]\n")
	r = s.run("validate", "team.yaml")
	if r.ExitCode != 3 || !strings.Contains(r.Stdout, `team.yaml: error: profile "dev" both sets and unsets "K"; keep one`) {
		t.Fatalf("exit %d, stdout: %s, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
}

// TestValidateWarnsAnUnsetHidingAHigherValue pins the third migration case:
// an unset in the global copy now also hides the value a parent brings from
// the local file, which older releases let through.
func TestValidateWarnsAnUnsetHidingAHigherValue(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal("profiles:\n  p1:\n    unset: [A]\n")
	s.writeLocal("profiles:\n  p0:\n    env:\n      A: l\n  p1:\n    extends: p0\n")
	r := s.run("validate")
	if r.ExitCode != 0 || !strings.Contains(r.Stdout, `warning: p1: the global copy's unset of "A" now also hides the value p0 (local) brings`) {
		t.Fatalf("exit %d, stdout: %s, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
}
