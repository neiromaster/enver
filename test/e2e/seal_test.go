package e2e

import (
	"encoding/json"
	"os"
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
	s.seedCache(filepath.Join(s.project, ".enver", "team.yaml"), "llm", "https://example.invalid/llm.yaml", llm)
	s.seedCache(filepath.Join(s.project, ".enver", "team.yaml", "llm"), "extra", "https://example.invalid/extra.yaml", sealExtra)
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

func TestSealInheritedExpansionCLI(t *testing.T) {
	s := newSandbox(t)
	s.writeFile(filepath.Join(s.project, "remote.yaml"), `profiles:
  base:
    env: {Z: one, H: $Z}
  child:
    extends: base
    env: {Z: two}
`)
	if r := s.run("remote", "add", "file:./remote.yaml", "--as", "team", "--no-prefix", "--file", "team.yaml", "--yes"); r.ExitCode != 0 {
		t.Fatalf("remote add: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	before := showJSON(t, s, "team.yaml", "child")
	if r := s.run("seal", "--file", "team.yaml", "-o", "sealed.yaml"); r.ExitCode != 0 {
		t.Fatalf("seal: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	after := showJSON(t, s, "sealed.yaml", "child")
	for phase, data := range map[string]string{"before": before, "after": after} {
		var doc struct {
			Env map[string]string `json:"env"`
		}
		if err := json.Unmarshal([]byte(data), &doc); err != nil {
			t.Fatal(err)
		}
		if doc.Env["H"] != "two" {
			t.Fatalf("%s sealing: child must expand H using its own Z", phase)
		}
	}
	if after != before {
		t.Fatal("seal changed the child profile shown as JSON")
	}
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
	s.seedCache(filepath.Join(s.project, ".enver", "team.yaml"), "llm", "https://example.invalid/llm.yaml", "profiles:\n  base:\n    env:\n      ~SECRET: "+ciphertext+"\n")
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

func TestSealedIngress(t *testing.T) {
	s := newSandbox(t)
	s.writeFile(filepath.Join(s.project, "snapshot.yaml"), "sealed: 1\nprofiles: {p: {env: {H: $Z}, restricted: {team: [H]}}}\n")
	for _, args := range [][]string{{"validate", "snapshot.yaml"}, {"validate", "--file", "snapshot.yaml"}} {
		if r := s.run(args...); r.ExitCode != 0 {
			t.Errorf("%s failed: %d", args, r.ExitCode)
		}
	}
	if r := s.run("remote", "add", "file:./snapshot.yaml", "--as", "team", "--file", "input.yaml", "--yes"); r.ExitCode == 0 {
		t.Error("snapshot accepted as remote")
	}
	path := filepath.Join(s.project, "snapshot.yaml")
	before := s.readFile(path)
	s.writeFile(filepath.Join(s.project, "r.yaml"), "profiles: {p: {env: {A: ok}}}")
	for _, args := range [][]string{{"publish", "--set"}, {"pull"}, {"remote", "add", "file:./r.yaml", "--as", "team", "--yes"}} {
		if r := s.run(append(args, "--file", "snapshot.yaml")...); r.ExitCode == 0 || s.readFile(path) != before {
			t.Errorf("%s accepted snapshot target", args)
		}
	}
	s.writeFile(filepath.Join(s.project, "input.yaml"), "remotes: {team: {url: 'file:./r.yaml'}}")
	s.seedCache(filepath.Join(s.project, ".enver", "input.yaml"), "team", "file:./r.yaml", before)
	if r := s.run("show", "--file", "input.yaml", "team/p"); r.ExitCode == 0 || !strings.Contains(r.Stderr, "sealed") {
		t.Error("accepted snapshot from cache")
	}
}
func TestSealedRuntimePolicy(t *testing.T) {
	s := newSandbox(t)
	s.writeFile(filepath.Join(s.project, "snapshot.yaml"), `sealed: 1
profiles:
  p: {env: {H: $Z}, restricted: {team: [H]}}
  other: {env: {~Z: dummy}}
  indirect: {env: {Z: $S, ~S: dummy}}
`)
	for _, name := range []string{"other", "indirect"} {
		r := s.run(append([]string{"x", "--file", "snapshot.yaml", "p", name, "--"}, childPrinter("H")...)...)
		if r.ExitCode != 3 || r.Stdout != "" || !strings.Contains(r.Stderr, "remote:team") {
			t.Errorf("%s failed to block secret reference: exit %d", name, r.ExitCode)
		}
	}
}

func TestSealedOfflineEdits(t *testing.T) {
	s := newSandbox(t)
	s.writeFile(filepath.Join(s.project, "team.yaml"), "remotes: {team: {url: 'file:./r.yaml', no_prefix: true}}\nprofiles: {other: {env: {~Z: dummy}}}")
	s.seedCache(filepath.Join(s.project, ".enver", "team.yaml"), "team", "file:./r.yaml", "profiles: {p: {env: {H: $Z, Z: one}}}")
	if r := s.run("seal", "--file", "team.yaml", "-o", "sealed.yaml"); r.ExitCode != 0 {
		t.Fatal("seal failed")
	}
	offline := newSandbox(t)
	offline.writeFile(filepath.Join(offline.project, "snapshot.yaml"), s.readFile(filepath.Join(s.project, "sealed.yaml")))
	offline.writeFile(filepath.Join(offline.project, ".env"), "Z=two\nH=$Z\n")
	for _, args := range [][]string{{"duplicate", "p", "copy"}, {"rename", "copy", "q"}, {"default", "q"}, {"default", "--clear"}, {"import", ".env", "q"}, {"import", ".env", "q", "--replace", "--force"}} {
		if r := offline.run(append(args, "--file", "snapshot.yaml")...); r.ExitCode != 0 {
			t.Fatalf("%s: exit %d", args, r.ExitCode)
		}
	}
	r := offline.run(append([]string{"x", "--file", "snapshot.yaml", "q", "other", "--"}, childPrinter("H")...)...)
	if r.ExitCode != 3 || !strings.Contains(r.Stderr, "remote:team") {
		t.Fatal("copy lost policy")
	}
	if r := offline.run("remove", "--file", "snapshot.yaml", "q", "-y"); r.ExitCode != 0 {
		t.Fatal("remove failed")
	}
	if _, err := os.Stat(filepath.Join(offline.project, ".enver", "snapshot.yaml")); !os.IsNotExist(err) {
		t.Error("offline edits created a remote cache")
	}
}

func TestSealedRemoveRestriction(t *testing.T) {
	s := newSandbox(t)
	s.setEnv("PROCESS_VALUE", "visible")
	s.setEnv("ENVER_PRIVATE", "bad")
	file := filepath.Join(s.project, "snapshot.yaml")
	const body = "sealed: 1\nprofiles: {p: {env: {A: 'a$PROCESS_VALUE', B: 'b$PROCESS_VALUE', INTERNAL: 'x$ENVER_PRIVATE'}, restricted: {team: [A, B]}}}\n"
	for _, lift := range []bool{false, true} {
		data := body
		want := "a"
		if lift {
			data = strings.Replace(data, "[A, B]", "[B]", 1)
			want = "avisible"
			planEditor(t, s, "write\n"+data)
			if r := s.run("edit", "--editor", "--file", "snapshot.yaml", "p"); r.ExitCode != 0 || s.readFile(file) != data {
				t.Fatal("editor failed to remove one restriction")
			}
		} else {
			s.writeFile(file, data)
		}
		for k, w := range map[string]string{"A": want, "B": "b", "INTERNAL": "x"} {
			r := s.run(append([]string{"x", "--file", "snapshot.yaml", "p", "--"}, childPrinter(k)...)...)
			if r.ExitCode != 0 || strings.TrimSpace(r.Stdout) != w {
				t.Errorf("wrong process lookup for %s", k)
			}
		}
	}
}
func TestSealedPathLookup(t *testing.T) {
	s := newSandbox(t)
	dir := toolDir(t)
	s.writeFile(filepath.Join(s.project, "team.yaml"), "remotes: {team: {url: 'file:./r.yaml', allow_keys: [PATH]}}\n")
	s.seedCache(filepath.Join(s.project, ".enver", "team.yaml"), "team", "file:./r.yaml", "profiles: {p: {env: {PATH: '"+dir+"'}}}")
	if r := s.run("seal", "--file", "team.yaml", "-o", "sealed.yaml"); r.ExitCode != 0 {
		t.Fatal("seal failed")
	}
	r := s.run(append([]string{"x", "--file", "sealed.yaml", "team/p", "--"}, childPrinter("PATH")...)...)
	if r.ExitCode != 0 || strings.TrimSpace(r.Stdout) != dir {
		t.Fatal("child lost PATH")
	}
	if r := s.run("x", "--file", "sealed.yaml", "team/p", "--", "enver-tool", "--help"); r.ExitCode != 127 {
		t.Fatal("restricted PATH selected program")
	}
}
func TestSealedEncryptedExpression(t *testing.T) {
	s := newSandbox(t)
	requireKeygen(t, s)
	s.writeFile(filepath.Join(s.project, "snapshot.yaml"), "sealed: 1\nprofiles:\n  p:\n    env: {H: $Z}\n    restricted: {team: [H]}\n  other: {env: {~Z: dummy}}\n")
	if r := s.run("encrypt", "--file", "snapshot.yaml", "p", "--all"); r.ExitCode != 0 {
		t.Fatalf("encrypt failed: exit %d", r.ExitCode)
	}
	for _, stage := range []string{"encrypted", "decrypted"} {
		if stage == "decrypted" {
			if r := s.run("decrypt", "--file", "snapshot.yaml", "p"); r.ExitCode != 0 {
				t.Fatal("decrypt failed")
			}
		}
		r := s.run(append([]string{"x", "--file", "snapshot.yaml", "p", "other", "--"}, childPrinter("H")...)...)
		if r.ExitCode != 3 || r.Stdout != "" || !strings.Contains(r.Stderr, "remote:team") {
			t.Errorf("%s expression policy: exit %d", stage, r.ExitCode)
		}
	}
}

func TestSealedImportUnmarkedCiphertext(t *testing.T) {
	for _, replace := range []bool{false, true} {
		s := newSandbox(t)
		requireKeygen(t, s)
		s.writeFile(filepath.Join(s.project, "snapshot.yaml"), "sealed: 1\nprofiles:\n  p: {env: {H: $Z}, restricted: {team: [H]}}\n  other: {env: {Z: dummy}}\n")
		if r := s.run("encrypt", "--file", "snapshot.yaml", "other", "--all"); r.ExitCode != 0 {
			t.Fatal("encrypt failed")
		}
		s.writeFile(filepath.Join(s.project, "input.env"), "Z=changed\n")
		args := []string{"import", "input.env", "other", "--file", "snapshot.yaml"}
		if replace {
			args = append(args, "--replace", "--force")
		}
		path := filepath.Join(s.project, "snapshot.yaml")
		before := s.readFile(path)
		if r := s.run(args...); r.ExitCode == 0 || !strings.Contains(r.Stderr, "decrypt it first") || s.readFile(path) != before {
			t.Errorf("replace=%v: import must refuse before replacing ciphertext", replace)
		}
	}
}
func TestSealCompositionCLI(t *testing.T) {
	s := newSandbox(t)
	s.writeFile(filepath.Join(s.project, "team.yaml"), "remotes: {team: {url: 'file:./r.yaml', no_prefix: true}}\nprofiles: {base: {env: {Z: one}}, child: {extends: base, env: {Z: two}}, other: {env: {Z: three}}, combo: {extends: [child, other]}}")
	s.seedCache(filepath.Join(s.project, ".enver", "team.yaml"), "team", "file:./r.yaml", "profiles: {base: {env: {Z: zero, H: $Z}}}")
	if r := s.run("seal", "--file", "team.yaml", "-o", "sealed.yaml"); r.ExitCode != 0 {
		t.Fatal("seal failed")
	}
	for _, file := range []string{"team.yaml", "sealed.yaml"} {
		for names, want := range map[string]string{"base": "one", "child": "two", "combo": "three", "base other": "three", "child other": "three", "other child": "two"} {
			args := append([]string{"x", "--file", file}, strings.Fields(names)...)
			for _, key := range []string{"H", "Z"} {
				r := s.run(append(append(args, "--"), childPrinter(key)...)...)
				if r.ExitCode != 0 || strings.TrimSpace(r.Stdout) != want {
					t.Errorf("%s: wrong %s for %s", file, key, names)
				}
			}
		}
	}
}
