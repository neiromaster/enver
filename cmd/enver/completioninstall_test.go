package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sandboxHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "cfg"))
	t.Setenv("LOCALAPPDATA", "")
	return home
}

func TestInstallCompletionBashAndFishAreIdempotent(t *testing.T) {
	home := sandboxHome(t)
	for shell, want := range map[string]string{
		"bash": filepath.Join(home, "data", "bash-completion", "completions", "enver"),
		"fish": filepath.Join(home, "cfg", "fish", "completions", "enver.fish"),
	} {
		var out bytes.Buffer
		if err := installCompletion(&out, rootCmd, shell, true); err != nil || strings.TrimSpace(out.String()) != want {
			t.Fatalf("%s --print-path = %q, %v; want %s", shell, out.String(), err, want)
		}
		if _, err := os.Stat(want); err == nil {
			t.Fatalf("%s --print-path wrote the file", shell)
		}
		for range 2 {
			out.Reset()
			if err := installCompletion(&out, rootCmd, shell, false); err != nil {
				t.Fatal(err)
			}
		}
		data, err := os.ReadFile(want)
		if err != nil || !strings.Contains(string(data), "enver") {
			t.Fatalf("%s script = %v, %v", shell, len(data), err)
		}
	}
}

func TestInstallCompletionZshPicksWritableFpath(t *testing.T) {
	home := sandboxHome(t)
	readOnly := filepath.Join(home, "ro")
	writable := filepath.Join(home, "site-functions")
	oldFpath, oldWritable := zshFpath, dirWritable
	t.Cleanup(func() { zshFpath, dirWritable = oldFpath, oldWritable })
	dirWritable = func(d string) bool { return d == writable }
	zshFpath = func() ([]string, error) { return []string{readOnly, writable}, nil }

	var out bytes.Buffer
	if err := installCompletion(&out, rootCmd, "zsh", true); err != nil || strings.TrimSpace(out.String()) != filepath.Join(writable, "_enver") {
		t.Fatalf("zsh path = %q, %v", out.String(), err)
	}

	zshFpath = func() ([]string, error) { return []string{readOnly}, nil }
	out.Reset()
	if err := installCompletion(&out, rootCmd, "zsh", false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".zfunc", "_enver")); err != nil {
		t.Fatalf("fallback ~/.zfunc not written: %v", err)
	}
	if !strings.Contains(out.String(), "fpath=(~/.zfunc $fpath)") {
		t.Fatalf("the fallback must explain the fpath line:\n%s", out.String())
	}
}

func TestInstallCompletionPowerShellWiresProfileOnce(t *testing.T) {
	home := sandboxHome(t)
	profile := filepath.Join(home, "Documents", "PowerShell", "Microsoft.PowerShell_profile.ps1")
	old := powerShellProfile
	t.Cleanup(func() { powerShellProfile = old })
	powerShellProfile = func() (string, error) { return profile, nil }
	if err := os.MkdirAll(filepath.Dir(profile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(profile, []byte("Set-Alias ll ls"), 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		var out bytes.Buffer
		if err := installCompletion(&out, rootCmd, "powershell", false); err != nil {
			t.Fatal(err)
		}
	}
	data, _ := os.ReadFile(profile)
	if strings.Count(string(data), completionMarker) != 1 || !strings.HasPrefix(string(data), "Set-Alias ll ls\n") {
		t.Fatalf("profile after two installs:\n%s", data)
	}
	script := filepath.Join(home, "data", "enver", "completions", "enver.ps1")
	if !strings.Contains(string(data), script) {
		t.Fatalf("the profile line must dot-source %s:\n%s", script, data)
	}

	// A profile install.ps1 already wired is left alone.
	if err := os.WriteFile(profile, []byte(installMarker+"\n. x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if added, err := wireProfile(profile, script); err != nil || added {
		t.Fatalf("wireProfile over an install.ps1 line = %v, %v", added, err)
	}
	// UTF-16 cannot take an appended UTF-8 line.
	if err := os.WriteFile(profile, []byte{0xff, 0xfe, 'x', 0}, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := wireProfile(profile, script); err == nil || !strings.Contains(err.Error(), "UTF-16") {
		t.Fatalf("a UTF-16 profile must be refused, got %v", err)
	}
}

func TestDetectShell(t *testing.T) {
	if _, err := detectShell(); err != nil && !strings.Contains(err.Error(), "--shell") {
		t.Fatal(err)
	}
	t.Setenv("SHELL", "/usr/bin/fish")
	if got, err := detectShell(); err != nil || (got != "fish" && got != "powershell") {
		t.Fatalf("detectShell = %q, %v", got, err)
	}
	t.Setenv("SHELL", "/bin/tcsh")
	if got, err := detectShell(); got != "powershell" && err == nil {
		t.Fatalf("tcsh must be refused, got %q", got)
	}
	if err := installCompletion(&bytes.Buffer{}, rootCmd, "tcsh", true); err == nil {
		t.Fatal("an unsupported --shell must be refused")
	}
}
