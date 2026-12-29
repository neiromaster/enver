package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestActionManifest pins the composite action a config repository uses to
// check its files: GitHub finds it at the repository root, it carries the
// metadata an action page needs, each platform installs enver with the
// repository's own installer and then runs the strict check, which is what
// also refuses secrets left in plaintext.
func TestActionManifest(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repoRoot(), "action.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var action struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
		Inputs      map[string]struct {
			Description string `yaml:"description"`
			Required    bool   `yaml:"required"`
			Default     string `yaml:"default"`
		} `yaml:"inputs"`
		Runs struct {
			Using string `yaml:"using"`
			Steps []struct {
				Name  string            `yaml:"name"`
				If    string            `yaml:"if"`
				Shell string            `yaml:"shell"`
				Env   map[string]string `yaml:"env"`
				Run   string            `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"runs"`
		Branding struct {
			Icon  string `yaml:"icon"`
			Color string `yaml:"color"`
		} `yaml:"branding"`
	}
	if err := yaml.Unmarshal(data, &action); err != nil {
		t.Fatalf("action.yml is not valid YAML: %v", err)
	}
	for name, value := range map[string]string{
		"name":           action.Name,
		"description":    action.Description,
		"branding.icon":  action.Branding.Icon,
		"branding.color": action.Branding.Color,
	} {
		if value == "" {
			t.Errorf("action.yml lacks %s", name)
		}
	}
	if action.Runs.Using != "composite" {
		t.Fatalf("runs.using = %q, want composite", action.Runs.Using)
	}
	files, ok := action.Inputs["files"]
	if !ok {
		t.Fatal("action.yml has no files input")
	}
	if files.Default != "enver.yaml" {
		t.Errorf("files default = %q, want enver.yaml", files.Default)
	}
	if version, ok := action.Inputs["version"]; !ok || version.Description == "" {
		t.Errorf("action.yml needs a described version input")
	}
	var unixInstall, windowsInstall, bashValidate, pwshValidate bool
	for _, step := range action.Runs.Steps {
		if step.Shell != "bash" && step.Shell != "pwsh" {
			t.Errorf("step %q: shell %q, want bash or pwsh", step.Name, step.Shell)
		}
		// An expression in run is an injection risk when an input is in it.
		if strings.Contains(step.Run, "${{") {
			t.Errorf("step %q: run interpolates an expression directly; pass inputs through env", step.Name)
		}
		if strings.Contains(step.Run, "install.") && step.Env["GH_TOKEN"] != "${{ github.token }}" {
			t.Errorf("%s: gh needs authentication to verify attestations", step.Name)
		}
		switch {
		case strings.Contains(step.Run, "validate --strict"):
			if step.Env["FILES"] != "${{ inputs.files }}" {
				t.Errorf("validate step %q: files input must reach it through env, got %v", step.Name, step.Env)
			}
			if step.Shell == "bash" {
				bashValidate = true
				if !strings.Contains(step.If, "runner.os != 'Windows'") {
					t.Errorf("bash validate step %q: if = %q, want the non-Windows condition", step.Name, step.If)
				}
			} else {
				pwshValidate = true
				if !strings.Contains(step.If, "runner.os == 'Windows'") {
					t.Errorf("pwsh validate step %q: if = %q, want the Windows condition", step.Name, step.If)
				}
			}
		case strings.Contains(step.Run, "install.sh"):
			unixInstall = true
			if step.Shell != "bash" || !strings.Contains(step.If, "runner.os != 'Windows'") {
				t.Errorf("install step %q: shell %q, if %q; want bash on non-Windows", step.Name, step.Shell, step.If)
			}
			if step.Env["ENVER_VERSION"] != "${{ inputs.version }}" || step.Env["ACTION_REF"] != "${{ github.action_ref }}" {
				t.Errorf("install step %q: version input and action ref must reach it through env, got %v", step.Name, step.Env)
			}
			if !strings.Contains(step.Run, `"$GITHUB_ACTION_PATH/scripts/install.sh"`) {
				t.Errorf("install step %q must run the action checkout's own scripts/install.sh", step.Name)
			}
			if !strings.Contains(step.Run, "GITHUB_PATH") {
				t.Errorf("install step %q must put the installed enver on PATH for later steps", step.Name)
			}
		case strings.Contains(step.Run, "install.ps1"):
			windowsInstall = true
			if step.Shell != "pwsh" || !strings.Contains(step.If, "runner.os == 'Windows'") {
				t.Errorf("install step %q: shell %q, if %q; want pwsh on Windows", step.Name, step.Shell, step.If)
			}
			if step.Env["ENVER_VERSION"] != "${{ inputs.version }}" || step.Env["ACTION_REF"] != "${{ github.action_ref }}" {
				t.Errorf("install step %q: version input and action ref must reach it through env, got %v", step.Name, step.Env)
			}
			if !strings.Contains(step.Run, "Join-Path $env:GITHUB_ACTION_PATH") || !strings.Contains(step.Run, "install.ps1") {
				t.Errorf("install step %q must run the action checkout's own scripts/install.ps1", step.Name)
			}
			if !strings.Contains(step.Run, "GITHUB_PATH") {
				t.Errorf("install step %q must put the installed enver on PATH for later steps", step.Name)
			}
			if step.Env["ENVER_NO_COMPLETION"] != "1" {
				t.Errorf("install step %q must skip the PowerShell profile edit", step.Name)
			}
		default:
			t.Errorf("step %q is neither an installer nor the validate step", step.Name)
		}
	}
	if !unixInstall || !windowsInstall || !bashValidate || !pwshValidate {
		t.Errorf("action.yml needs install and validate steps for both platforms (bash install %v, pwsh install %v, bash validate %v, pwsh validate %v)",
			unixInstall, windowsInstall, bashValidate, pwshValidate)
	}
}
