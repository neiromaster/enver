package e2e

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// doctorModePart is the mode fragment the doctor rows carry on systems where
// permission bits say something; Windows omits it.
func doctorModePart() string {
	if runtime.GOOS == "windows" {
		return ""
	}
	return " · mode 0600"
}

// TestDoctorHealthyConfig pins the report on a config with nothing to fix:
// version and install method, both files with their permissions and counts,
// the local override, the key, and the completions hint. Exit is 0.
func TestDoctorHealthyConfig(t *testing.T) {
	s := newSandbox(t)
	s.setEnv("SHELL", "bash")
	s.setEnv("XDG_DATA_HOME", filepath.Join(s.home, ".local", "share"))
	s.writeGlobal(`default: glm
profiles:
  glm:
    env:
      A: "1"
  other:
    env:
      B: "2"
`)
	s.writeLocal("profiles:\n  glm:\n    env:\n      C: \"3\"\n")
	requireKeygen(t, s)

	r := s.run("doctor")
	if r.ExitCode != 0 {
		t.Fatalf("doctor exited %d on a healthy config\nstdout:\n%s\nstderr:\n%s", r.ExitCode, r.Stdout, r.Stderr)
	}
	shell, compPath := "bash", "~/.local/share/bash-completion/completions/enver"
	if runtime.GOOS == "windows" {
		shell, compPath = "powershell", "~/.local/share/enver/completions/enver.ps1"
	}
	want := strings.Join([]string{
		"✓ version      " + binaryVersion(t, s) + " (direct install)",
		"✓ config       ~/.config/enver/config.yaml" + doctorModePart() + " · 2 profiles · valid",
		"✓ local        ./.enver.yaml" + doctorModePart() + " · 1 profile · trusted · overrides global: glm",
		"✓ key          file, can encrypt",
		"! completions  not installed for " + shell + " (" + compPath + ")",
		"  hint: enver completion install",
	}, "\n") + "\n"
	if r.Stdout != want {
		t.Fatalf("doctor output:\n%s\nwant:\n%s", r.Stdout, want)
	}
	if r.Stderr != "" {
		t.Fatalf("doctor stderr: %q", r.Stderr)
	}
}

// TestDoctorReportsMissingKeyForCiphertext pins the sick case of a config
// holding encrypted values and no key: the key row fails, the hint is keygen,
// the exit is 1 and the sealed value does not reach the output.
func TestDoctorReportsMissingKeyForCiphertext(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal("profiles:\n  work:\n    env:\n      ~TOKEN: super-secret-value\n")
	requireKeygen(t, s)
	if r := s.run("encrypt", "-g", "work"); r.ExitCode != 0 {
		t.Fatalf("encrypt: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if err := os.Remove(s.keyPath()); err != nil {
		t.Fatal(err)
	}
	r := s.run("doctor")
	if r.ExitCode != 1 {
		t.Fatalf("doctor exited %d, want 1\nstdout:\n%s\nstderr:\n%s", r.ExitCode, r.Stdout, r.Stderr)
	}
	const want = "✗ key          none — the config holds encrypted values\n  hint: enver keygen\n"
	if !strings.Contains(r.Stdout, want) {
		t.Fatalf("doctor output misses %q:\n%s", want, r.Stdout)
	}
	if strings.Contains(r.Stdout+r.Stderr, "super-secret-value") {
		t.Fatalf("doctor printed a secret value:\nstdout:\n%s\nstderr:\n%s", r.Stdout, r.Stderr)
	}
}

// TestDoctorReportsUntrustedLocalFile pins the sick case of a local file the
// user never allowed: it is reported as not loaded, with the command that
// allows it and exit 1.
func TestDoctorReportsUntrustedLocalFile(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal("profiles:\n  work:\n    env:\n      A: \"1\"\n")
	s.writeLocalUntrusted("profiles:\n  work:\n    env:\n      B: \"2\"\n")

	r := s.run("doctor")
	if r.ExitCode != 1 {
		t.Fatalf("doctor exited %d, want 1\nstdout:\n%s\nstderr:\n%s", r.ExitCode, r.Stdout, r.Stderr)
	}
	want := "✗ local        ./.enver.yaml" + doctorModePart() + " · untrusted (never allowed) · not loaded\n  hint: enver allow\n"
	if !strings.Contains(r.Stdout, want) {
		t.Fatalf("doctor output misses %q:\n%s", want, r.Stdout)
	}
}

// TestDoctorReportsUnpinnedRemote pins the sick case of a pulled record whose
// source floats: the row names the record unpinned, the hint pins it, and the
// exit stays 0 because nothing is broken.
func TestDoctorReportsUnpinnedRemote(t *testing.T) {
	s := newSandbox(t)
	s.writeFile(filepath.Join(s.remotesDir(), "presets.yaml"), remoteBody)
	s.writeFile(filepath.Join(s.remotesDir(), "presets.meta"), "url: https://example.com/presets.yaml\npulled-at: 2026-11-15T10:00:00Z\n")
	s.writeGlobal("remotes:\n  presets:\n    url: https://example.com/presets.yaml\n")

	r := s.run("doctor")
	if r.ExitCode != 0 {
		t.Fatalf("doctor exited %d, want 0\nstdout:\n%s\nstderr:\n%s", r.ExitCode, r.Stdout, r.Stderr)
	}
	const want = "! remotes      presets · https://example.com/presets.yaml · unpinned · current\n  hint: enver remote pin presets\n"
	if !strings.Contains(r.Stdout, want) {
		t.Fatalf("doctor output misses %q:\n%s", want, r.Stdout)
	}
}

// TestDoctorReportsNeverPulledRemote pins the sick case of a declared record
// with no content on disk: the row says never pulled, the hint is the pull
// that fetches it, and the exit is 1.
func TestDoctorReportsNeverPulledRemote(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal("remotes:\n  presets:\n    url: github:team/presets\n    ref: v1.2.0\n")

	r := s.run("doctor")
	if r.ExitCode != 1 {
		t.Fatalf("doctor exited %d, want 1\nstdout:\n%s\nstderr:\n%s", r.ExitCode, r.Stdout, r.Stderr)
	}
	const want = "✗ remotes      presets · github:team/presets at ref v1.2.0 · never pulled\n  hint: enver pull presets\n"
	if !strings.Contains(r.Stdout, want) {
		t.Fatalf("doctor output misses %q:\n%s", want, r.Stdout)
	}
}

// TestDoctorReportsStaleRemote pins the sick case of stored content the
// sidecar says came from another source: the row names the source it came
// from and the hint is the pull that fetches it again.
func TestDoctorReportsStaleRemote(t *testing.T) {
	s := newSandbox(t)
	s.writeFile(filepath.Join(s.remotesDir(), "presets.yaml"), remoteBody)
	s.writeFile(filepath.Join(s.remotesDir(), "presets.meta"), "url: https://example.com/old.yaml\npulled-at: 2026-11-15T10:00:00Z\n")
	s.writeGlobal("remotes:\n  presets:\n    url: https://example.com/new.yaml\n")

	r := s.run("doctor")
	if r.ExitCode != 1 {
		t.Fatalf("doctor exited %d, want 1\nstdout:\n%s\nstderr:\n%s", r.ExitCode, r.Stdout, r.Stderr)
	}
	const want = "✗ remotes      presets · https://example.com/new.yaml · unpinned · stale (stored content came from https://example.com/old.yaml)\n  hint: enver pull presets\n"
	if !strings.Contains(r.Stdout, want) {
		t.Fatalf("doctor output misses %q:\n%s", want, r.Stdout)
	}
}

// TestDoctorConfigValidityPin pins that a config error is reported on the
// config row with the command that details it, exit 1.
func TestDoctorReportsInvalidConfig(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal("profiles:\n  work:\n    extends: nope\n    env:\n      A: \"1\"\n")

	r := s.run("doctor")
	if r.ExitCode != 1 {
		t.Fatalf("doctor exited %d, want 1\nstdout:\n%s\nstderr:\n%s", r.ExitCode, r.Stdout, r.Stderr)
	}
	want := "✗ config       ~/.config/enver/config.yaml" + doctorModePart() + " · 1 profile · 1 error\n  hint: enver validate\n"
	if !strings.Contains(r.Stdout, want) {
		t.Fatalf("doctor output misses %q:\n%s", want, r.Stdout)
	}
}

func TestDoctorUnknownRef(t *testing.T) {
	s := newSandbox(t)
	gh := startFakeGitHub(t, s)
	s.writeGlobal("remotes:\n  root: {url: https://example.com/root}\n")
	s.seedCache(s.remotesDir(), "root", "https://example.com/root", "remotes:\n  child: {url: github:team/presets, ref: stable}\n")
	s.seedCache(s.remotesDir(), "root/child", "https://raw.githubusercontent.com/team/presets/stable/enver.yaml", remoteBody)
	path := filepath.Join(s.remotesDir(), "root/child.meta")
	s.writeFile(path, s.readFile(path)+"ref: stable\n")
	r := s.run("doctor")
	if gh.count() != 0 {
		t.Fatal("doctor contacted GitHub")
	}
	if r.ExitCode != 0 {
		t.Fatal("unknown type should be advisory")
	}
	_, after, ok := strings.Cut(r.Stdout, "root/child")
	line, rest, _ := strings.Cut(after, "\n")
	if !ok || strings.Contains(line, "current") || !strings.Contains(line, "unknown ref type") || !strings.HasPrefix(rest, "  hint: enver remote update root\n") {
		t.Fatal("missing unknown ref explanation or root update hint")
	}
}
