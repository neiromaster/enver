package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestShowLocalProfile(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      MODE: fast\n")
	r := s.run("show", "p")
	if r.ExitCode != 0 {
		t.Fatalf("exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if !strings.Contains(r.Stdout, "MODE=fast") {
		t.Fatalf("show output lacks the var: %q", r.Stdout)
	}
}

func TestShowLayersLocalWinsOverGlobal(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal("profiles:\n  p:\n    env:\n      A: g\n")
	s.writeLocal("profiles:\n  p:\n    env:\n      A: l\n")
	r := s.run("show", "p")
	if r.ExitCode != 0 {
		t.Fatalf("exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if !strings.Contains(r.Stdout, "A=l") || strings.Contains(r.Stdout, "A=g") {
		t.Fatalf("local must win the merge, got: %q", r.Stdout)
	}
}

func TestShowNoLocalReadsGlobalOnly(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal("profiles:\n  p:\n    env:\n      A: g\n")
	s.writeLocal("profiles:\n  p:\n    env:\n      A: l\n")
	r := s.run("show", "--no-local", "p")
	if r.ExitCode != 0 {
		t.Fatalf("exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if !strings.Contains(r.Stdout, "A=g") || strings.Contains(r.Stdout, "A=l") {
		t.Fatalf("--no-local must drop the local layer, got: %q", r.Stdout)
	}
}

func TestDefaultSetShowAndListMarker(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      A: \"1\"\n  q:\n    env:\n      A: \"2\"\n")
	if r := s.run("default", "p"); r.ExitCode != 0 {
		t.Fatalf("default set: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if got := s.readLocal(); !strings.Contains(got, "default: p") {
		t.Fatalf("default must be written to the local layer, got: %q", got)
	}
	if r := s.run("default"); r.ExitCode != 0 || !strings.Contains(r.Stdout, "p") {
		t.Fatalf("default show = %d, %q", r.ExitCode, r.Stdout)
	}
	r := s.run("list")
	if r.ExitCode != 0 || !strings.Contains(r.Stdout, "*") || !strings.Contains(r.Stdout, "q") {
		t.Fatalf("list = %d, %q; want the * marker on the default and q listed", r.ExitCode, r.Stdout)
	}
	r = s.run("show")
	if r.ExitCode != 0 || !strings.Contains(r.Stdout, "A=1") {
		t.Fatalf("bare show must resolve the default profile, got %d, %q", r.ExitCode, r.Stdout)
	}
}

func TestDefaultGlobalFlagWritesGlobalLayer(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal("profiles:\n  p:\n    env:\n      A: \"1\"\n")
	r := s.run("default", "p", "--global")
	if r.ExitCode != 0 {
		t.Fatalf("exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if _, err := os.Stat(s.localPath()); !os.IsNotExist(err) {
		t.Fatalf("--global must not create the local layer, stat err: %v", err)
	}
	if got := s.readFile(s.configPath()); !strings.Contains(got, "default: p") {
		t.Fatalf("global layer must hold the default, got: %q", got)
	}
}

func TestChdirReadsLocalFromGivenDir(t *testing.T) {
	s := newSandbox(t)
	other := filepath.Join(s.home, "other")
	s.writeFile(filepath.Join(other, ".enver.yaml"), "profiles:\n  p:\n    env:\n      A: other\n")
	if r := s.run("--chdir", other, "allow"); r.ExitCode != 0 {
		t.Fatalf("allow: %s", r.Stderr)
	}
	r := s.run("--chdir", other, "show", "p")
	if r.ExitCode != 0 || !strings.Contains(r.Stdout, "A=other") {
		t.Fatalf("--chdir show = %d, %q, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
}

// TestShowJSONMasksMarkedValue: a marked value is masked in JSON as it is in
// text. The mask is the same one text prints, --no-mask reveals the value,
// and a key without the mark stays in clear: the name alone never masks.
func TestShowJSONMasksMarkedValue(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      ~TOKEN: secretvalue1\n      PLAIN: visible\n")
	env := func(args ...string) map[string]string {
		t.Helper()
		r := s.run(append([]string{"show", "--format", "json"}, args...)...)
		if r.ExitCode != 0 {
			t.Fatalf("show --format json %v: exit = %d, stderr: %s", args, r.ExitCode, r.Stderr)
		}
		var payload struct {
			Env map[string]string `json:"env"`
		}
		if err := json.Unmarshal([]byte(r.Stdout), &payload); err != nil {
			t.Fatalf("show json is not valid JSON: %v\n%s", err, r.Stdout)
		}
		return payload.Env
	}
	masked := env("p")
	if masked["TOKEN"] != "secr…(len=12)" || strings.Contains(masked["TOKEN"], "secretvalue1") {
		t.Fatalf("JSON must mask a marked value, got: %v", masked)
	}
	if masked["PLAIN"] != "visible" {
		t.Fatalf("JSON must keep an unmarked value in clear, got: %v", masked)
	}
	revealed := env("--no-mask", "p")
	if revealed["TOKEN"] != "secretvalue1" {
		t.Fatalf("--no-mask must reveal the value in JSON too, got: %v", revealed)
	}
	text := s.run("show", "p")
	if !strings.Contains(text.Stdout, "secr…(len=12)") || strings.Contains(text.Stdout, "secretvalue1") {
		t.Fatalf("text output must mask the secret, got: %q", text.Stdout)
	}
}

// TestShowJSONMasksEncryptedValue: a value encrypted at rest masks in JSON
// like a marked one — neither the plaintext nor the ciphertext is handed out —
// and --no-mask prints the decrypted value.
func TestShowJSONMasksEncryptedValue(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      ~TOKEN: secretvalue1\n")
	requireKeygen(t, s)
	if r := s.run("encrypt", "p"); r.ExitCode != 0 {
		t.Fatalf("encrypt: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	show := func(args ...string) string {
		t.Helper()
		r := s.run(append([]string{"show", "--format", "json"}, args...)...)
		if r.ExitCode != 0 {
			t.Fatalf("show --format json %v: exit = %d, stderr: %s", args, r.ExitCode, r.Stderr)
		}
		return r.Stdout
	}
	masked := show("p")
	if !strings.Contains(masked, `"TOKEN": "secr…(len=12)"`) {
		t.Fatalf("JSON must mask an encrypted value, got:\n%s", masked)
	}
	if strings.Contains(masked, "secretvalue1") || strings.Contains(masked, "enc:v4:") {
		t.Fatalf("JSON leaked the plaintext or the ciphertext:\n%s", masked)
	}
	revealed := show("--no-mask", "p")
	if !strings.Contains(revealed, `"TOKEN": "secretvalue1"`) {
		t.Fatalf("--no-mask must print the decrypted value, got:\n%s", revealed)
	}
}

func TestListJSONUnmasked(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n      ~TOKEN: secretvalue1\n  q:\n    env:\n      A: \"1\"\n")
	if r := s.run("default", "p"); r.ExitCode != 0 {
		t.Fatalf("default set: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	r := s.run("list", "--format", "json")
	if r.ExitCode != 0 {
		t.Fatalf("exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	type entry struct {
		Name     string `json:"name"`
		Default  bool   `json:"default"`
		Vars     int    `json:"vars"`
		Resolved int    `json:"resolved"`
	}
	var payload struct {
		Profiles []entry `json:"profiles"`
	}
	if err := json.Unmarshal([]byte(r.Stdout), &payload); err != nil {
		t.Fatalf("list json is not valid JSON: %v\n%s", err, r.Stdout)
	}
	var p, q *entry
	for i := range payload.Profiles {
		switch e := &payload.Profiles[i]; e.Name {
		case "p":
			p = e
		case "q":
			q = e
		}
	}
	if p == nil || q == nil {
		t.Fatalf("list json must name both profiles, got: %+v", payload.Profiles)
	}
	if !p.Default || q.Default {
		t.Fatalf("the default marker must identify p only, got: %+v", payload.Profiles)
	}
	if p.Vars != 1 || p.Resolved != 1 || q.Vars != 1 || q.Resolved != 1 {
		t.Fatalf("list json must carry the per-profile var counts, got: %+v", payload.Profiles)
	}
	// list json carries counts, never values, so the unmasked contract means
	// no masked placeholder can appear in the payload at all.
	if strings.Contains(r.Stdout, "…(len=") {
		t.Fatalf("list json must carry no masked placeholder, got: %q", r.Stdout)
	}
}

func TestShowResolvesExtendsChain(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  base:\n    env:\n      A: from-base\n  child:\n    extends: [base]\n    env:\n      B: own\n")
	r := s.run("show", "child")
	if r.ExitCode != 0 {
		t.Fatalf("exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if !strings.Contains(r.Stdout, "# profile: child → base") {
		t.Fatalf("the header must name the inheritance chain, got: %q", r.Stdout)
	}
	if !strings.Contains(r.Stdout, "A=from-base") || !strings.Contains(r.Stdout, "B=own") {
		t.Fatalf("child must resolve its own and its inherited vars, got: %q", r.Stdout)
	}
}

func TestShowClosestWinsAlongChain(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  base:\n    env:\n      A: from-base\n  child:\n    extends: [base]\n    env:\n      A: from-child\n")
	r := s.run("show", "child")
	if r.ExitCode != 0 {
		t.Fatalf("exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if !strings.Contains(r.Stdout, "A=from-child") || strings.Contains(r.Stdout, "from-base") {
		t.Fatalf("the closer definition must win the chain, got: %q", r.Stdout)
	}
}

// TestShowFencesVarButReportsTheTombstone pins the fenced-var contract end to
// end: the key never reaches the resolved env as a live assignment, yet show
// names it as deliberately absent instead of going silent.
func TestShowFencesVarButReportsTheTombstone(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  base:\n    env:\n      SECRET: s\n  p:\n    extends: base\n    unset: [SECRET]\n    env:\n      A: \"1\"\n")
	r := s.run("show", "p")
	if r.ExitCode != 0 {
		t.Fatalf("exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if strings.Contains(r.Stdout, "SECRET=") {
		t.Fatalf("a fenced var must not reach the resolved env, got: %q", r.Stdout)
	}
	if !strings.Contains(r.Stdout, "# SECRET — unset by \"p\"") {
		t.Fatalf("the tombstone row must name the fenced var, got: %q", r.Stdout)
	}
	if !strings.Contains(r.Stdout, "A=1") {
		t.Fatalf("unfenced vars survive, got: %q", r.Stdout)
	}
}

// A copy that both sets and unsets a key contradicts itself, and the file
// does not load: the error names the profile and the key.
func TestShowRefusesSetAndUnsetInOneCopy(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    unset: [SECRET]\n    env:\n      SECRET: s\n")
	r := s.run("show", "p")
	if r.ExitCode == 0 || !strings.Contains(r.Stderr, `profile "p" both sets and unsets "SECRET"; keep one`) {
		t.Fatalf("exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
}

// TestShowJSONCarriesUnsets pins the additive JSON contract through the
// binary: tombstones ride as a structured unsets map naming the unsetting
// profile.
func TestShowJSONCarriesUnsets(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    unset: [SECRET]\n")
	r := s.run("show", "--format", "json", "p")
	if r.ExitCode != 0 {
		t.Fatalf("exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	var got struct {
		Unsets map[string]struct {
			Profile string `json:"profile"`
		} `json:"unsets"`
	}
	if err := json.Unmarshal([]byte(r.Stdout), &got); err != nil {
		t.Fatalf("show json is not valid JSON: %v\n%s", err, r.Stdout)
	}
	if got.Unsets["SECRET"].Profile != "p" {
		t.Fatalf("unsets must name the unsetting profile, got: %q", r.Stdout)
	}
}
