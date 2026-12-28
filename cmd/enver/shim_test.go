package main

import (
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
