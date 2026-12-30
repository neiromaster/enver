package main

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestShimTargetPath(t *testing.T) {
	cases := []struct {
		name    string
		dir     string
		as      string
		windows bool
		want    string
	}{
		{"unix bare name", "/bin", "psh", false, filepath.Join("/bin", "psh")},
		{"unix name with .cmd keeps it", "/bin", "psh.cmd", false, filepath.Join("/bin", "psh.cmd")},
		{"windows adds .cmd", "/bin", "psh", true, filepath.Join("/bin", "psh.cmd")},
		{"windows keeps .cmd", "/bin", "psh.cmd", true, filepath.Join("/bin", "psh.cmd")},
		{"windows keeps .CMD", "/bin", "psh.CMD", true, filepath.Join("/bin", "psh.CMD")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := shimTargetPath(c.dir, c.as, c.windows); got != c.want {
				t.Errorf("shimTargetPath(%q, %q, %v) = %q, want %q", c.dir, c.as, c.windows, got, c.want)
			}
		})
	}
}

func TestCheckShimName(t *testing.T) {
	for _, ok := range []string{"claude-glm", "psh", "psh.cmd", "a.b"} {
		if err := checkShimName(ok); err != nil {
			t.Errorf("checkShimName(%q) = %v, want nil", ok, err)
		}
	}
	for _, bad := range []string{".", "..", "a/b", `a\b`, "/abs", `C:\x`} {
		if err := checkShimName(bad); err == nil {
			t.Errorf("checkShimName(%q) = nil, want a refusal", bad)
		}
	}
	if err := checkShimName(""); err == nil || err.Error() != "--as <name> is required" {
		t.Errorf("checkShimName(\"\") = %v, want --as <name> is required", err)
	}
}

func TestDirOnPath(t *testing.T) {
	other := filepath.Join(t.TempDir(), "other")
	on := filepath.Join(t.TempDir(), "bin")
	t.Setenv("PATH", strings.Join([]string{other, on + string(filepath.Separator), ""}, string(os.PathListSeparator)))
	if !dirOnPath(on) {
		t.Errorf("dirOnPath(%q) = false, want true (trailing separator on PATH)", on)
	}
	if dirOnPath(filepath.Join(on, "sub")) {
		t.Errorf("dirOnPath under a PATH entry = true, want false")
	}
	if dirOnPath(filepath.Join(t.TempDir(), "nowhere")) {
		t.Errorf("dirOnPath of a directory not on PATH = true, want false")
	}
	if runtime.GOOS == "windows" && !dirOnPath(strings.ToUpper(on)) {
		t.Errorf("dirOnPath of an upper-case spelling on Windows = false, want true")
	}
}

func TestShimRefusesSelfLookup(t *testing.T) {
	windows := runtime.GOOS == "windows"
	real := t.TempDir()
	tool := shimTargetPath(real, "probe", windows)
	if err := os.WriteFile(tool, []byte("fixture"), 0o755); err != nil { //nolint:gosec // executable lookup fixture
		t.Fatal(err)
	}
	t.Setenv("PATHEXT", ".EXE;.CMD")
	cases := []struct {
		name                    string
		first, absolute, refuse bool
	}{
		{"shim first", true, false, true},
		{"real first", false, false, false},
		{"absolute real", true, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			en := newCLI()
			en.shimDir = t.TempDir()
			en.shimAs = "probe"
			dirs := []string{real, en.shimDir}
			if tc.first {
				dirs[0], dirs[1] = dirs[1], dirs[0]
			}
			t.Setenv("PATH", strings.Join(dirs, string(os.PathListSeparator)))
			name := "probe"
			if windows {
				name = "PROBE"
			}
			if tc.absolute {
				name = tool
			}
			err := en.runShim(en.shimCmd, io.Discard, "p", name)
			target := shimTargetPath(en.shimDir, en.shimAs, windows)
			fi, statErr := os.Lstat(target)
			if tc.refuse {
				if err == nil || !strings.Contains(err.Error(), "absolute path") || !os.IsNotExist(statErr) {
					t.Fatal("accepted self lookup or missing absolute path hint")
				}
				return
			}
			if err != nil || statErr != nil || (!windows && fi.Mode().Perm() != 0o755) {
				t.Fatalf("expected executable shim: %v, %v", err, statErr)
			}
		})
	}
	if windows {
		t.Run("PATHEXT order in the same directory", func(t *testing.T) {
			en := newCLI()
			en.shimAs = "probe"
			en.shimDir = t.TempDir()
			t.Setenv("PATH", en.shimDir)
			if err := os.WriteFile(filepath.Join(en.shimDir, "probe.exe"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATHEXT", ".cmd;.exe")
			if err := en.runShim(en.shimCmd, io.Discard, "p", "PROBE"); err == nil || !strings.Contains(err.Error(), "absolute path") {
				t.Fatal("ignored higher-priority .cmd")
			}
			t.Setenv("PATHEXT", ".exe;.cmd")
			if err := en.runShim(en.shimCmd, io.Discard, "p", "PROBE"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestShimRefusesAliasedTarget(t *testing.T) {
	root := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(root, alias); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlink unavailable: %v", err)
		}
		t.Fatal(err)
	}
	en := newCLI()
	en.shimAs = "probe"
	en.shimDir = filepath.Join(root, "future")
	t.Setenv("PATH", filepath.Join(alias, "future"))
	t.Setenv("PATHEXT", ".CMD")
	if err := en.runShim(en.shimCmd, io.Discard, "p", "probe"); err == nil || !strings.Contains(err.Error(), "absolute path") {
		t.Fatal("accepted alias to future target")
	}
}

func TestShimRefusesEmbeddedExecutable(t *testing.T) {
	for _, alias := range []bool{false, true} {
		en := newCLI()
		en.shimDir, en.shimAs, en.shimForce = t.TempDir(), "enver", true
		target := shimTargetPath(en.shimDir, en.shimAs, runtime.GOOS == "windows")
		if err := os.WriteFile(target, []byte("fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
		exe := target
		if alias {
			exe = filepath.Join(t.TempDir(), "alias")
			if err := os.Link(target, exe); err != nil {
				t.Fatal(err)
			}
		}
		en.execPath = func() (string, error) { return exe, nil }
		err := en.runShim(en.shimCmd, io.Discard, "p", "other-command")
		got, readErr := os.ReadFile(target)
		if err == nil || readErr != nil || string(got) != "fixture" {
			t.Errorf("replaced embedded executable (alias=%t)", alias)
		}
	}
}

func TestShimRefusesCaseAlias(t *testing.T) {
	for _, existing := range []bool{false, true} {
		en := newCLI()
		en.shimDir, en.shimAs, en.shimForce = t.TempDir(), "probe", true
		t.Setenv("PATH", en.shimDir)
		t.Setenv("PATHEXT", ".CMD")
		tool := shimTargetPath(en.shimDir, "PROBE", runtime.GOOS == "windows")
		target := shimTargetPath(en.shimDir, "probe", runtime.GOOS == "windows")
		if err := os.WriteFile(tool, []byte("fixture"), 0o755); err != nil { //nolint:gosec // executable lookup fixture
			t.Fatal(err)
		}
		_, statErr := os.Stat(target)
		if statErr != nil && !os.IsNotExist(statErr) {
			t.Fatal(statErr)
		}
		if !existing {
			if err := os.Remove(tool); err != nil {
				t.Fatal(err)
			}
		}
		err := en.runShim(en.shimCmd, io.Discard, "p", "PROBE")
		refused := err != nil && strings.Contains(err.Error(), "absolute path")
		if statErr == nil && !refused || statErr != nil && err != nil {
			t.Errorf("wrong case handling (existing=%t): %v", existing, err)
		}
		got, readErr := os.ReadFile(tool)
		if existing && (readErr != nil || string(got) != "fixture") || !existing && !os.IsNotExist(readErr) {
			t.Error("command changed")
		}
	}
}

func TestShimRefusesPhysicalParent(t *testing.T) {
	if runtime.GOOS == "windows" {
		return
	}
	a, b := t.TempDir(), t.TempDir()
	sub := filepath.Join(b, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(a, "link")
	if err := os.Symlink(sub, link); err != nil {
		t.Fatal(err)
	}
	en := newCLI()
	en.shimAs = "probe"
	command := link + "/../probe"
	en.shimDir = b
	if err := en.runShim(en.shimCmd, io.Discard, "p", command); err == nil || !strings.Contains(err.Error(), "absolute path") {
		t.Error("accepted physical parent")
	}
	en.shimDir = a
	if err := en.runShim(en.shimCmd, io.Discard, "p", command); err != nil {
		t.Error(err)
	}
}

func TestShimRefusesFutureDirectoryAlias(t *testing.T) {
	if runtime.GOOS == "windows" {
		return
	}
	en := newCLI()
	en.shimDir, en.shimAs = filepath.Join(t.TempDir(), "future"), "probe"
	alias, real := filepath.Join(t.TempDir(), "alias"), t.TempDir()
	if err := os.Symlink(en.shimDir, alias); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "probe"), nil, 0o755); err != nil { //nolint:gosec // executable lookup fixture
		t.Fatal(err)
	}
	t.Setenv("PATH", alias+":"+real)
	if err := en.runShim(en.shimCmd, io.Discard, "p", "probe"); err == nil || !strings.Contains(err.Error(), "absolute path") {
		t.Fatal("accepted future PATH alias")
	}
}
