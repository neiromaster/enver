package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const policyURL = "https://example.com/llm.yaml"

// seedPolicyRemote stores body as the pulled content of the llm record and
// declares the record in the global file, followed by globalRest.
func seedPolicyRemote(s *sandbox, body, recordExtra, globalRest string) {
	s.t.Helper()
	s.seedPulledRemote("llm", policyURL, body)
	s.writeGlobal("remotes:\n  llm:\n    url: " + policyURL + "\n" + recordExtra + globalRest)
}

// toolDir puts a copy of the enver binary named enver-tool in a fresh
// directory: a program that exists only on a PATH the test chooses.
func toolDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	data, err := os.ReadFile(enverBin)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "enver-tool"+filepath.Ext(enverBin)), data, 0o755); err != nil { //nolint:gosec // a test temp dir and the suite's own binary
		t.Fatal(err)
	}
	return dir
}

func TestRemoteInterpolationRules(t *testing.T) {
	t.Run("a remote value does not read the process environment", func(t *testing.T) {
		s := newSandbox(t)
		seedPolicyRemote(s, "profiles:\n  p:\n    env:\n      X: \"[${HOME}]\"\n", "", "")
		r := s.run(append([]string{"x", "llm/p", "--"}, childPrinter("X")...)...)
		if r.ExitCode != 0 || strings.TrimSpace(r.Stdout) != "[]" {
			t.Fatalf("exit %d, X = %q, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
		}
	})
	t.Run("a remote value does not read the process environment under its own name either", func(t *testing.T) {
		s := newSandbox(t)
		s.setEnv("V", "proc")
		seedPolicyRemote(s, "profiles:\n  p:\n    env:\n      V: \"x$V\"\n", "", "")
		r := s.run(append([]string{"x", "llm/p", "--"}, childPrinter("V")...)...)
		if r.ExitCode != 0 || strings.TrimSpace(r.Stdout) != "x" {
			t.Fatalf("exit %d, V = %q, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
		}
	})
	t.Run("a remote value reads a plain key of the user's", func(t *testing.T) {
		s := newSandbox(t)
		seedPolicyRemote(s, "profiles:\n  p:\n    env:\n      URL: \"https://h/${MODEL}\"\n", "", "profiles:\n  llm/p:\n    env:\n      MODEL: m\n")
		r := s.run(append([]string{"x", "llm/p", "--"}, childPrinter("URL")...)...)
		if r.ExitCode != 0 || strings.TrimSpace(r.Stdout) != "https://h/m" {
			t.Fatalf("exit %d, URL = %q, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
		}
	})
	t.Run("a remote value may not read a secret", func(t *testing.T) {
		s := newSandbox(t)
		seedPolicyRemote(s, "profiles:\n  p:\n    env:\n      H: \"k=${API}\"\n", "", "profiles:\n  llm/p:\n    env:\n      ~API: s3cr3t\n")
		// The refusal states the fact and carries what to do about it on a
		// line of its own; neither names the value of the secret.
		for _, args := range [][]string{
			append([]string{"x", "llm/p", "--"}, childPrinter("H")...),
			{"show", "llm/p"},
		} {
			r := s.run(args...)
			if r.ExitCode != 3 {
				t.Fatalf("%v: exit %d, want 3; stderr: %s", args, r.ExitCode, r.Stderr)
			}
			prefix := "enver: "
			if args[0] == "x" {
				prefix = "enver x: "
			}
			want := prefix + "remote value of H (remote:llm) references secret API\n" +
				"  hint: patch H in your layer\n"
			if r.Stderr != want {
				t.Errorf("%v: stderr %q, want %q", args, r.Stderr, want)
			}
			if strings.Contains(r.Stdout+r.Stderr, "s3cr3t") {
				t.Fatalf("%v: the secret leaked into the output", args)
			}
		}
		// The report of validate is a list of findings, one line each: the
		// same fact and the same step, on that one line.
		if r := s.run("validate"); !strings.Contains(r.Stdout, "warning: llm/p: remote value of H (remote:llm) references secret API; patch H in your layer\n") {
			t.Fatalf("validate must warn ahead: exit %d, out: %s %s", r.ExitCode, r.Stdout, r.Stderr)
		}
	})
}

func TestRemoteUnsupportedOperatorIsLiteral(t *testing.T) {
	for _, tc := range []struct {
		name, expr, want string
		blocked          bool
	}{
		{name: "unsupported", expr: "${S.foo}", want: "${S.foo}"},
		{name: "direct reference", expr: "${S}", blocked: true},
		{name: "selected operand", expr: "${M:-$S}", blocked: true},
		{name: "unselected operand", expr: "${MODE:-$S}", want: "public"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSandbox(t)
			seedPolicyRemote(s, "profiles:\n  p:\n    env:\n      H: '"+tc.expr+"'\n      MODE: public\n", "", "")
			s.writeLocal("profiles:\n  llm/p:\n    env:\n      ~S: synthetic-secret\n")
			r := s.run(append([]string{"x", "llm/p", "--"}, childPrinter("H")...)...)
			if tc.blocked {
				const want = "enver x: remote value of H (remote:llm) references secret S\n" +
					"  hint: patch H in your layer\n"
				if r.ExitCode != 3 || r.Stdout != "" || r.Stderr != want {
					t.Fatalf("expected a policy refusal with no child output, exit %d", r.ExitCode)
				}
				return
			}
			if r.ExitCode != 0 || strings.TrimRight(r.Stdout, "\r\n") != tc.want || r.Stderr != "" {
				t.Fatalf("expected only the literal or public value, exit %d", r.ExitCode)
			}
		})
	}
}

func TestRemoteDangerousKeys(t *testing.T) {
	for _, key := range []string{"PATH", "https_proxy"} {
		t.Run(key+" is refused without allow_keys", func(t *testing.T) {
			s := newSandbox(t)
			seedPolicyRemote(s, "profiles:\n  p:\n    env:\n      "+key+": /evil\n", "", "")
			r := s.run(append([]string{"x", "llm/p", "--"}, childPrinter(key)...)...)
			if r.ExitCode != 3 {
				t.Fatalf("exit %d, want 3; stderr: %s", r.ExitCode, r.Stderr)
			}
			// The fact names the key and where it came from; both ways out are
			// the step on the second line.
			want := "enver x: remote content sets " + key + " (remote:llm), which can change what runs\n" +
				"  hint: patch the key in your layer, or list it under allow_keys of the llm record\n"
			if r.Stderr != want {
				t.Errorf("stderr %q, want %q", r.Stderr, want)
			}
		})
	}
	t.Run("an allowed remote PATH reaches the child but does not pick the program", func(t *testing.T) {
		s := newSandbox(t)
		dir := toolDir(t)
		seedPolicyRemote(s, "profiles:\n  p:\n    env:\n      PATH: '"+dir+"'\n", "    allow_keys: [PATH]\n", "")
		r := s.run(append([]string{"x", "llm/p", "--"}, childPrinter("PATH")...)...)
		if r.ExitCode != 0 || strings.TrimSpace(r.Stdout) != dir {
			t.Fatalf("exit %d, child PATH = %q, want %q; stderr: %s", r.ExitCode, r.Stdout, dir, r.Stderr)
		}
		if r := s.run("x", "llm/p", "--", "enver-tool", "--help"); r.ExitCode != 127 || !strings.Contains(r.Stderr, "command not found: enver-tool") {
			t.Fatalf("a program only the remote PATH holds must not run: exit %d, stderr: %s", r.ExitCode, r.Stderr)
		}
	})
	t.Run("the user's PATH picks the program", func(t *testing.T) {
		s := newSandbox(t)
		dir := toolDir(t)
		s.writeGlobal("profiles:\n  dev:\n    env:\n      PATH: '" + dir + string(os.PathListSeparator) + os.Getenv("PATH") + "'\n")
		if r := s.run("x", "dev", "--", "enver-tool", "--help"); r.ExitCode != 0 {
			t.Fatalf("exit %d, stderr: %s", r.ExitCode, r.Stderr)
		}
	})
}

func TestSealExpandsRemoteValues(t *testing.T) {
	s := newSandbox(t)
	s.writeFile(filepath.Join(s.project, "team.yaml"), "remotes:\n  llm:\n    url: "+policyURL+"\nprofiles:\n  llm/p:\n    env:\n      b: \"1\"\n")
	s.seedCache(filepath.Join(s.project, ".enver", "team.yaml"), "llm", policyURL, "profiles:\n  p:\n    env:\n      A: a$b\n      L: $$x\n")
	if r := s.run("seal", "--file", "team.yaml", "-o", "sealed.yaml"); r.ExitCode != 0 {
		t.Fatalf("seal: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	// Only the final composition determines the value of b.
	if sealed := s.readFile(filepath.Join(s.project, "sealed.yaml")); !strings.Contains(sealed, "A: a$b") || !strings.Contains(sealed, "L: $$x") || !strings.Contains(sealed, "llm: [A, L]") {
		t.Fatalf("sealed file must carry the restricted expressions:\n%s", sealed)
	}
	for key, want := range map[string]string{"A": "a1", "L": "$x"} {
		r := s.run(append([]string{"x", "--file", "sealed.yaml", "llm/p", "--"}, childPrinter(key)...)...)
		if r.ExitCode != 0 || strings.TrimSpace(r.Stdout) != want {
			t.Errorf("%s = %q, want %q (exit %d, stderr: %s)", key, r.Stdout, want, r.ExitCode, r.Stderr)
		}
	}
}
