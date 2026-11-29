package e2e

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// sealSource is the config repository: one record with a nested child, a file
// patch that extends a projected name and marks one value, and a multi-parent
// profile whose fence strips a key the chain would otherwise supply.
const sealSource = `remotes:
  llm:
    url: https://example.invalid/llm.yaml
profiles:
  team/base:
    extends: [llm/base]
    env:
      ~TEAM_TOKEN: placeholder
      TEAM_REGION: eu-west-1
  team/prod:
    extends: [team/base, llm/extra/tuned]
    unset: [REGION]
    env:
      PROD_ONLY: "1"
`

const sealLLM = `profiles:
  common:
    env:
      LOG_LEVEL: info
      REGION: eu
  base:
    extends: common
    env:
      OTHER: keep
remotes:
  extra:
    url: https://example.invalid/extra.yaml
`

const sealExtra = "profiles:\n  tuned:\n    env:\n      NESTED: \"1\"\n"

func seedSealStore(s *sandbox, llm string) {
	s.writeFile(filepath.Join(s.project, ".enver", "team.yaml", "llm.yaml"), llm)
	s.writeFile(filepath.Join(s.project, ".enver", "team.yaml", "llm", "extra.yaml"), sealExtra)
}

// showJSON runs show --format json and drops sources, the one field sealing is
// allowed to change.
func showJSON(t *testing.T, s *sandbox, file, profile string) string {
	t.Helper()
	r := s.run("show", "--format", "json", "--file", file, profile)
	if r.ExitCode != 0 {
		t.Fatalf("show --file %s %s: exit %d, stderr: %s", file, profile, r.ExitCode, r.Stderr)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(r.Stdout), &doc); err != nil {
		t.Fatalf("show --file %s %s: %v\n%s", file, profile, err, r.Stdout)
	}
	delete(doc, "sources")
	out, _ := json.Marshal(doc)
	return string(out)
}

func TestSealMatchesSourceCommands(t *testing.T) {
	s := newSandbox(t)
	s.writeFile(filepath.Join(s.project, "team.yaml"), sealSource)

	r := s.run("seal", "--file", "team.yaml", "-o", "sealed.yaml")
	if r.ExitCode == 0 || !strings.Contains(r.Stderr, "enver pull --file team.yaml") {
		t.Fatalf("an unpulled record must be refused with the pull named: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}

	seedSealStore(s, sealLLM)
	requireKeygen(t, s)
	if r := s.run("encrypt", "--file", "team.yaml", "team/base"); r.ExitCode != 0 {
		t.Fatalf("encrypt --file: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if r := s.run("seal", "--file", "team.yaml", "-o", "sealed.yaml"); r.ExitCode != 0 || !strings.Contains(r.Stdout, "✓ sealed 5 profiles from team.yaml to sealed.yaml") {
		t.Fatalf("seal: exit %d, stdout: %s, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
	if r := s.run("validate", "--strict", "--file", "sealed.yaml"); r.ExitCode != 0 {
		t.Fatalf("validate --strict on the sealed file: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}

	for _, profile := range []string{"team/base", "team/prod", "llm/common", "llm/extra/tuned"} {
		if got, want := showJSON(t, s, "sealed.yaml", profile), showJSON(t, s, "team.yaml", profile); got != want {
			t.Errorf("%s: show json differs after sealing:\n%s\n%s", profile, want, got)
		}
		for _, format := range []string{"bash", "fish", "powershell"} {
			a := s.run("export", "--format", format, "--file", "team.yaml", profile)
			b := s.run("export", "--format", format, "--file", "sealed.yaml", profile)
			if a.ExitCode != 0 || b.ExitCode != 0 || a.Stdout != b.Stdout {
				t.Errorf("%s: export %s differs after sealing:\n%s\n%s", profile, format, a.Stdout, b.Stdout)
			}
		}
		a := s.run("dotenv", "--file", "team.yaml", profile)
		b := s.run("dotenv", "--file", "sealed.yaml", profile)
		if a.ExitCode != 0 || b.ExitCode != 0 || a.Stdout != b.Stdout {
			t.Errorf("%s: dotenv differs after sealing:\n%s\n%s", profile, a.Stdout, b.Stdout)
		}
	}
	for _, c := range []struct{ profile, key string }{
		{"team/base", "TEAM_TOKEN"}, {"team/prod", "PROD_ONLY"}, {"team/prod", "OTHER"},
	} {
		a := s.run(append([]string{"x", "--file", "team.yaml", c.profile, "--"}, childPrinter(c.key)...)...)
		b := s.run(append([]string{"x", "--file", "sealed.yaml", c.profile, "--"}, childPrinter(c.key)...)...)
		if a.ExitCode != 0 || b.ExitCode != 0 || a.Stdout != b.Stdout || a.Stdout == "" {
			t.Errorf("%s: child %s differs after sealing: %q vs %q", c.profile, c.key, a.Stdout, b.Stdout)
		}
	}
	absent := s.run(append([]string{"x", "--file", "sealed.yaml", "team/prod", "--"}, childAbsentProbe("REGION")...)...)
	if absent.ExitCode != 0 || strings.TrimSpace(absent.Stdout) != "absent" {
		t.Fatalf("the sealed fence must still keep REGION out of the child: exit %d, %q", absent.ExitCode, absent.Stdout)
	}
}

func TestSealForeignCiphertextFailsLoudly(t *testing.T) {
	author := newSandbox(t)
	requireKeygen(t, author)
	author.writeGlobal("profiles:\n  team/base:\n    env:\n      ~SECRET: s3cr3t\n")
	if r := author.run("encrypt", "-g", "team/base"); r.ExitCode != 0 {
		t.Fatalf("author encrypt: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	_, after, _ := strings.Cut(author.readFile(author.configPath()), "~SECRET: ")
	line, _, _ := strings.Cut(after, "\n")
	ciphertext := strings.Trim(line, `"'`)

	s := newSandbox(t)
	requireKeygen(t, s)
	s.writeFile(filepath.Join(s.project, "team.yaml"), "remotes:\n  llm:\n    url: https://example.invalid/llm.yaml\n")
	s.writeFile(filepath.Join(s.project, ".enver", "team.yaml", "llm.yaml"), "profiles:\n  base:\n    env:\n      ~SECRET: "+ciphertext+"\n")
	if r := s.run("seal", "--file", "team.yaml", "-o", "sealed.yaml"); r.ExitCode != 0 {
		t.Fatalf("seal must copy foreign ciphertext verbatim: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if r := s.run("show", "--format", "json", "--file", "team.yaml", "llm/base"); r.ExitCode != 0 || !strings.Contains(r.Stdout, `"undecryptable"`) {
		t.Fatalf("the source must degrade per key: exit %d, stdout: %s", r.ExitCode, r.Stdout)
	}
	if r := s.run("show", "--format", "json", "--file", "sealed.yaml", "llm/base"); r.ExitCode == 0 || !strings.Contains(r.Stderr, "SECRET") {
		t.Fatalf("the sealed file must refuse and name the key: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
}

func TestSealDropsPublishMark(t *testing.T) {
	s := newSandbox(t)
	s.writeFile(filepath.Join(s.project, "team.yaml"), "publish: true\n"+sealSource)
	seedSealStore(s, sealLLM)
	requireKeygen(t, s)
	if r := s.run("encrypt", "--file", "team.yaml", "team/base"); r.ExitCode != 0 {
		t.Fatalf("encrypt --file: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if r := s.run("seal", "--file", "team.yaml", "-o", "sealed.yaml"); r.ExitCode != 0 {
		t.Fatalf("seal: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	sealed := s.readFile(filepath.Join(s.project, "sealed.yaml"))
	if strings.Contains(sealed, "publish:") || slices.Contains(strings.Split(sealed, "\n"), "remotes:") {
		t.Fatalf("the sealed file must be an ordinary config:\n%s", sealed)
	}
	if r := s.run("validate", "--strict", "--file", "sealed.yaml"); r.ExitCode != 0 {
		t.Fatalf("validate --strict on the sealed file: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
}
