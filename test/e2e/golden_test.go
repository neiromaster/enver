package e2e

// Golden tests pin the exact output — stdout, stderr and exit code — of the
// commands people read and scripts parse. A change that alters any of it shows
// up as a diff against test/e2e/testdata/golden/<name>.txt.
//
// After an intended output change, rewrite the files and review the diff:
//
//	go test ./test/e2e -run Golden -update
//
// Styling is off (NO_COLOR=1) and sandbox paths are replaced with $CONFIG and
// $CWD, so the files are identical on every OS.

import (
	"flag"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

var updateGolden = flag.Bool("update", false, "rewrite golden files in test/e2e/testdata/golden")

const goldenGlobal = `default: base
profiles:
  base:
    description: Base settings
    env:
      API_URL: https://api.example.com
      ~TOKEN: plain-secret-1
      DEBUG: "1"
  extra:
    env:
      EXTRA: "yes"
`

const goldenLocal = `profiles:
  base:
    env:
      LOCAL_ONLY: here # a comment
  prod:
    extends: [base]
    unset: [DEBUG]
    env:
      API_URL: https://prod.example.com
`

// goldenSandbox is the shared fixture: a global and a local layer, a default,
// an extends chain with an unset, a marked plaintext secret, and a few extra
// files the error scenarios point at.
func goldenSandbox(t *testing.T) *sandbox {
	t.Helper()
	s := newSandbox(t)
	s.setEnv("NO_COLOR", "1")
	s.writeGlobal(goldenGlobal)
	s.writeLocal(goldenLocal)
	s.writeFile(filepath.Join(s.project, "bad.yaml"), "profiles:\n  p:\n    env:\n      1BAD: x\n")
	s.writeFile(filepath.Join(s.project, "cycle.yaml"), "profiles:\n  a:\n    extends: [b]\n  b:\n    extends: [a]\n")
	return s
}

func TestGolden(t *testing.T) {
	cases := []struct {
		name string
		args []string
		// setup runs against the fixture before the command, for scenarios
		// that need more state than the shared files.
		setup func(t *testing.T, s *sandbox)
	}{
		{name: "show-default", args: []string{"show"}},
		{name: "show-chain-unset", args: []string{"show", "prod"}},
		{name: "show-composition", args: []string{"show", "prod", "extra"}},
		{name: "show-json", args: []string{"show", "--format", "json", "prod"}},
		{name: "show-json-no-mask", args: []string{"show", "--format", "json", "--no-mask", "prod"}},
		{name: "show-only", args: []string{"show", "--only", "API_URL", "--only", "DEBUG", "prod"}},
		{name: "show-only-marked", args: []string{"show", "-k", "TOKEN", "prod"}},
		{name: "show-keys-only", args: []string{"show", "--keys-only", "prod"}},
		{name: "list", args: []string{"list"}},
		{name: "list-json", args: []string{"list", "--format", "json"}},
		{name: "validate-warning", args: []string{"validate"}},
		{name: "validate-error", args: []string{"validate", "bad.yaml"}},
		{name: "export-bash", args: []string{"export", "prod"}},
		{name: "export-fish", args: []string{"export", "--format", "fish", "prod"}},
		{name: "export-powershell", args: []string{"export", "--format", "powershell", "prod"}},
		{name: "dotenv", args: []string{"dotenv", "prod"}},

		{name: "err-profile-not-found", args: []string{"show", "nope"}},
		{name: "err-profile-typo", args: []string{"show", "prdo"}},
		{name: "err-x-without-command", args: []string{"x", "prod"}},
		{name: "err-unknown-flag", args: []string{"--bogus"}},
		{name: "err-unknown-command", args: []string{"bogus"}},
		{name: "err-export-format", args: []string{"export", "--format", "zsh", "prod"}},
		{name: "err-show-format", args: []string{"show", "--format", "xml", "prod"}},
		{name: "err-only-unknown-key", args: []string{"show", "--only", "NOPE", "prod"}},
		{name: "err-keys-only-json", args: []string{"show", "--keys-only", "--format", "json", "prod"}},
		{name: "err-rename-extended", args: []string{"rename", "--local", "base", "renamed"}},
		{name: "err-profile-in-both-layers", args: []string{"rename", "base", "renamed"}},
		{name: "err-extends-cycle", args: []string{"--file", "cycle.yaml", "show", "a"}},
		{name: "err-file-without-profiles", args: []string{"--file", "missing.yaml", "show", "p"}},
		{
			name: "err-no-key",
			args: []string{"x", "base", "--", "true"},
			setup: func(t *testing.T, s *sandbox) {
				requireKeygen(t, s)
				if r := s.run("encrypt", "-g", "base"); r.ExitCode != 0 {
					t.Fatalf("encrypt: %s", r.Stderr)
				}
				if err := os.Remove(s.keyPath()); err != nil {
					t.Fatal(err)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := goldenSandbox(t)
			if tc.setup != nil {
				tc.setup(t, s)
			}
			r := s.run(tc.args...)
			got := goldenRecord(s, tc.args, r)
			path := filepath.Join("testdata", "golden", tc.name+".txt")
			if *updateGolden {
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v (run with -update to create it)", err)
			}
			if got != strings.ReplaceAll(string(want), "\r\n", "\n") {
				t.Fatalf("output differs from %s (run with -update after an intended change)\n--- got\n%s\n--- want\n%s", path, got, want)
			}
		})
	}
}

// goldenRecord renders one run as the golden file text, with sandbox paths
// normalized.
func goldenRecord(s *sandbox, args []string, r result) string {
	var b strings.Builder
	b.WriteString("$ enver " + strings.Join(args, " ") + "\n")
	b.WriteString("--- stdout\n" + r.Stdout)
	b.WriteString("--- stderr\n" + r.Stderr)
	b.WriteString("--- exit " + strconv.Itoa(r.ExitCode) + "\n")
	return normalizeGoldenPaths(s, b.String())
}

func normalizeGoldenPaths(s *sandbox, out string) string {
	replace := func(dir, token string) {
		// The symlink-resolved form first: it contains the raw one on macOS
		// (/private/var/… vs /var/…), and replacing the raw one first would
		// leave the /private prefix behind.
		forms := []string{dir}
		if real, err := filepath.EvalSymlinks(dir); err == nil && real != dir {
			forms = []string{real, dir}
		}
		for _, f := range forms {
			out = strings.ReplaceAll(out, f, token)
			out = strings.ReplaceAll(out, filepath.ToSlash(f), token)
		}
	}
	// The config dir lives under home, so it goes first.
	replace(filepath.Join(s.home, ".config", "enver"), "$CONFIG")
	replace(s.project, "$CWD")
	// A Windows path keeps backslashes after the placeholder.
	out = strings.ReplaceAll(out, `$CWD\`, "$CWD/")
	out = strings.ReplaceAll(out, `$CONFIG\`, "$CONFIG/")
	return out
}
