//go:build unix

package e2e

import (
	"path/filepath"
	"strings"
	"testing"
)

// statusScreen is the terminal capture with the line endings a pty turns
// newlines into folded back to plain newlines.
func statusScreen(screen string) string {
	return strings.ReplaceAll(screen, "\r\n", "\n")
}

// TestStatusInTerminal pins the short status a bare enver prints on a
// terminal: the version, the files it reads, the default, the key, and the
// pointer to the full help. No secret value reaches the screen.
func TestStatusInTerminal(t *testing.T) {
	s := newSandbox(t)
	s.setEnv("NO_COLOR", "1")
	s.setEnv("SHELL", "bash")
	s.writeGlobal(`default: glm
profiles:
  glm:
    env:
      A: "1"
      ~TOKEN: super-secret-value
  other:
    env:
      B: "2"
`)
	s.writeLocal("profiles:\n  glm:\n    env:\n      C: \"3\"\n")
	requireKeygen(t, s)

	screen, code := runInPTY(t, s, nil)
	if code != 0 {
		t.Fatalf("bare enver in a terminal exited %d; screen:\n%s", code, screen)
	}
	got := statusScreen(screen)
	for _, want := range []string{
		"enver " + binaryVersion(t, s) + "\n",
		"config   ~/.config/enver/config.yaml · 2 profiles\n",
		"local    ./.enver.yaml · 1 profile\n",
		"default  glm\n",
		"key      file, can encrypt\n",
		"enver --help for every command\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("status misses %q; screen:\n%s", want, got)
		}
	}
	if strings.Contains(screen, "super-secret-value") {
		t.Fatalf("status printed a secret value; screen:\n%s", screen)
	}
}

// TestStatusInTerminalFlagsUntrustedLocalAndUnpulledRemote pins what the
// status says about a local file that is not loaded and a record whose content
// was never pulled: each with the command that resolves it.
func TestStatusInTerminalFlagsUntrustedLocalAndUnpulledRemote(t *testing.T) {
	s := newSandbox(t)
	s.setEnv("NO_COLOR", "1")
	s.setEnv("SHELL", "bash")
	s.writeGlobal(`profiles:
  work:
    env:
      A: "1"
remotes:
  presets:
    url: github:team/presets
    ref: v1.2.0
`)
	s.writeLocalUntrusted("profiles:\n  work:\n    env:\n      B: \"2\"\n")

	screen, code := runInPTY(t, s, nil)
	if code != 0 {
		t.Fatalf("bare enver in a terminal exited %d; screen:\n%s", code, screen)
	}
	got := statusScreen(screen)
	for _, want := range []string{
		"local    ./.enver.yaml · not loaded: untrusted (never allowed)\n",
		"  hint: enver allow\n",
		"remote   presets · github:team/presets at ref v1.2.0 · never pulled\n",
		"  hint: enver pull presets\n",
		"default  none\n",
		"key      none — no encrypted values\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("status misses %q; screen:\n%s", want, got)
		}
	}
}

func TestStatusLegacyWarning(t *testing.T) {
	s := newSandbox(t)
	s.setEnv("NO_COLOR", "1")
	s.writeGlobal("remotes:\n  one: {url: https://example.com/one}\n  two: {url: https://example.com/two}\n")
	for _, name := range []string{"one", "two"} {
		s.writeFile(filepath.Join(s.remotesDir(), name+".yaml"), remoteBody)
		s.writeFile(filepath.Join(s.remotesDir(), name+".meta"), "url: https://example.com/"+name+"\n")
	}
	output, code := runInPTY(t, s, nil)
	if code != 0 {
		t.Fatal("bare status failed")
	}
	const advisory = "using legacy remote cache without a checksum"
	if strings.Count(output, advisory) != 1 {
		t.Fatal("legacy warning count")
	}
}
