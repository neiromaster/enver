package e2e

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/crypto"
)

// The check of a file refuses ciphertext this build cannot read. The refusal
// is the fact alone; what to do about it is a typed step, and each command
// prints the two in its own shape: validate keeps its report one line per
// finding, with the step after the fact, and pull keeps its refusal to one
// line, the same way.

// gateEraStep is what the author of a file is told to do about a value this
// build cannot read: no release both reads an old format and writes the
// current one, so it is two steps, a sentence rather than a command.
const gateEraStep = "run enver decrypt with a release that reads that format, then enver encrypt with this build"

// gateEraFile is an unmarked file whose one profile holds a retired value.
const gateEraFile = "profiles:\n  a:\n    env:\n      TOKEN: " + retiredPass + "\n"

// gateEraLine is the report line of that file: the path as given, the
// severity, the fact, then the step.
const gateEraLine = "f.yaml: error: a/TOKEN carries enc:v3:, which this enver build cannot read; " + gateEraStep

// gateMixFile is content mixing a retired value with one this build reads.
// The sealed value is made without a key: the check never decrypts, so the
// value only has to be well-formed.
func gateMixFile(t *testing.T) string {
	t.Helper()
	sealed, err := crypto.EncryptValue("secret", "K", make([]byte, 32), make([]byte, crypto.SaltSize), crypto.CurrentParams)
	if err != nil {
		t.Fatalf("seal a value of the current format: %v", err)
	}
	return "profiles:\n  a:\n    env:\n      TOKEN: " + retiredPass + "\n      API_KEY: " + sealed + "\n"
}

// TestValidateFileStatesTheEraStepAfterTheFact: the report of a named file
// states the fact and its step on the one line of the finding. The step is a
// sentence, so it prints as written: no backquotes around its commands.
func TestValidateFileStatesTheEraStepAfterTheFact(t *testing.T) {
	s := newSandbox(t)
	s.writeFile(filepath.Join(s.project, "f.yaml"), gateEraFile)
	r := s.run("validate", "f.yaml")
	if r.ExitCode != 3 || r.Stdout != gateEraLine+"\n" || r.Stderr != "enver: 1 of 1 files failed\n" {
		t.Fatalf("validate: exit %d\nstdout:\n%s\nstderr:\n%s", r.ExitCode, r.Stdout, r.Stderr)
	}
}

// TestValidateFileEraStepNamesNoFlagsOfTheSession: a sentence explains the
// order of actions rather than giving a ready line, so it repeats none of the
// flags the run was started with.
func TestValidateFileEraStepNamesNoFlagsOfTheSession(t *testing.T) {
	s := newSandbox(t)
	path := filepath.Join(s.project, "f.yaml")
	s.writeFile(path, gateEraFile)
	r := s.run("--chdir", s.project, "validate", path)
	if r.ExitCode != 3 {
		t.Fatalf("validate: exit %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if want := path + ": error: a/TOKEN carries enc:v3:, which this enver build cannot read; " + gateEraStep + "\n"; r.Stdout != want {
		t.Fatalf("the step must print as written, with no flags of the session:\nstdout:\n%s\nwant:\n%s", r.Stdout, want)
	}
	if strings.Contains(strings.TrimPrefix(r.Stdout, path+": "), "--chdir") {
		t.Fatalf("a sentence step repeats no flags of the session:\n%s", r.Stdout)
	}
}

// TestValidateMarkedFileKeepsTheEraRuleInsideTheLine: a file marked for
// publication is judged as the remote content a pull fetches, and a pull
// prints this refusal on one line. The report of the marked file says the
// same: the rule about what remote content must carry is no step, and nothing
// follows it on a line of its own.
func TestValidateMarkedFileKeepsTheEraRuleInsideTheLine(t *testing.T) {
	s := newSandbox(t)
	s.writeFile(filepath.Join(s.project, "p.yaml"), "publish: true\n"+gateEraFile)
	r := s.run("validate", "p.yaml")
	want := "p.yaml: error: a/TOKEN carries enc:v3:, which this enver build cannot read; remote content must carry enc:v4 values\n"
	if r.ExitCode != 3 || r.Stdout != want || r.Stderr != "enver: 1 of 1 files failed\n" {
		t.Fatalf("validate: exit %d\nstdout:\n%s\nstderr:\n%s", r.ExitCode, r.Stdout, r.Stderr)
	}
}

// TestValidateFileStatesTheMixStepAfterTheFact: a file mixing a retired value
// with one this build reads is one finding too, its step after its fact.
func TestValidateFileStatesTheMixStepAfterTheFact(t *testing.T) {
	s := newSandbox(t)
	s.writeFile(filepath.Join(s.project, "f.yaml"), gateMixFile(t))
	r := s.run("validate", "f.yaml")
	want := "f.yaml: error: mixes ciphertext eras: a/TOKEN carries enc:v3: beside encrypted values this build reads; re-encrypt every value with this enver build\n"
	if r.ExitCode != 3 || r.Stdout != want || r.Stderr != "enver: 1 of 1 files failed\n" {
		t.Fatalf("validate: exit %d\nstdout:\n%s\nstderr:\n%s", r.ExitCode, r.Stdout, r.Stderr)
	}
}

// TestRemoteAddRefusesRetiredValuesOnOneLine: content in a format this build
// cannot read is refused on one line of stderr — the fact, then the rule
// about remote content, which is no step and starts no second line — with
// nothing on stdout and the remote's code.
func TestRemoteAddRefusesRetiredValuesOnOneLine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake repository's certificate is trusted through SSL_CERT_FILE, which Go reads on Unix only")
	}
	s := newSandbox(t)
	srv := serveRepo(t, s, gateEraFile)
	r := s.run("remote", "add", srv.URL+"/llm.yaml", "--as", "llm", "--allow-private")
	want := "enver: remote \"llm\": a/TOKEN carries enc:v3:, which this enver build cannot read; remote content must carry enc:v4 values\n"
	if r.ExitCode != 5 || r.Stdout != "" || r.Stderr != want {
		t.Fatalf("pull: exit %d\nstdout:\n%s\nstderr:\n%s", r.ExitCode, r.Stdout, r.Stderr)
	}
}

// TestRemoteAddRefusesMixedErasOnOneLine: content mixing a retired value with one
// this build reads is refused on one line as well: the fact, then the step
// that fixes it, and no line of its own for the step.
func TestRemoteAddRefusesMixedErasOnOneLine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake repository's certificate is trusted through SSL_CERT_FILE, which Go reads on Unix only")
	}
	s := newSandbox(t)
	srv := serveRepo(t, s, gateMixFile(t))
	r := s.run("remote", "add", srv.URL+"/llm.yaml", "--as", "llm", "--allow-private")
	want := "enver: remote \"llm\": mixes ciphertext eras: a/TOKEN carries enc:v3: beside encrypted values this build reads; re-encrypt every value with this enver build\n"
	if r.ExitCode != 5 || r.Stdout != "" || r.Stderr != want {
		t.Fatalf("pull: exit %d\nstdout:\n%s\nstderr:\n%s", r.ExitCode, r.Stdout, r.Stderr)
	}
}
