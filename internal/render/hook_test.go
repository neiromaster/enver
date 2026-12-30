package render

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func hookUseScript(t *testing.T, format, label string, env map[string]string, unset []string, prev HookState) string {
	t.Helper()
	var b bytes.Buffer
	if err := HookUse(&b, format, label, env, unset, prev); err != nil {
		t.Fatalf("HookUse(%s): %v", format, err)
	}
	return b.String()
}

func TestHookUseBashClearsExportAfterStateAssignments(t *testing.T) {
	out := hookUseScript(t, "bash", "p", map[string]string{"A": "new"}, nil, HookState{})
	clear := strings.LastIndex(out, "export -n ENVER_PROFILE ENVER_EXPORTED ENVER_SAVED")
	for _, key := range []string{"ENVER_PROFILE", "ENVER_EXPORTED", "ENVER_SAVED"} {
		if assign := strings.LastIndex(out, key+"="); assign < 0 || clear <= assign {
			t.Errorf("missing export removal after assigning %s", key)
		}
	}
}

func hookOffScript(t *testing.T, format string, prev HookState) string {
	t.Helper()
	var b bytes.Buffer
	if err := HookOff(&b, format, prev); err != nil {
		t.Fatalf("HookOff(%s): %v", format, err)
	}
	return b.String()
}

func TestHookStateParsing(t *testing.T) {
	if got := ParseHookExported("B A"); !slices.Equal(got, []string{"B", "A"}) {
		t.Errorf("ParseHookExported = %q, want [B A]", got)
	}
	if got := ParseHookExported(""); len(got) != 0 {
		t.Errorf("ParseHookExported(\"\") = %q, want empty", got)
	}
	saved := ParseHookSaved("B\x1ffirst value\x1eA\x1f\x1eBROKEN\x1e")
	for k, want := range map[string]string{"B": "first value", "A": ""} {
		if got, ok := saved[k]; !ok || got != want {
			t.Errorf("ParseHookSaved[%q] = %q (present %v), want %q", k, got, ok, want)
		}
	}
	if _, ok := saved["BROKEN"]; ok {
		t.Errorf("ParseHookSaved kept an entry without a separator: %q", saved)
	}
}

// TestHookUseScenarioNamesFencedKey pins that a fenced key is removed by the
// use scenario and still listed in ENVER_EXPORTED, so the next use or off
// knows the last profile cleared it.
func TestHookUseScenarioNamesFencedKey(t *testing.T) {
	for _, tc := range []struct {
		format   string
		unsetCmd string
	}{
		{"bash", "unset FENCED"},
		{"fish", "set -eg FENCED"},
		{"powershell", "Remove-Item -LiteralPath Env:FENCED -ErrorAction SilentlyContinue"},
	} {
		t.Run(tc.format, func(t *testing.T) {
			out := hookUseScript(t, tc.format, "p", map[string]string{"A": "1"}, []string{"FENCED"}, HookState{})
			if !strings.Contains(out, tc.unsetCmd) {
				t.Errorf("use scenario does not fence the key:\n%s", out)
			}
			if !strings.Contains(exportedLine(out), "FENCED") || !strings.Contains(exportedLine(out), "A") {
				t.Errorf("ENVER_EXPORTED lacks the set or fenced key:\n%s", out)
			}
			if !strings.Contains(out, "ENVER_PROFILE") || !strings.Contains(out, "p") {
				t.Errorf("use scenario does not record the label:\n%s", out)
			}
		})
	}
}

// exportedLine is the line of the scenario that assigns ENVER_EXPORTED.
func exportedLine(script string) string {
	for _, line := range strings.Split(script, "\n") {
		if strings.Contains(line, "ENVER_EXPORTED") && (strings.HasPrefix(line, "ENVER_EXPORTED=") ||
			strings.HasPrefix(line, "set -g ENVER_EXPORTED") || strings.HasPrefix(line, "$global:ENVER_EXPORTED")) {
			return line
		}
	}
	return ""
}

// TestHookUseScenarioClearsPreviousExportedFirst pins that a use scenario
// opens by clearing every key the previous use left behind, before it sets
// anything of its own.
func TestHookUseScenarioClearsPreviousExportedFirst(t *testing.T) {
	prev := HookState{Exported: []string{"B", "A"}}
	for _, tc := range []struct{ format, first string }{
		{"bash", "unset A B"},
		{"fish", "set -eg A B; or true"},
		{"powershell", "Remove-Item -LiteralPath Env:A, Env:B -ErrorAction SilentlyContinue"},
	} {
		t.Run(tc.format, func(t *testing.T) {
			out := hookUseScript(t, tc.format, "p", map[string]string{"A": "1"}, nil, prev)
			first, _, _ := strings.Cut(out, "\n")
			if first != tc.first {
				t.Errorf("first line = %q, want %q\n%s", first, tc.first, out)
			}
		})
	}
}

// TestHookUseScenarioCapturesOnlyUnrecordedKeys pins the second step: keys
// already saved keep the value from the first use, and only new keys read
// the shell's current value.
func TestHookUseScenarioCapturesOnlyUnrecordedKeys(t *testing.T) {
	prev := HookState{Saved: map[string]string{"OLD": "mine"}}
	out := hookUseScript(t, "bash", "p", map[string]string{"OLD": "new", "FRESH": "v"}, nil, prev)
	if strings.Contains(out, `"${OLD-}"`) {
		t.Errorf("already saved key is captured again:\n%s", out)
	}
	if !strings.Contains(out, `"${FRESH-}"`) {
		t.Errorf("new key is not captured from the shell:\n%s", out)
	}
	if !strings.Contains(out, `'OLD'`+"") && !strings.Contains(out, "OLD\x1fmine\x1e") {
		t.Errorf("previous saved value is not kept in the literal:\n%s", out)
	}
}

// TestHookOffScenarioRestoresSaved pins the off scenario: the keys of the
// previous use are cleared, the saved shell values are put back (an empty
// saved value means the key was absent and stays removed), and the three
// state variables are dropped.
func TestHookOffScenarioRestoresSaved(t *testing.T) {
	prev := HookState{
		Exported: []string{"A", "B"},
		Saved:    map[string]string{"A": "orig", "B": ""},
	}
	for _, tc := range []struct {
		format                            string
		clear, restore, clearB, dropState string
	}{
		{
			"bash",
			"unset A B",
			"export A='orig'",
			"unset B",
			"unset ENVER_PROFILE ENVER_EXPORTED ENVER_SAVED",
		},
		{
			"fish",
			"set -eg A B; or true",
			"set -gx A 'orig'",
			"set -eg B",
			"set -eg ENVER_PROFILE ENVER_EXPORTED ENVER_SAVED; or true",
		},
		{
			"powershell",
			"Remove-Item -LiteralPath Env:A, Env:B -ErrorAction SilentlyContinue",
			"$env:A = 'orig'",
			"Remove-Item -LiteralPath Env:B -ErrorAction SilentlyContinue",
			"Remove-Variable -Name ENVER_PROFILE, ENVER_EXPORTED, ENVER_SAVED -Scope Global -ErrorAction SilentlyContinue",
		},
	} {
		t.Run(tc.format, func(t *testing.T) {
			out := hookOffScript(t, tc.format, prev)
			lines := nonEmptyLines(out)
			if len(lines) < 4 {
				t.Fatalf("off scenario has too few lines:\n%s", out)
			}
			if lines[0] != tc.clear {
				t.Errorf("first line = %q, want %q\n%s", lines[0], tc.clear, out)
			}
			if !strings.Contains(out, tc.restore) {
				t.Errorf("off scenario does not restore A:\n%s", out)
			}
			if !strings.Contains(out, tc.clearB) {
				t.Errorf("off scenario does not leave B unset:\n%s", out)
			}
			if lines[len(lines)-1] != tc.dropState {
				t.Errorf("last line = %q, want %q\n%s", lines[len(lines)-1], tc.dropState, out)
			}
		})
	}
}

func TestHookOffWithoutStateOnlyDropsState(t *testing.T) {
	for _, tc := range []struct{ format, want string }{
		{"bash", "unset ENVER_PROFILE ENVER_EXPORTED ENVER_SAVED\n"},
		{"fish", "set -eg ENVER_PROFILE ENVER_EXPORTED ENVER_SAVED; or true\n"},
		{"powershell", "Remove-Variable -Name ENVER_PROFILE, ENVER_EXPORTED, ENVER_SAVED -Scope Global -ErrorAction SilentlyContinue\n"},
	} {
		t.Run(tc.format, func(t *testing.T) {
			if got := hookOffScript(t, tc.format, HookState{}); got != tc.want {
				t.Errorf("off scenario = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestHookScenariosSkipInvalidKeys pins that a corrupted state variable
// cannot smuggle a name into the scenario: a key that is not an identifier
// is left out of commands and literals alike.
func TestHookScenariosSkipInvalidKeys(t *testing.T) {
	prev := HookState{
		Exported: []string{"GOOD", "BAD;touch pwned"},
		Saved:    map[string]string{"GOOD": "orig", "BAD KEY": "value"},
	}
	for _, format := range []string{"bash", "fish", "powershell"} {
		t.Run(format, func(t *testing.T) {
			use := hookUseScript(t, format, "p", map[string]string{"A": "1"}, nil, prev)
			off := hookOffScript(t, format, prev)
			for name, out := range map[string]string{"use": use, "off": off} {
				if strings.Contains(out, "BAD") {
					t.Errorf("%s scenario carries the corrupt key:\n%s", name, out)
				}
				if !strings.Contains(out, "GOOD") {
					t.Errorf("%s scenario dropped the valid key:\n%s", name, out)
				}
			}
		})
	}
}

// TestHookScriptPerShell pins the hook text for every shell: deterministic,
// one function named enver, exactly one absolute path (the binary), and the
// state variables stored without export.
func TestHookScriptPerShell(t *testing.T) {
	exe := "/opt/nowhere/enver"
	for _, shell := range HookShells {
		t.Run(shell, func(t *testing.T) {
			first, err := HookScript(exe, shell)
			if err != nil {
				t.Fatalf("HookScript(%s): %v", shell, err)
			}
			second, err := HookScript(exe, shell)
			if err != nil {
				t.Fatalf("HookScript(%s) again: %v", shell, err)
			}
			if first != second {
				t.Errorf("HookScript(%s) is not deterministic", shell)
			}
			var buf bytes.Buffer
			if err := Hook(&buf, exe, shell); err != nil {
				t.Fatalf("Hook(%s): %v", shell, err)
			}
			if buf.String() != first {
				t.Errorf("Hook differs from HookScript")
			}
			if strings.Count(first, exe) != 1 {
				t.Errorf("the binary path appears %d times, want 1:\n%s", strings.Count(first, exe), first)
			}
			rest := strings.Replace(first, exe, "", 1)
			if strings.Contains(rest, "/") {
				t.Errorf("hook carries another absolute path:\n%s", first)
			}
			switch shell {
			case "bash", "zsh":
				if strings.Count(first, "() {") != 1 || !strings.Contains(first, "enver()") {
					t.Errorf("hook defines more than the enver function:\n%s", first)
				}
				if strings.Contains(first, "export ENVER_") {
					t.Errorf("state variable is exported:\n%s", first)
				}
				if strings.Contains(first, "\nuse()") || strings.Contains(first, "\noff()") || strings.Contains(first, "\ncurrent()") {
					t.Errorf("hook defines a short command function:\n%s", first)
				}
			case "fish":
				if strings.Count(first, "\nfunction ") != 1 || !strings.Contains(first, "function enver") {
					t.Errorf("hook defines more than the enver function:\n%s", first)
				}
				if strings.Contains(first, "set -gx ENVER_") || strings.Contains(first, "set -x ENVER_") {
					t.Errorf("state variable is exported:\n%s", first)
				}
			case "powershell":
				if strings.Count(first, "function ") != 1 || !strings.Contains(first, "function enver") {
					t.Errorf("hook defines more than the enver function:\n%s", first)
				}
				if strings.Contains(first, "$env:ENVER_PROFILE") {
					t.Errorf("the active profile is exported:\n%s", first)
				}
				for _, name := range []string{"$global:ENVER_PROFILE", "$global:ENVER_EXPORTED", "$global:ENVER_SAVED"} {
					if !strings.Contains(first, name) {
						t.Errorf("hook does not read or write %s:\n%s", name, first)
					}
				}
			}
		})
	}
	if _, err := HookScript(exe, "csh"); err == nil {
		t.Errorf("HookScript accepted an unsupported shell")
	}
}

// TestHookUseRoundTripsSpecialValue evaluates a use scenario in a real shell
// when the shell for its format is installed: a value carrying quotes, a
// dollar sign and a newline must come back exactly.
func TestHookUseRoundTripsSpecialValue(t *testing.T) {
	value := "it's \"quoted\" $HOME `tick`\nline2\\end"
	for _, tc := range []struct{ format, shell string }{
		{"bash", "bash"},
		{"fish", "fish"},
		{"powershell", "pwsh"},
	} {
		t.Run(tc.format, func(t *testing.T) {
			sh, err := exec.LookPath(tc.shell)
			if err != nil {
				t.Skipf("%s not found", tc.shell)
			}
			out := hookUseScript(t, tc.format, "p", map[string]string{"V": value}, nil, HookState{})
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "scenario"), []byte(out), 0o600); err != nil {
				t.Fatal(err)
			}
			var cmd *exec.Cmd
			switch tc.shell {
			case "bash":
				cmd = exec.Command(sh, "--norc", "--noprofile", "-c", `source ./scenario; printf '%s' "$V"`)
			case "fish":
				cmd = exec.Command(sh, "--no-config", "-c", `source ./scenario; printf '%s' "$V"`)
			case "pwsh":
				driver := "Invoke-Expression (Get-Content -Raw ./scenario)\n[Console]::Out.Write($env:V)\n"
				if err := os.WriteFile(filepath.Join(dir, "driver.ps1"), []byte(driver), 0o600); err != nil {
					t.Fatal(err)
				}
				cmd = exec.Command(sh, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", "driver.ps1")
			}
			cmd.Dir = dir
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			if err := cmd.Run(); err != nil {
				t.Fatalf("%s: %v\nstderr: %s\nscenario:\n%s", tc.shell, err, stderr.String(), out)
			}
			if got := stdout.String(); got != value {
				t.Errorf("%s round-trip = %q, want %q", tc.shell, got, value)
			}
		})
	}
}

func nonEmptyLines(s string) []string {
	var lines []string
	for _, line := range strings.Split(s, "\n") {
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}
