// Package e2e drives the assembled enver binary as a black box: real process,
// real exit codes, real env ladder, real files on disk.
package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// enverBin is the binary TestMain builds once for the whole suite.
var enverBin string

func TestMain(m *testing.M) {
	// The --editor tests put this test binary in EDITOR: re-entered with a
	// plan (see fakeEditor) it edits the file it is handed instead of
	// running the suite.
	if os.Getenv("ENVER_E2E_EDITOR_PLAN") != "" {
		os.Exit(fakeEditor())
	}
	dir, err := os.MkdirTemp("", "enver-e2e-bin")
	if err != nil {
		fmt.Fprintln(os.Stderr, "e2e: temp dir:", err)
		os.Exit(2)
	}

	enverBin = filepath.Join(dir, "enver")
	if runtime.GOOS == "windows" {
		enverBin += ".exe"
	}
	// Coverage runs are keyed on GOCOVERDIR alone: when set, the enver binary
	// is built instrumented and the children contribute covdata through it.
	// Plain builds stay unchanged — an instrumented binary without GOCOVERDIR
	// warns on every child run. The directory must be absolute: go test runs
	// this test binary with the package dir as cwd, so a relative GOCOVERDIR
	// would silently resolve against the wrong base.
	covDir := os.Getenv("GOCOVERDIR")
	buildArgs := []string{"go", "build"}
	if covDir != "" {
		if !filepath.IsAbs(covDir) {
			fmt.Fprintf(os.Stderr, "e2e: GOCOVERDIR must be absolute (go test runs test binaries in the package dir), got: %s\n", covDir)
			os.Exit(2)
		}
		buildArgs = append(buildArgs, "-cover")
	}
	// The e2e tag takes the OS keychain out of the binary, so a child that
	// stores a key never reaches the real keychain of the machine running the
	// tests.
	buildArgs = append(buildArgs, "-tags", "e2e", "-o", enverBin, "./cmd/enver")
	build := exec.Command(buildArgs[0], buildArgs[1:]...)
	build.Dir = repoRoot()
	if out, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "e2e: build enver: %v\n%s", err, out)
		os.Exit(2)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// repoRoot returns the module root, two levels above this package directory.
func repoRoot() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		panic("e2e: cannot locate the source file")
	}
	return filepath.Dir(filepath.Dir(filepath.Dir(file)))
}

type sandbox struct {
	t       *testing.T
	home    string
	project string
	env     []string
}

func newSandbox(t *testing.T) *sandbox {
	t.Helper()
	home := resolvedDir(t, t.TempDir())
	project := filepath.Join(resolvedDir(t, t.TempDir()), "proj")
	if err := os.Mkdir(project, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgHome := filepath.Join(home, ".config")
	// Red line: the sandbox must never collide with the real user config.
	if real := os.Getenv("XDG_CONFIG_HOME"); real != "" && real == cfgHome {
		t.Fatalf("sandbox config home %s collides with the real one", cfgHome)
	}
	env := filterEnv(os.Environ(), "HOME", "USERPROFILE", "XDG_CONFIG_HOME", "ENVER_KEY", "EDITOR")
	env = append(env,
		"HOME="+home,
		"USERPROFILE="+home,
		"XDG_CONFIG_HOME="+cfgHome,
	)
	return &sandbox{t: t, home: home, project: project, env: env}
}

// resolvedDir returns dir with symbolic links resolved, so the paths the
// child derives from its working directory match the sandbox's own: on
// macOS t.TempDir() lies under /var, whose real path is /private/var, and
// the child's working directory is reported resolved.
func resolvedDir(t *testing.T, dir string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

func (s *sandbox) configPath() string {
	return filepath.Join(s.home, ".config", "enver", "config.yaml")
}

func (s *sandbox) keyPath() string {
	return filepath.Join(s.home, ".config", "enver", "key")
}

func (s *sandbox) localPath() string {
	return filepath.Join(s.project, ".enver.yaml")
}

// writeLocal writes the project's ./.enver.yaml and allows it, the way a
// user who wrote the file would; writeLocalUntrusted leaves it unallowed.
func (s *sandbox) writeLocal(content string) {
	s.t.Helper()
	s.writeLocalUntrusted(content)
	if r := s.run("allow"); r.ExitCode != 0 {
		s.t.Fatalf("allow: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
}

func (s *sandbox) writeLocalUntrusted(content string) {
	s.t.Helper()
	s.writeFile(s.localPath(), content)
}

func (s *sandbox) writeGlobal(content string) {
	s.t.Helper()
	s.writeFile(s.configPath(), content)
}

func (s *sandbox) writeFile(path, content string) {
	s.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil { //nolint:gosec // paths under the test sandbox
		s.t.Fatal(err)
	}
}

func (s *sandbox) readFile(path string) string {
	s.t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		s.t.Fatal(err)
	}
	return string(data)
}

func (s *sandbox) readLocal() string {
	return s.readFile(s.localPath())
}

func (s *sandbox) setEnv(k, v string) {
	s.env = append(s.env, k+"="+v)
}

// filterEnv drops the named variables from a KEY=VALUE environment.
func filterEnv(env []string, keys ...string) []string {
	dropped := make(map[string]bool, len(keys))
	for _, k := range keys {
		dropped[k] = true
	}
	filtered := make([]string, 0, len(env))
	for _, kv := range env {
		if !dropped[strings.SplitN(kv, "=", 2)[0]] {
			filtered = append(filtered, kv)
		}
	}
	return filtered
}

// dropEnv removes the named variables from the sandbox environment so a test
// can exercise a lower rung of the config-home ladder.
func (s *sandbox) dropEnv(keys ...string) {
	s.t.Helper()
	s.env = filterEnv(s.env, keys...)
}

type result struct {
	ExitCode int
	Stdout   string
	Stderr   string
}

// run executes the built binary against the sandbox. A timeout kills the
// child and fails the test: a prompt waiting on a missing terminal must not
// hang the suite.
func (s *sandbox) run(args ...string) result {
	s.t.Helper()
	return s.runWithStdin("", args...)
}

// binaryVersion is the version the built binary reports. Unlike the test
// process's own version it carries the VCS stamp the toolchain embeds, so
// output checks against a locally built enver take it from --version.
func binaryVersion(t *testing.T, s *sandbox) string {
	t.Helper()
	r := s.run("--version")
	if r.ExitCode != 0 {
		t.Fatalf("enver --version: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	return strings.TrimPrefix(strings.TrimSpace(r.Stdout), "enver version ")
}

// runWithStdin is run with stdin carrying input, for the commands that read
// their data from it.
func (s *sandbox) runWithStdin(input string, args ...string) result {
	s.t.Helper()
	return s.runCommand(enverBin, input, args...)
}

// runProgram starts an executable that is not the enver binary — a shim
// script, say — with the sandbox's environment and working directory.
func (s *sandbox) runProgram(exe string, args ...string) result {
	s.t.Helper()
	return s.runCommand(exe, "", args...)
}

// runCommand runs exe with the sandbox environment; a timeout kills the child
// and fails the test, so a prompt waiting on a missing terminal cannot hang
// the suite.
func (s *sandbox) runCommand(exe, input string, args ...string) result {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = s.project
	cmd.Env = s.env
	cmd.Stdin = strings.NewReader(input)
	var out, errB bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errB
	err := cmd.Run()
	if ctx.Err() != nil {
		s.t.Fatalf("%s %v hung past the 10s timeout", exe, args)
	}
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			s.t.Fatalf("%s %v: %v", exe, args, err)
		}
		code = ee.ExitCode()
	}
	return result{ExitCode: code, Stdout: out.String(), Stderr: errB.String()}
}

// fakeEditorSep separates the steps of a fake editor plan.
const fakeEditorSep = "\n@@@\n"

// fakeEditor plays the editor the edit --editor tests put in EDITOR: this
// test binary, re-entered with ENVER_E2E_EDITOR_PLAN naming a plan file. Each
// run takes the next step of the plan — steps joined by fakeEditorSep:
//
//	write\n<content>  replace the file it was handed with <content>
//	concurrent\n<content>  replace the sandbox target as well as the copy
//	noop              leave the file as it is and exit 0
//	fail              leave the file as it is and exit 3
//
// When ENVER_E2E_EDITOR_LOG names a file, the run's arguments and the bytes
// it found are appended to it as one line of JSON. The file being edited is
// the last argument.
func fakeEditor() int {
	planName := os.Getenv("ENVER_E2E_EDITOR_PLAN")
	plan, err := os.ReadFile(planName) //nolint:gosec // the plan path is set by the test
	if err != nil {
		fmt.Fprintln(os.Stderr, "fake editor: plan:", err)
		return 1
	}
	steps := strings.Split(string(plan), fakeEditorSep)
	step := steps[0]
	if strings.TrimSpace(step) == "" {
		fmt.Fprintln(os.Stderr, "fake editor: the plan has no steps left")
		return 1
	}
	if err := os.WriteFile(planName, []byte(strings.Join(steps[1:], fakeEditorSep)), 0o600); err != nil { //nolint:gosec // the plan path is set by the test
		fmt.Fprintln(os.Stderr, "fake editor: plan:", err)
		return 1
	}
	file := os.Args[len(os.Args)-1]
	if logName := os.Getenv("ENVER_E2E_EDITOR_LOG"); logName != "" {
		found, _ := os.ReadFile(file) //nolint:gosec // the editor is handed the file it edits

		line, _ := json.Marshal(struct {
			Args    []string `json:"args"`
			Content string   `json:"content"`
		}{os.Args[1:], string(found)})
		f, err := os.OpenFile(logName, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // the log path is set by the test
		if err != nil {
			fmt.Fprintln(os.Stderr, "fake editor: log:", err)
			return 1
		}
		_, _ = f.Write(append(line, '\n'))
		_ = f.Close()
	}
	action, content, _ := strings.Cut(step, "\n")
	switch action {
	case "concurrent":
		target := os.Getenv("ENVER_E2E_EDITOR_TARGET")
		if err := os.WriteFile(target, []byte(editAfter), 0o600); err != nil { //nolint:gosec // the test supplies its sandbox target
			return 1
		}
		fallthrough
	case "write":
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil { //nolint:gosec // the editor is handed the file it edits
			fmt.Fprintln(os.Stderr, "fake editor:", err)
			return 1
		}
		return 0
	case "noop":
		return 0
	case "fail":
		return 3
	}
	fmt.Fprintln(os.Stderr, "fake editor: unknown step", action)
	return 1
}
