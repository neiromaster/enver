package e2e

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestImportRejectsSharedUnsetSource(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p: {unset: &list [~A, B]}\n  q: {unset: *list}\n")
	before := s.readLocal()
	s.writeFile(filepath.Join(s.project, "in.env"), "A=one\n")
	if r := s.run("import", "in.env", "p"); r.ExitCode == 0 || !strings.Contains(r.Stderr, "shared unset") || before != s.readLocal() {
		t.Fatal("expected shared unset error without changing the file")
	}
}

func TestImportLiftsMarkedFence(t *testing.T) {
	for _, tc := range []struct{ name, field, keep string }{
		{"marked", "unset:\n      - ~A\n      - B # keep this", "- B # keep this"},
		{"plain", "unset:\n      - A\n      - B # keep this", "- B # keep this"},
		{"scalar", "unset: ~A", ""},
		{"binary", "unset: [!!binary QQ==, B]", "unset: [B]"},
		{"absent", "env: {}", ""},
		{"case", "unset: ~a", "unset: ~a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSandbox(t)
			s.writeLocal("profiles:\n  p:\n    " + tc.field + "\n")
			s.writeFile(filepath.Join(s.project, "in.env"), "A=one\n")
			if r := s.run("import", "in.env", "p"); r.ExitCode != 0 {
				t.Fatalf("import exit = %d", r.ExitCode)
			}
			shown := s.run("show", "p", "-k", "A")
			if shown.ExitCode != 0 || !strings.Contains(shown.Stdout, "A=one") {
				t.Fatalf("imported A not visible on reload (exit %d)", shown.ExitCode)
			}
			got := s.readLocal()
			if tc.keep == "" || (tc.name == "case" && runtime.GOOS == "windows") {
				if strings.Contains(got, "unset:") {
					t.Fatal("unexpected unset after import")
				}
			} else if !strings.Contains(got, tc.keep) {
				t.Fatal("unrelated unset or comment lost")
			}
		})
	}
}

// TestImportRefusesANewKeyOnAChainThatCannotBeWalked pins the protection an
// import shares with every other write: when the extends chain of the profile
// cannot be walked — a parent no layer holds, or a loop — nothing can say
// whether a new key comes from a parent, where it may be stored sealed. So a
// new key is refused with the configuration code, before anything is written.
// The refusal has the two lines every refusal with a next step has: the fact,
// then the repair of the chain. The repair is not one command — the parent
// may be a name to correct, a record to pull or one to drop — so it is a
// sentence, and it does not borrow the step about the missing profile itself.
func TestImportRefusesANewKeyOnAChainThatCannotBeWalked(t *testing.T) {
	cases := []struct {
		name    string
		profile string
		fact    string
	}{
		{
			name:    "a parent no layer holds",
			profile: "profiles:\n  app:\n    extends: missing-parent\n    env:\n      A: \"1\"\n",
			fact:    `cannot set B, NEW in app: its extends chain cannot be walked (profile "missing-parent" not found)`,
		},
		{
			name:    "a profile that extends itself",
			profile: "profiles:\n  app:\n    extends: app\n    env:\n      A: \"1\"\n",
			fact:    `cannot set B, NEW in app: its extends chain cannot be walked (extends cycle: app -> app)`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newSandbox(t)
			s.writeLocal(c.profile)
			s.writeFile(filepath.Join(s.project, "in.env"), "B=from-import\nNEW=1\n")
			before := s.readLocal()

			r := s.run("import", "in.env", "app")

			if r.ExitCode != 3 {
				t.Fatalf("exit = %d, stderr: %s", r.ExitCode, r.Stderr)
			}
			want := "enver: " + c.fact + "\n  hint: fix the extends chain of the profile, then set the key\n"
			if r.Stderr != want {
				t.Fatalf("stderr = %q, want %q", r.Stderr, want)
			}
			if r.Stdout != "" {
				t.Fatalf("a refused import prints no summary, got: %q", r.Stdout)
			}
			if got := s.readLocal(); got != before {
				t.Fatalf("the refused import changed the file:\n%s", got)
			}
		})
	}
}

// TestImportKeepsWritingTheKeysAProfileAlreadyHolds: the refusal is about a
// new key, whose origin nothing can tell. A key the profile already holds
// says what it is by its own entry, so importing it again on a chain that
// cannot be walked is still allowed.
func TestImportKeepsWritingTheKeysAProfileAlreadyHolds(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  app:\n    extends: missing-parent\n    env:\n      A: \"1\"\n")
	s.writeFile(filepath.Join(s.project, "in.env"), "A=9\n")

	r := s.run("import", "in.env", "app")

	if r.ExitCode != 0 {
		t.Fatalf("exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if !strings.Contains(r.Stdout, "~ A = 9") {
		t.Fatalf("the summary must name the overridden key, got: %q", r.Stdout)
	}
	if got := s.readLocal(); !strings.Contains(got, `A: "9"`) {
		t.Fatalf("the existing key must be written, got:\n%s", got)
	}
}

// TestImportRefusesANewKeyBeforeAskingToReplace: on a chain that cannot be
// walked the refusal comes before the --replace confirmation, so a terminal
// session is never asked to approve a write that is refused anyway. --force
// does not get past it either: it skips a question, not a refusal.
func TestImportRefusesANewKeyBeforeAskingToReplace(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  app:\n    extends: missing-parent\n    env:\n      A: \"1\"\n")
	s.writeFile(filepath.Join(s.project, "in.env"), "B=from-import\n")
	before := s.readLocal()

	r := s.run("import", "--replace", "--force", "in.env", "app")

	if r.ExitCode != 3 || !strings.Contains(r.Stderr, "cannot set B in app") {
		t.Fatalf("exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if got := s.readLocal(); got != before {
		t.Fatalf("the refused import changed the file:\n%s", got)
	}
}

// TestImportNotesALiftedFenceAfterThePlaintextNotice pins where the note of a
// lifted fence stands and what it says: after the plaintext notice, once per
// fence the import lifted, in the order of the profile's unset list.
func TestImportNotesALiftedFenceAfterThePlaintextNotice(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n" +
		"  base:\n    env:\n      X: \"x\"\n      Y: \"y\"\n" +
		"  app:\n    extends: base\n    unset: [Y, X]\n    env:\n      A: \"1\"\n")
	s.writeFile(filepath.Join(s.project, "in.env"), "X=1\nY=2\n")

	r := s.run("import", "in.env", "app")

	if r.ExitCode != 0 {
		t.Fatalf("exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	const notice = "or seal the whole profile with enver encrypt app --all.\n"
	at := strings.Index(r.Stdout, notice)
	if at < 0 {
		t.Fatalf("the summary must carry the plaintext notice, got: %q", r.Stdout)
	}
	rest := r.Stdout[at+len(notice):]
	if want := "  unset Y lifted: a profile cannot both set and unset a key\n  unset X lifted: a profile cannot both set and unset a key\n"; rest != want {
		t.Fatalf("after the notice = %q, want %q", rest, want)
	}
}

// TestImportLiftsOnlyTheFenceOfAnImportedKey: a merge keeps the unset list.
// The key that is imported lifts its own fence, and the summary says so once;
// the fence of a key the import leaves out stays in the file and is not
// named.
func TestImportLiftsOnlyTheFenceOfAnImportedKey(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n" +
		"  base:\n    env:\n      X: \"x\"\n      Y: \"y\"\n" +
		"  app:\n    extends: base\n    unset: [Y, X]\n    env:\n      A: \"1\"\n")
	s.writeFile(filepath.Join(s.project, "in.env"), "X=1\n")

	r := s.run("import", "in.env", "app")

	if r.ExitCode != 0 {
		t.Fatalf("exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	// The note itself holds the word "unset" a second time; whole lines are counted.
	if n := strings.Count(r.Stdout, "\n  unset "); n != 1 || !strings.Contains(r.Stdout, "  unset X lifted: a profile cannot both set and unset a key\n") {
		t.Fatalf("only the fence of the imported key is noted, got %d notes:\n%s", n, r.Stdout)
	}
	// What matters is what the profile does afterwards, not how the file is
	// laid out: X is live and Y is still fenced.
	shown := s.run("show", "app")
	if shown.ExitCode != 0 {
		t.Fatalf("show after the import: exit = %d, stderr: %s", shown.ExitCode, shown.Stderr)
	}
	if !strings.Contains(shown.Stdout, "X=1") || !strings.Contains(shown.Stdout, `Y `) || !strings.Contains(shown.Stdout, `unset by "app"`) {
		t.Fatalf("X must be live and Y still fenced after the import, got:\n%s", shown.Stdout)
	}
}
