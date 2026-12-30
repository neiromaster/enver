package e2e

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/render"
)

// shimTarget is the file a shim named name is written to in dir on this
// platform: the bare name on unix, name.cmd on Windows.
func shimTarget(dir, name string) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(dir, name+".cmd")
	}
	return filepath.Join(dir, name)
}

// runShimScript runs the shim file the way a shell would find it by name: the
// file itself on unix, through cmd on Windows, where a .cmd is not an
// executable image.
func runShimScript(t *testing.T, s *sandbox, path string, args ...string) result {
	t.Helper()
	if runtime.GOOS == "windows" {
		return s.runProgram("cmd", append([]string{"/c", path}, args...)...)
	}
	return s.runProgram(path, args...)
}

// shimChild is the command the shim is made for and the arguments that make
// it print the profile's variable: the shell the platform always has, asked
// in its own words. Windows reads the variable with a set prefix so no
// percent sign passes through the outer cmd that starts the batch file.
func shimChild() (cmd string, args []string, printed string) {
	if runtime.GOOS == "windows" {
		return "cmd", []string{"/c", "set SHIM_VAR"}, "SHIM_VAR=from-profile"
	}
	return "sh", []string{"-c", `printf %s "$SHIM_VAR"`}, "from-profile"
}

// shimChildCmd is the command name alone, for the tests that never run it.
func shimChildCmd() string {
	cmd, _, _ := shimChild()
	return cmd
}

// Each wrapper identifies itself at invocation, including after a move.
// expectedShimScript is the script body for the built binary: the absolute
// path of enver, the profile and the command, each quoted for the script's
// own shell, and every argument passed through.
func expectedShimScript(exe, profile, cmd string) string {
	if runtime.GOOS == "windows" {
		return "@echo off\r\nsetlocal DisableDelayedExpansion\r\n\"" + exe + "\" x --shim-path \"%~f0\" \"" + profile + "\" -- \"" + cmd + "\" %*\r\n"
	}
	return "#!/bin/sh\nexec '" + exe + "' x --shim-path \"$0\" '" + profile + "' -- '" + cmd + "' \"$@\"\n"
}

// TestShimCreatesScriptThatRunsTheCommandWithTheProfile pins the created
// script: it lands in ~/.local/bin under the --as name, carries the absolute
// path of the enver binary, is executable, and running it gives the child the
// same environment as enver x <profile> -- <cmd> and passes its arguments.
func TestShimCreatesScriptThatRunsTheCommandWithTheProfile(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal("profiles:\n  p:\n    env:\n      SHIM_VAR: from-profile\n")
	cmdName, args, printed := shimChild()

	r := s.run("shim", "p", cmdName, "--as", "psh")
	if r.ExitCode != 0 {
		t.Fatalf("shim: exit %d\nstdout:\n%s\nstderr:\n%s", r.ExitCode, r.Stdout, r.Stderr)
	}
	target := shimTarget(filepath.Join(s.home, ".local", "bin"), "psh")
	if want := "✓ created ~/.local/bin/" + filepath.Base(target) + "\n"; r.Stdout != want {
		t.Fatalf("shim stdout = %q, want %q", r.Stdout, want)
	}
	resolved, err := filepath.EvalSymlinks(enverBin)
	if err != nil {
		t.Fatal(err)
	}
	if want := expectedShimScript(resolved, "p", cmdName); s.readFile(target) != want {
		t.Fatalf("script:\n%s\nwant:\n%s", s.readFile(target), want)
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(target)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm()&0o111 == 0 {
			t.Fatalf("shim %s is not executable: mode %v", target, fi.Mode())
		}
	}

	viaShim := runShimScript(t, s, target, args...)
	direct := s.run(append([]string{"x", "p", "--", cmdName}, args...)...)
	if viaShim.ExitCode != 0 {
		t.Fatalf("shim run: exit %d, stderr: %s", viaShim.ExitCode, viaShim.Stderr)
	}
	if viaShim.Stdout != direct.Stdout {
		t.Fatalf("shim run stdout = %q, want the enver x child's %q", viaShim.Stdout, direct.Stdout)
	}
	if strings.TrimSpace(viaShim.Stdout) != printed {
		t.Fatalf("shim run stdout = %q, want %q", viaShim.Stdout, printed)
	}
}

// TestShimRefusesExistingFileWithoutForce pins that a file already at the
// target is left as it is, the run fails with exit 1, and the hint is the
// same command with --force.
func TestShimRefusesExistingFileWithoutForce(t *testing.T) {
	s := newSandbox(t)
	cmdName := shimChildCmd()
	target := shimTarget(filepath.Join(s.home, ".local", "bin"), "psh")
	s.writeFile(target, "keep me\n")

	r := s.run("shim", "p", cmdName, "--as", "psh")
	if r.ExitCode != 1 {
		t.Fatalf("shim over an existing file: exit %d\nstdout:\n%s\nstderr:\n%s", r.ExitCode, r.Stdout, r.Stderr)
	}
	if s.readFile(target) != "keep me\n" {
		t.Fatalf("existing file was changed:\n%s", s.readFile(target))
	}
	if r.Stdout != "" {
		t.Fatalf("shim stdout = %q, want empty", r.Stdout)
	}
	for _, want := range []string{
		"enver: ~/.local/bin/" + filepath.Base(target) + " already exists; not overwriting it\n",
		"  hint: enver shim p " + cmdName + " --as psh --force\n",
	} {
		if !strings.Contains(r.Stderr, want) {
			t.Fatalf("stderr = %q, missing %q", r.Stderr, want)
		}
	}
}

// TestShimForceOverwrites pins --force: the existing file becomes the script
// and runs the command with the profile.
func TestShimForceOverwrites(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal("profiles:\n  p:\n    env:\n      SHIM_VAR: from-profile\n")
	cmdName, args, printed := shimChild()
	target := shimTarget(filepath.Join(s.home, ".local", "bin"), "psh")
	s.writeFile(target, "old content\n")

	r := s.run("shim", "p", cmdName, "--as", "psh", "--force")
	if r.ExitCode != 0 {
		t.Fatalf("shim --force: exit %d\nstdout:\n%s\nstderr:\n%s", r.ExitCode, r.Stdout, r.Stderr)
	}
	resolved, err := filepath.EvalSymlinks(enverBin)
	if err != nil {
		t.Fatal(err)
	}
	if want := expectedShimScript(resolved, "p", cmdName); s.readFile(target) != want {
		t.Fatalf("script after --force:\n%s\nwant:\n%s", s.readFile(target), want)
	}
	viaShim := runShimScript(t, s, target, args...)
	if strings.TrimSpace(viaShim.Stdout) != printed {
		t.Fatalf("shim run after --force stdout = %q, want %q", viaShim.Stdout, printed)
	}
}

// TestShimDirWritesToTheNamedDirectory pins --dir: the script lands there,
// the default directory stays untouched, and the --force hint repeats --dir.
func TestShimDirWritesToTheNamedDirectory(t *testing.T) {
	s := newSandbox(t)
	dir := filepath.Join(s.home, "mybin")
	cmdName := shimChildCmd()

	r := s.run("shim", "p", cmdName, "--as", "psh", "--dir", dir)
	if r.ExitCode != 0 {
		t.Fatalf("shim --dir: exit %d\nstdout:\n%s\nstderr:\n%s", r.ExitCode, r.Stdout, r.Stderr)
	}
	target := shimTarget(dir, "psh")
	if want := "✓ created ~/mybin/" + filepath.Base(target) + "\n"; r.Stdout != want {
		t.Fatalf("shim stdout = %q, want %q", r.Stdout, want)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("shim not written to --dir: %v", err)
	}
	if _, err := os.Stat(shimTarget(filepath.Join(s.home, ".local", "bin"), "psh")); err == nil {
		t.Fatal("--dir also wrote to the default directory")
	}

	again := s.run("shim", "p", cmdName, "--as", "psh", "--dir", dir)
	if again.ExitCode != 1 {
		t.Fatalf("second shim --dir: exit %d, want 1", again.ExitCode)
	}
	wantHint := "  hint: enver shim p " + cmdName + " --as psh --dir " + render.Word(dir) + " --force\n"
	if !strings.Contains(again.Stderr, wantHint) {
		t.Fatalf("stderr = %q, missing %q", again.Stderr, wantHint)
	}
}

// TestShimUsageMistakes pins the refusals of the invocation: a missing --as
// name, a name that is a path, and the wrong count of arguments all exit 2.
func TestShimUsageMistakes(t *testing.T) {
	s := newSandbox(t)
	cmdName := shimChildCmd()
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"no --as", []string{"shim", "p", cmdName}, "--as <name> is required"},
		{"name with a slash", []string{"shim", "p", cmdName, "--as", "a/b"}, `invalid --as name "a/b": must be a file name, not a path`},
		{"name with a backslash", []string{"shim", "p", cmdName, "--as", `a\b`}, `invalid --as name "a\\b": must be a file name, not a path`},
		{"name ..", []string{"shim", "p", cmdName, "--as", ".."}, `invalid --as name "..": must be a file name, not a path`},
		{"one argument", []string{"shim", "p"}, "accepts 2 arg(s), received 1"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := s.run(c.args...)
			if r.ExitCode != 2 {
				t.Fatalf("exit %d, want 2\nstdout:\n%s\nstderr:\n%s", r.ExitCode, r.Stdout, r.Stderr)
			}
			if !strings.Contains(r.Stderr, c.want) {
				t.Fatalf("stderr = %q, missing %q", r.Stderr, c.want)
			}
			if r.Stdout != "" {
				t.Fatalf("stdout = %q, want empty", r.Stdout)
			}
		})
	}
}

// TestShimNotesADirectoryNotOnPath pins the note when the directory the
// script lands in is not one of PATH's entries: the shim would not be found
// by name, so the run says so on stderr; with the directory on PATH there is
// nothing to say.
func TestShimNotesADirectoryNotOnPath(t *testing.T) {
	s := newSandbox(t)
	cmdName := shimChildCmd()
	empty := filepath.Join(s.home, "empty-bin")

	s.setEnv(pathEnvKey(), empty)
	r := s.run("shim", "p", cmdName, "--as", "psh")
	if r.ExitCode != 0 {
		t.Fatalf("shim: exit %d\nstdout:\n%s\nstderr:\n%s", r.ExitCode, r.Stdout, r.Stderr)
	}
	if want := "enver: ~/.local/bin is not on PATH; add it to PATH so the shim is found by name\n"; r.Stderr != want {
		t.Fatalf("stderr = %q, want %q", r.Stderr, want)
	}

	dir := filepath.Join(s.home, "onpath")
	s.setEnv(pathEnvKey(), dir+string(os.PathListSeparator)+empty)
	r = s.run("shim", "p", cmdName, "--as", "psh2", "--dir", dir)
	if r.ExitCode != 0 {
		t.Fatalf("shim with the directory on PATH: exit %d\nstdout:\n%s\nstderr:\n%s", r.ExitCode, r.Stdout, r.Stderr)
	}
	if r.Stderr != "" {
		t.Fatalf("stderr = %q, want none when the directory is on PATH", r.Stderr)
	}
}

func TestShimForceRefusesSymlink(t *testing.T) {
	s := newSandbox(t)
	dir := t.TempDir()
	target := shimTarget(dir, "wrapper")
	victim := filepath.Join(dir, "other")
	s.writeFile(victim, "unchanged")
	before, err := os.Stat(victim)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, target); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlink unavailable: %v", err)
		}
		t.Fatal(err)
	}
	got := s.run("shim", "p", shimChildCmd(), "--dir", dir, "--as", "wrapper", "--force")
	after, err := os.Stat(victim)
	if err != nil {
		t.Fatal(err)
	}
	if got.ExitCode == 0 || !strings.Contains(got.Stderr, "link") || before.Mode() != after.Mode() || s.readFile(victim) != "unchanged" || !os.SameFile(before, after) {
		t.Fatal("link target changed or not refused")
	}
	if to, err := os.Readlink(target); err != nil || to != victim {
		t.Fatal("link changed")
	}
}

// Stand in for a shim with a harmless executable so even a missing guard
// can only print help, never recurse.
func TestShimLaunchLookup(t *testing.T) {
	selected, other := toolDir(t), toolDir(t)
	file := func(dir string) string { return filepath.Join(dir, "enver-tool"+filepath.Ext(enverBin)) }
	alias := filepath.Join(selected, "wrapper"+filepath.Ext(enverBin))
	if err := os.Link(file(selected), alias); err != nil {
		t.Fatal(err)
	}
	for _, remote := range []bool{false, true} {
		s := newSandbox(t)
		profile := "p"
		parent, child := other, selected
		if remote {
			parent, child = selected, other
			profile = "llm/p"
		}
		body := "profiles:\n  p:\n    env:\n      PATH: '" + strings.ReplaceAll(child, "'", "''") + "'\n"
		if remote {
			seedPolicyRemote(s, body, "    allow_keys: [PATH]\n", "")
		} else {
			s.writeGlobal(body)
		}
		s.setEnv(pathEnvKey(), parent)
		launch := func(identity string) result {
			return s.run("x", "--shim-path", identity, profile, "--", "enver-tool", "--help")
		}
		if got := launch(alias); got.ExitCode != 127 || !strings.Contains(got.Stderr, "absolute path") || got.Stdout != "" {
			t.Errorf("expected self refusal before launch (remote=%t), exit %d", remote, got.ExitCode)
		}
		if got := launch(file(other)); got.ExitCode != 0 || got.Stdout == "" {
			t.Errorf("expected other executable to run (remote=%t), exit %d", remote, got.ExitCode)
		}
	}
}

func TestShimLaunchDelayedExpansion(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("requires cmd.exe")
	}
	s := newSandbox(t)
	s.project = filepath.Join(s.project, "bang!")
	if err := os.Mkdir(s.project, 0o700); err != nil {
		t.Fatal(err)
	}
	s.writeGlobal("profiles:\n  p:\n    env: {A: ok}\n")
	if got := s.run("shim", "p", enverBin, "--as", "probe", "--dir", "."); got.ExitCode != 0 {
		t.Fatal("install failed")
	}
	if got := s.runProgram("cmd", "/d", "/v:on", "/c", "probe.cmd", "--help"); got.ExitCode != 0 || got.Stdout == "" {
		t.Fatalf("lost shim identity with delayed expansion: exit %d", got.ExitCode)
	}
}
