package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/render"
	"github.com/neiromaster/enver/internal/store"
	"github.com/neiromaster/enver/internal/workspace"
	"github.com/spf13/cobra"
)

func TestDedupIssuesSortedByFileProfileKind(t *testing.T) {
	out := dedupIssues([]config.Issue{
		{File: "b.yaml", Profile: "a", Kind: config.KindCycle},
		{File: "c.yaml", Profile: "b", Kind: config.KindDanglingExtends},
		{File: "a.yaml", Profile: "a", Kind: config.KindDanglingExtends},
		{File: "a.yaml", Profile: "b", Kind: config.KindCycle},
	})
	// Current sort order: by File, then Profile, then Kind
	// "cycle" < "dangling-extends" alphabetically
	want := []struct {
		file, profile string
		kind          config.IssueKind
	}{
		{"a.yaml", "a", config.KindDanglingExtends},
		{"a.yaml", "b", config.KindCycle},
		{"b.yaml", "a", config.KindCycle},
		{"c.yaml", "b", config.KindDanglingExtends},
	}
	for i, w := range want {
		if out[i].File != w.file || out[i].Profile != w.profile || out[i].Kind != w.kind {
			t.Fatalf("out[%d] = %s/%s/%s, want %s/%s/%s", i, out[i].File, out[i].Profile, out[i].Kind, w.file, w.profile, w.kind)
		}
	}
}

func TestCheckFile(t *testing.T) {
	for _, c := range []struct {
		name, path, in string
		strict         bool
		want           []string
		failed         bool
		exact          int
	}{
		{"publish slash", "team.yaml", "publish: true\nprofiles:\n  \"llm/qwen\":\n    env:\n      K: v\n", true,
			[]string{`team.yaml: error: profile "llm/qwen" is not a bare upstream profile name`}, true, 0},
		{"local slash", "ci.yaml", "profiles:\n  \"llm/qwen\":\n    env:\n      K: v\n", true,
			[]string{"ci.yaml: ✓ valid as a local config"}, false, 0},
		{"skipped", "other.yaml", "name: ci\non: [push]\n", true,
			[]string{"other.yaml: skipped: not an enver config"}, false, 0},
		{"unknown key", "typo.yaml", "publish: true\nprofiles: {}\nprofile: {}\n", true,
			[]string{`typo.yaml: error: unknown top-level key "profile"`}, true, 0},
		{"marked empty, strict", "m.yaml", "publish: true\n", true,
			[]string{"m.yaml: warning: marked for publication but declares neither profiles nor remotes"}, true, 0},
		{"marked empty, lax", "m.yaml", "publish: true\n", false,
			[]string{"m.yaml: warning: marked for publication but declares neither profiles nor remotes"}, false, 0},
		{"bad mark", "b.yaml", "publish: yes\nprofiles: {}\n", true,
			[]string{"b.yaml: error: publish: want the boolean true"}, true, 0},
		{"misplaced mark", "mp.yaml", "profiles:\n  a:\n    publish: true\n    env:\n      K: v\n", true,
			[]string{"mp.yaml: error: publish is not a profile field; the mark belongs at the top level of the file"}, true, 0},
		{"type error", "t.yaml", "publish: true\nprofiles: []\n", true,
			[]string{"t.yaml: error:", "cannot unmarshal"}, true, 1},
		{"env value type error", "e.yaml", "profiles:\n  a:\n    env:\n      K: [x]\n", true,
			[]string{"e.yaml: error:", "cannot unmarshal"}, true, 1},
	} {
		lines, failed := checkFile(c.path, []byte(c.in), c.strict)
		if failed != c.failed {
			t.Errorf("%s: failed = %v, want %v", c.name, failed, c.failed)
		}
		if c.exact > 0 && len(lines) != c.exact {
			t.Errorf("%s: %d lines, want exactly %d: %q", c.name, len(lines), c.exact, lines)
		}
		for _, l := range lines {
			if strings.Contains(l, "\n") {
				t.Errorf("%s: line %q carries a newline; every finding is one line", c.name, l)
			}
		}
		for _, w := range c.want {
			if !slices.ContainsFunc(lines, func(l string) bool { return strings.Contains(l, w) }) {
				t.Errorf("%s: lines %q lack %q", c.name, lines, w)
			}
		}
	}
}

// TestDedupPaths pins the key: two spellings of one file count once, the first
// spelling is kept, and input order survives.
func TestDedupPaths(t *testing.T) {
	got := dedupPaths([]string{"x.yaml", "x.yaml", "./x.yaml", "y.yaml"})
	if want := []string{"x.yaml", "y.yaml"}; !slices.Equal(got, want) {
		t.Fatalf("dedupPaths = %q, want %q", got, want)
	}
	if got := dedupPaths([]string{}); got != nil {
		t.Fatalf("dedupPaths of nothing = %q, want nil", got)
	}
}

// TestRunFileValidateDeduplicatesPaths pins the run: one file named in three
// spellings is read and judged once, so the verdict prints once and the
// summary counts one file.
func TestRunFileValidateDeduplicatesPaths(t *testing.T) {
	p := filepath.Join(t.TempDir(), "ci.yaml")
	if err := os.WriteFile(p, []byte("profiles:\n  dev:\n    env:\n      K: v\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	alt := filepath.Dir(p) + "/./" + filepath.Base(p)

	var out bytes.Buffer
	if err := runFileValidate(&out, []string{p, p, alt}, false, render.Session{}); err != nil {
		t.Fatalf("runFileValidate = %v, stdout:\n%s", err, out.String())
	}
	if got := strings.Count(out.String(), "✓ valid as a local config"); got != 1 {
		t.Fatalf("verdict printed %d times, want 1:\n%s", got, out.String())
	}
	if got := strings.Count(out.String(), p+": "); got != 1 {
		t.Fatalf("path label printed %d times, want 1:\n%s", got, out.String())
	}
}

func TestRunFileValidateSummary(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	good := write("good.yaml", "profiles:\n  p:\n    env:\n      K: v\n")
	skipped := write("note.yaml", "name: ci\non: [push]\n")
	warn := write("warn.yaml", "publish: true\n")
	bad := write("bad.yaml", "publish: true\nprofiles:\n  \"a/b\":\n    env:\n      K: v\n")
	missing := filepath.Join(dir, "missing.yaml")
	all := []string{good, skipped, warn, bad, missing}

	var out bytes.Buffer
	err := runFileValidate(&out, all, false, render.Session{})
	if err == nil || err.Error() != "2 of 4 files failed" || strings.Contains(err.Error(), "treated as errors") {
		t.Fatalf("lax summary = %v", err)
	}
	for _, want := range []string{
		"good.yaml: ✓ valid as a local config",
		"note.yaml: skipped: not an enver config",
		"warn.yaml: warning: marked for publication but declares neither profiles nor remotes",
		`bad.yaml: error: profile "a/b" is not a bare upstream profile name`,
		"missing.yaml: error: config file does not exist",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("stdout lacks %q:\n%s", want, out.String())
		}
	}
	if i, j := strings.Index(out.String(), "good.yaml:"), strings.Index(out.String(), "missing.yaml:"); i > j {
		t.Fatalf("files out of order:\n%s", out.String())
	}

	out.Reset()
	if err := runFileValidate(&out, all, true, render.Session{}); err == nil || err.Error() != "3 of 4 files failed (warnings treated as errors)" {
		t.Fatalf("strict summary = %v", err)
	}

	out.Reset()
	if err := runFileValidate(&out, []string{bad, missing}, true, render.Session{}); err == nil || err.Error() != "2 of 2 files failed" || strings.Contains(err.Error(), "treated as errors") {
		t.Fatalf("errors-only strict summary = %v", err)
	}

	out.Reset()
	if err := runFileValidate(&out, []string{good, skipped}, false, render.Session{}); err != nil {
		t.Fatalf("a run without a failing file = %v", err)
	}
	if got := out.String(); !strings.Contains(got, "skipped: not an enver config") || !strings.Contains(got, "✓ valid as a local config") || strings.Contains(got, "failed") {
		t.Fatalf("clean run stdout:\n%s", got)
	}
}

func TestValidateMergedStrictFailsOnWarning(t *testing.T) {
	en := newCLI()
	chdirTemp(t)
	en.saveGlobalFlags(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := os.WriteFile(store.LocalPath(), []byte("profiles:\n  e:\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	allowIfLocal(t, store.LocalPath())
	en.validateStrict = true
	t.Cleanup(func() { en.validateStrict = false })

	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	if err := en.validateCmd.RunE(cmd, nil); err == nil || err.Error() != "config has warnings treated as errors (--strict)" {
		t.Fatalf("strict over a warning = %v", err)
	}
	if !strings.Contains(out.String(), "warning: e: no env vars, no extends, and no unset") {
		t.Fatalf("stdout lacks the warning line:\n%s", out.String())
	}

	en.validateStrict = false
	out.Reset()
	if err := en.validateCmd.RunE(cmd, nil); err != nil {
		t.Fatalf("a warning alone must not fail without --strict: %v", err)
	}
}

func TestValidateFilesUnderFileFlag(t *testing.T) {
	en := newCLI()
	dir := chdirTemp(t)
	en.saveGlobalFlags(t)
	for _, name := range []string{"a.yaml", "b.yaml"} {
		body := "publish: true\nprofiles:\n  \"x/y\":\n    env:\n      K: v\n"
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	en.globalFlags.file = "a.yaml"

	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	if err := en.validateCmd.RunE(cmd, []string{"b.yaml"}); err == nil || err.Error() != "2 of 2 files failed" {
		t.Fatalf("RunE = %v", err)
	}
	if i, j := strings.Index(out.String(), "a.yaml:"), strings.Index(out.String(), "b.yaml:"); i > j {
		t.Fatalf("--file's file must be checked first:\n%s", out.String())
	}
}

// TestValidateHelpNamesDanglingDefault pins the help and comment wording the
// default check and the checked-once rule owe a reader: the Long text names
// both, and the gate comment no longer explains the exemption by a consumer.
func TestValidateHelpNamesDanglingDefault(t *testing.T) {
	en := newCLI()
	for _, want := range []string{"default naming no profile", "checked once"} {
		if !strings.Contains(en.validateCmd.Long, want) {
			t.Errorf("validateCmd.Long lacks %q", want)
		}
	}
	for _, c := range []struct{ path, stale string }{
		{filepath.Join("..", "..", "cmd", "enver", "validatecmd.go"), "a publish file's default is the consumer's"},
		{filepath.Join("..", "..", "internal", "config", "remotes.go"), "empty otherwise"},
	} {
		data, err := os.ReadFile(c.path)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte(c.stale)) {
			t.Errorf("%s still says %q", c.path, c.stale)
		}
	}
}

// TestCheckFileVerdictDanglingDefault pins the local-file default check: a
// default naming no profile is an error, so the file fails without --strict,
// and the line carries no profile prefix to misread as one.
func TestCheckFileVerdictDanglingDefault(t *testing.T) {
	v := checkFileVerdict("ci.yaml", []byte("profiles:\n  dev:\n    env:\n      K: v\ndefault: ghost\n"), false, render.Session{})
	if !v.failed {
		t.Fatalf("failed = false without --strict, lines: %q", v.lines)
	}
	if want := `ci.yaml: error: default "ghost" names no profile`; !slices.Contains(v.lines, want) {
		t.Fatalf("lines = %q, want %q", v.lines, want)
	}
}

// TestCheckFileVerdictStatesAStepAfterItsFact: a finding whose next step is
// a sentence keeps one line: the step follows the fact on the finding's own
// line. A sentence is printed as written, so the flags of the run stay out of
// it; only a step that is one command gets a line of its own.
func TestCheckFileVerdictStatesAStepAfterItsFact(t *testing.T) {
	v := checkFileVerdict("f.yaml", []byte("profiles:\n  a:\n    env:\n      TOKEN: enc:v1:YWJj\n"), false, render.Session{Config: "c.yaml"})
	want := "f.yaml: error: a/TOKEN carries enc:v1:, which this enver build cannot read; run enver decrypt with a release that reads that format, then enver encrypt with this build"
	if !v.failed || len(v.lines) != 1 || v.lines[0] != want {
		t.Fatalf("failed = %v, lines = %q, want the one line %q", v.failed, v.lines, want)
	}
}

// TestCheckFileVerdictPublishIgnoresDefault pins the publish file's exemption:
// a marked file is judged by what a consumer's pull applies, so the local-file
// default check stays out of it.
func TestCheckFileVerdictPublishIgnoresDefault(t *testing.T) {
	v := checkFileVerdict("team.yaml", []byte("publish: true\nprofiles:\n  dev:\n    env:\n      K: v\ndefault: ghost\n"), false, render.Session{})
	if v.failed {
		t.Fatalf("a publish file must not fail on its default, lines: %q", v.lines)
	}
	for _, line := range v.lines {
		if strings.Contains(line, "names no profile") {
			t.Fatalf("publish file got the local-file default check: %q", v.lines)
		}
	}
}

// TestCheckFileStatesACommandStepOnItsOwnLine: when the next step of a
// finding is a command, the report states the fact on the finding's line and
// the command on the line after it, with the flags of the run after its verb.
// A command spelled inside a report line was neither told from the words
// around it nor given the flags of the run, and a line with a path to a file
// in it is not one a shell runs as it is.
func TestCheckFileStatesACommandStepOnItsOwnLine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("mode bits say nothing about access on Windows")
	}
	path := filepath.Join(t.TempDir(), "with space", "f.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("profiles:\n  a:\n    env:\n      ~TOKEN: plain\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	v := checkFileVerdict(path, data, false, render.Session{Config: "c.yaml", File: "other.yaml"})
	// The marked plaintext value is a warning of its own, and it comes first.
	want := []string{
		path + `: warning: a: "TOKEN" is marked secret but stored in plaintext`,
		path + ": warning: " + path + " is readable by other users (mode 0644) and holds plaintext secrets",
		`  hint: run chmod 600 "` + path + `", or enver encrypt --config c.yaml --file "` + path + `"`,
	}
	if v.failed || v.strictOnly || !slices.Equal(v.lines, want) {
		t.Fatalf("failed = %v, strictOnly = %v, lines = %q, want %q", v.failed, v.strictOnly, v.lines, want)
	}
	for _, line := range v.lines {
		if strings.Contains(line, "\n") {
			t.Fatalf("line %q carries a newline; the step is a line of the report, not part of another", line)
		}
		if strings.Contains(line, "`") {
			t.Fatalf("line %q carries backquotes; a command is printed ready to copy", line)
		}
	}
}

// TestValidateMergedReturnsAFailedWriteOfTheReport: the findings printed
// before a load error are the report, and a report that cannot be written
// fails the command with the write error. The load error is returned only
// when the report reached its writer.
func TestValidateMergedReturnsAFailedWriteOfTheReport(t *testing.T) {
	en := newCLI()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	body := "profiles:\n  p:\n    env:\n      A: \"1\"\n    unset: [A]\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.New(workspace.Flags{ConfigPath: path})
	if err != nil {
		t.Fatal(err)
	}
	r := &strings.Builder{}
	errW := &strings.Builder{}
	_ = en.validateMerged(ws, r, errW)
	if len(r.String()) == 0 {
		t.Fatalf("the report must state the set-and-unset copy before the load error")
	}
	failed := en.validateMerged(ws, &failingWriter{}, errW)
	if failed == nil || !errors.Is(failed, errWriteFailed) {
		t.Fatalf("a report that cannot be written must fail the command with the write error, got %v", failed)
	}
}

var errWriteFailed = errors.New("write failed")

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errWriteFailed }
