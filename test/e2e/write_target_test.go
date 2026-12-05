package e2e

import (
	"path/filepath"
	"strings"
	"testing"
)

// writeTargetSandbox lays out the layers the write rule chooses between:
// "g" only in the user config, "l" only in ./.enver.yaml, "both" in each, and
// a remote "llm" declared in the user config with content for "llm/base".
func writeTargetSandbox(t *testing.T) *sandbox {
	t.Helper()
	s := newSandbox(t)
	s.writeGlobal("remotes:\n  llm:\n    url: https://example.com/llm.yaml\nprofiles:\n" +
		"  g:\n    env:\n      A: g\n  both:\n    env:\n      A: global\n")
	s.writeLocal("profiles:\n  l:\n    env:\n      A: l\n  both:\n    env:\n      A: local\n")
	s.writeFile(filepath.Join(s.home, ".config", "enver", "remotes", "llm.yaml"), "profiles:\n  base:\n    env:\n      R: r\n")
	s.writeFile(filepath.Join(s.home, ".config", "enver", "remotes", "llm.meta"), "url: https://example.com/llm.yaml\npulled-at: 2026-12-01T00:00:00Z\n")
	s.writeFile(filepath.Join(s.project, "in.env"), "N=1\n")
	return s
}

// TestWriteTargetRule pins where each mutator writes: the layer a profile
// lives in, the user config for a new profile or a patch copy of remote
// content, the pinned layer under --local/--global, and an error naming both
// files when both hold the profile and there is no terminal to ask.
func TestWriteTargetRule(t *testing.T) {
	const (
		global = "global"
		local  = "local"
	)
	cases := []struct {
		name    string
		args    []string
		where   string // the file that must change
		find    string // text the changed file must hold afterwards
		errText string // set when the command must refuse
	}{
		{"remove a global-only profile", []string{"remove", "-y", "g"}, global, "", ""},
		{"remove a local-only profile", []string{"remove", "-y", "l"}, local, "", ""},
		{"remove pinned to global", []string{"remove", "-y", "--global", "both"}, global, "", ""},
		{"remove pinned to local", []string{"remove", "-y", "--local", "both"}, local, "", ""},
		{"remove in both layers", []string{"remove", "-y", "both"}, "", "", `profile "both" exists in both`},
		{"rename a global-only profile", []string{"rename", "g", "g2"}, global, "g2:", ""},
		{"rename a local-only profile", []string{"rename", "l", "l2"}, local, "l2:", ""},
		{"rename in both layers", []string{"rename", "both", "x"}, "", "", "pass --local or --global"},
		{"duplicate copies into the source's file", []string{"duplicate", "l", "l-copy"}, local, "l-copy:", ""},
		{"duplicate a global profile", []string{"duplicate", "g", "g-copy"}, global, "g-copy:", ""},
		{"default to a local-only profile", []string{"default", "l"}, local, "default: l", ""},
		{"default to a global-only profile", []string{"default", "g"}, global, "default: g", ""},
		{"import into a new profile", []string{"import", "in.env", "fresh"}, global, "fresh:", ""},
		{"import into a local-only profile", []string{"import", "in.env", "l"}, local, "N:", ""},
		{"import pinned to local", []string{"import", "--local", "in.env", "fresh"}, local, "fresh:", ""},
		{"import patches remote content in the user config", []string{"import", "in.env", "llm/base"}, global, "llm/base:", ""},
		{"import into both layers", []string{"import", "in.env", "both"}, "", "", `profile "both" exists in both`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := writeTargetSandbox(t)
			beforeG, beforeL := s.readFile(s.configPath()), s.readLocal()
			r := s.run(c.args...)
			afterG, afterL := s.readFile(s.configPath()), s.readLocal()
			if c.errText != "" {
				if r.ExitCode == 0 || !strings.Contains(r.Stderr, c.errText) {
					t.Fatalf("exit %d, stderr %q; want a refusal carrying %q", r.ExitCode, r.Stderr, c.errText)
				}
				if afterG != beforeG || afterL != beforeL {
					t.Fatal("a refused write changed a file")
				}
				return
			}
			if r.ExitCode != 0 {
				t.Fatalf("exit %d, stderr %s", r.ExitCode, r.Stderr)
			}
			changed, untouched, other := afterG, afterL, beforeL
			if c.where == local {
				changed, untouched, other = afterL, afterG, beforeG
			}
			if untouched != other {
				t.Fatalf("the %s write leaked into the other layer:\n%s", c.where, untouched)
			}
			if changed == map[string]string{global: beforeG, local: beforeL}[c.where] {
				t.Fatalf("the %s file did not change", c.where)
			}
			if c.find != "" && !strings.Contains(changed, c.find) {
				t.Fatalf("the %s file lacks %q:\n%s", c.where, c.find, changed)
			}
		})
	}
}

// TestWriteMessagesNameTheFile pins that a successful write says which file
// it changed, with the home directory spelled ~.
func TestWriteMessagesNameTheFile(t *testing.T) {
	s := writeTargetSandbox(t)
	r := s.run("remove", "-y", "g")
	if r.ExitCode != 0 || !strings.Contains(r.Stdout, `✓ removed profile "g" from ~/.config/enver/config.yaml`) {
		t.Fatalf("exit %d, stdout %q, stderr %q", r.ExitCode, r.Stdout, r.Stderr)
	}
}
