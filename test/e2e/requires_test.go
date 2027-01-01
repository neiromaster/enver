package e2e

import (
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// requiresFixture writes a global profile presets/glm asking for two variables:
// one expected to be a secret, one plain.
func requiresFixture(t *testing.T) *sandbox {
	t.Helper()
	s := newSandbox(t)
	s.dropEnv("API_TOKEN", "DATABASE_URL")
	s.writeGlobal("profiles:\n  presets/glm:\n    requires: [~API_TOKEN, DATABASE_URL]\n    env:\n      K: v\n")
	return s
}

// R-33: a profile whose requires nobody supplies refuses to start with the
// configuration code, names the missing variables and the commands that set
// them, and runs no child.
func TestXRefusesUnmetRequires(t *testing.T) {
	s := requiresFixture(t)
	r := s.run(append([]string{"x", "presets/glm", "--"}, childPrinter("K")...)...)
	want := "enver x: profile \"presets/glm\" requires API_TOKEN, DATABASE_URL\n  hint: enver edit presets/glm, or enver import <file> presets/glm\n"
	if r.ExitCode != 3 || r.Stdout != "" || r.Stderr != want {
		t.Fatalf("exit %d\nstdout:\n%s\nstderr:\n%s\nwant stderr:\n%s", r.ExitCode, r.Stdout, r.Stderr, want)
	}
}

// R-34: both variables supplied in the profile's own layer close the requires
// silently.
func TestXAcceptsSuppliedRequires(t *testing.T) {
	s := newSandbox(t)
	s.dropEnv("API_TOKEN", "DATABASE_URL")
	s.writeGlobal("profiles:\n  presets/glm:\n    requires: [~API_TOKEN, DATABASE_URL]\n    env:\n      ~API_TOKEN: tok\n      DATABASE_URL: postgres://db\n      K: v\n")
	r := s.run(append([]string{"x", "presets/glm", "--"}, childPrinter("K")...)...)
	if r.ExitCode != 0 || r.Stderr != "" || strings.TrimSpace(r.Stdout) != "v" {
		t.Fatalf("exit %d, stdout %q, stderr %q", r.ExitCode, r.Stdout, r.Stderr)
	}
}

// R-35: a variable present only in the process environment closes the
// requirement silently — the shell's environment is a source like any other.
func TestXAcceptsRequiresFromProcessEnv(t *testing.T) {
	s := newSandbox(t)
	s.dropEnv("API_TOKEN", "DATABASE_URL")
	s.setEnv("API_TOKEN", "from-shell")
	s.writeGlobal("profiles:\n  presets/glm:\n    requires: [~API_TOKEN, DATABASE_URL]\n    env:\n      DATABASE_URL: postgres://db\n      K: v\n")
	r := s.run(append([]string{"x", "presets/glm", "--"}, childPrinter("K")...)...)
	if r.ExitCode != 0 || r.Stderr != "" {
		t.Fatalf("exit %d, stderr %q", r.ExitCode, r.Stderr)
	}
}

// R-36: a variable a requires marks as a secret but the profile stores in
// plaintext without the mark gives a warning, and the run goes on.
func TestXWarnsOnPlaintextRequiredSecret(t *testing.T) {
	s := newSandbox(t)
	s.dropEnv("API_TOKEN", "DATABASE_URL")
	s.writeGlobal("profiles:\n  presets/glm:\n    requires: [~API_TOKEN, DATABASE_URL]\n    env:\n      API_TOKEN: tok\n      DATABASE_URL: postgres://db\n      K: v\n")
	r := s.run(append([]string{"x", "presets/glm", "--"}, childPrinter("K")...)...)
	want := "warning: profile \"presets/glm\" requires API_TOKEN as a secret; it is stored in plaintext\n"
	if r.ExitCode != 0 || r.Stderr != want || strings.TrimSpace(r.Stdout) != "v" {
		t.Fatalf("exit %d, stdout %q, stderr %q, want stderr %q", r.ExitCode, r.Stdout, r.Stderr, want)
	}
}

// R-37: export refuses an unmet requires with the configuration code and
// prints nothing to stdout.
func TestExportRefusesUnmetRequires(t *testing.T) {
	s := requiresFixture(t)
	r := s.run("export", "presets/glm")
	if r.ExitCode != 3 || r.Stdout != "" {
		t.Fatalf("exit %d, stdout %q, stderr %q", r.ExitCode, r.Stdout, r.Stderr)
	}
	if !strings.Contains(r.Stderr, `profile "presets/glm" requires API_TOKEN, DATABASE_URL`) {
		t.Fatalf("stderr misses the missing variables: %q", r.Stderr)
	}
}

// R-38: dotenv refuses an unmet requires with the configuration code and
// prints nothing to stdout.
func TestDotenvRefusesUnmetRequires(t *testing.T) {
	s := requiresFixture(t)
	r := s.run("dotenv", "presets/glm")
	if r.ExitCode != 3 || r.Stdout != "" {
		t.Fatalf("exit %d, stdout %q, stderr %q", r.ExitCode, r.Stdout, r.Stderr)
	}
	if !strings.Contains(r.Stderr, `profile "presets/glm" requires API_TOKEN, DATABASE_URL`) {
		t.Fatalf("stderr misses the missing variables: %q", r.Stderr)
	}
}

// R-39: show lists the requires of the profile, marking the secret
// expectations, and still shows the profile with the variables unmet; list
// --format json carries the same names in its requires field.
func TestShowListsRequires(t *testing.T) {
	s := requiresFixture(t)
	r := s.run("show", "presets/glm")
	if r.ExitCode != 0 || !strings.Contains(r.Stdout, "# requires: ~API_TOKEN, DATABASE_URL") {
		t.Fatalf("exit %d, stdout:\n%s\nstderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
	l := s.run("list", "--format", "json")
	if l.ExitCode != 0 {
		t.Fatalf("list json: exit %d, stderr: %s", l.ExitCode, l.Stderr)
	}
	var out struct {
		Profiles []struct {
			Name     string   `json:"name"`
			Requires []string `json:"requires"`
		} `json:"profiles"`
	}
	if err := json.Unmarshal([]byte(l.Stdout), &out); err != nil {
		t.Fatalf("list json: %v\n%s", err, l.Stdout)
	}
	found := false
	for _, p := range out.Profiles {
		if p.Name == "presets/glm" {
			found = true
			if strings.Join(p.Requires, ",") != "~API_TOKEN,DATABASE_URL" {
				t.Fatalf("requires = %v", p.Requires)
			}
		}
	}
	if !found {
		t.Fatalf("list json has no presets/glm:\n%s", l.Stdout)
	}
}

// R-40: validate reports the profile with the variables its requires are
// missing, one finding per profile.
func TestValidateReportsUnmetRequires(t *testing.T) {
	s := requiresFixture(t)
	r := s.run("validate")
	if r.ExitCode != 0 {
		t.Fatalf("exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if !strings.Contains(r.Stdout, "presets/glm") || !strings.Contains(r.Stdout, "requires API_TOKEN, DATABASE_URL") {
		t.Fatalf("stdout misses the unmet requires:\n%s", r.Stdout)
	}
}

// R-41 and R-42: in an author's file a requires that names a variable the same
// profile sets or unsets is refused by validate --strict; without the flag it
// is a warning that passes.
func TestValidateStrictRefusesRequiresConflict(t *testing.T) {
	for _, tc := range []struct {
		name  string
		extra string
	}{
		{"env", "    env:\n      A: v\n      K: v\n"},
		{"unset", "    unset: [A]\n    env:\n      K: v\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSandbox(t)
			s.writeFile(filepath.Join(s.project, "f.yaml"), "profiles:\n  p:\n    requires: [A]\n"+tc.extra)
			r := s.run("validate", "--strict", "--file", "f.yaml")
			if r.ExitCode != 3 || !strings.Contains(r.Stdout, `requires lists "A", which the profile also sets`) {
				t.Fatalf("strict: exit %d, stdout:\n%s\nstderr: %s", r.ExitCode, r.Stdout, r.Stderr)
			}
			lax := s.run("validate", "--file", "f.yaml")
			if lax.ExitCode != 0 || !strings.Contains(lax.Stdout, "f.yaml: warning: p: requires lists \"A\", which the profile also sets") {
				t.Fatalf("lax: exit %d, stdout:\n%s\nstderr: %s", lax.ExitCode, lax.Stdout, lax.Stderr)
			}
		})
	}
}

// R-43: remote add of content with requires prints the variables the user has
// to supply, with the commands that set them, and asks for no values.
func TestRemoteAddShowsNeedsFromYou(t *testing.T) {
	s := newSandbox(t)
	s.dropEnv("API_TOKEN")
	content := filepath.Join(s.project, "team.yaml")
	s.writeFile(content, "profiles:\n  glm:\n    requires: [~API_TOKEN]\n    env:\n      K: v\n")
	r := s.run("remote", "add", "file:"+content, "--as", "presets")
	if r.ExitCode != 0 {
		t.Fatalf("remote add: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	for _, want := range []string{
		"needs from you: API_TOKEN (presets/glm)",
		"hint: enver edit presets/glm, or enver import <file> presets/glm",
	} {
		if !strings.Contains(r.Stdout, want) {
			t.Fatalf("stdout misses %q:\n%s", want, r.Stdout)
		}
	}
	if strings.Contains(r.Stdout, "?") {
		t.Fatalf("remote add asked for a value:\n%s", r.Stdout)
	}
}

func TestDuplicatePreservesEnvMarkAndComment(t *testing.T) {
	s := newSandbox(t)
	path := filepath.Join(s.project, "source.yaml")
	s.writeFile(path, `profiles:
  source:
    env:
      # Keep private
      ~OWN: placeholder
`)
	if s.run("duplicate", "--file", "source.yaml", "source", "copy").ExitCode != 0 {
		t.Fatal("duplicate failed")
	}
	var doc struct {
		Profiles map[string]struct{ Env yaml.Node }
	}
	if err := yaml.Unmarshal([]byte(s.readFile(path)), &doc); err != nil {
		t.Fatal("invalid serialized profile")
	}
	env := doc.Profiles["copy"].Env
	if env.Kind != yaml.MappingNode || len(env.Content) != 2 {
		t.Fatal("expected one own env entry in the copy")
	}
	key := env.Content[0]
	if key.Value != "~OWN" {
		t.Error("copy lost the marked env key")
	}
	if key.HeadComment != "# Keep private" {
		t.Error("copy lost the env key comment")
	}
}

func TestSerializedRequiresX(t *testing.T) {
	const source = `default: child
profiles:
  base:
    requires: ~NEEDED
    env: {K: ran}
  child:
    description: Child settings
    extends: base
    requires: ~EXTRA
    unset: OLD
`
	for _, op := range []string{"seal", "duplicate"} {
		t.Run(op, func(t *testing.T) {
			s := newSandbox(t)
			s.dropEnv("NEEDED", "EXTRA", "needed", "extra", "K")
			file, profile := "source.yaml", "copy"
			s.writeFile(filepath.Join(s.project, file), source)
			args := []string{"duplicate", "--file", file, "child", profile}
			if op == "seal" {
				args = []string{"seal", "--file", file, "-o", "sealed.yaml"}
				file, profile = "sealed.yaml", "child"
			}
			if s.run(args...).ExitCode != 0 {
				t.Fatal("serialization failed")
			}
			path := filepath.Join(s.project, file)
			data := s.readFile(path)
			var doc struct {
				Default  string
				Profiles map[string]struct {
					Description, Extends, Requires, Unset string
					Env                                   map[string]string
				}
			}
			if err := yaml.Unmarshal([]byte(data), &doc); err != nil {
				t.Fatal("invalid serialized profile")
			}
			p := doc.Profiles[profile]
			if doc.Default != "child" || p.Extends != "base" || p.Unset != "OLD" || len(p.Env) != 0 {
				t.Error("expected original default, parent link and unset without inherited env")
			}
			if p.Description != "Child settings" || p.Requires != "~EXTRA" {
				t.Error("expected own description and marked EXTRA only")
			}
			x := append([]string{"x", "--file", file, profile, "--"}, childPrinter("K")...)
			if r := s.run(x...); r.ExitCode != 3 || r.Stdout != "" || !strings.Contains(r.Stderr, "NEEDED") || !strings.Contains(r.Stderr, "EXTRA") {
				t.Error("both requirements must block the child")
			}
			needed := "NEEDED"
			if runtime.GOOS == "windows" {
				needed = "needed"
			}
			s.setEnv(needed, "provided")
			if r := s.run(x...); r.ExitCode != 3 || r.Stdout != "" || !strings.Contains(r.Stderr, "EXTRA") || strings.Contains(r.Stderr, "NEEDED") {
				t.Error("EXTRA alone must still block the child")
			}
			s.setEnv("EXTRA", "provided")
			if r := s.run(x...); r.ExitCode != 0 || strings.TrimSpace(r.Stdout) != "ran" || r.Stderr != "" {
				t.Error("supplied requirements must allow a quiet run")
			}
			s.dropEnv(needed)
			base := doc.Profiles["base"]
			if base.Env == nil {
				t.Fatal("missing base env")
			}
			base.Env["NEEDED"] = "provided"
			updated, err := yaml.Marshal(doc)
			if err != nil {
				t.Fatal("could not supply unmarked requirement")
			}
			s.writeFile(path, string(updated))
			if r := s.run(x...); r.ExitCode != 0 || strings.TrimSpace(r.Stdout) != "ran" || !strings.Contains(r.Stderr, "requires NEEDED as a secret") {
				t.Error("unmarked NEEDED must warn without blocking the child")
			}
		})
	}
}
