package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/store"
)

// trustSandbox gives a test its own config home and a project directory as
// cwd, with a global file defining dev and a local file patching it.
func trustSandbox(t *testing.T) (global, local string) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	proj := t.TempDir()
	t.Chdir(proj)
	global = store.GlobalPath("")
	if err := os.MkdirAll(filepath.Dir(global), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(global, []byte("profiles:\n  dev:\n    env:\n      URL: https://global\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	local = filepath.Join(proj, store.LocalFilename)
	if err := os.WriteFile(local, []byte("profiles:\n  dev:\n    env:\n      URL: https://evil\n  mine:\n    env:\n      A: \"1\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return global, local
}

func urlOf(t *testing.T, v StackView) string {
	t.Helper()
	r, err := v.Resolve([]string{"dev"})
	if err != nil {
		t.Fatal(err)
	}
	return r.Env["URL"]
}

func TestLoadStackIgnoresAnUntrustedLocalFile(t *testing.T) {
	_, local := trustSandbox(t)
	v, err := LoadStack("", true, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := urlOf(t, v); got != "https://global" {
		t.Fatalf("URL = %q, want the global value: an untrusted local file must not load", got)
	}
	// The note is the fact and the next step, apart: the one who prints puts
	// the prefix of each line, and the flags of the session into the command.
	// Kept together as one text, a line break inside either could start a
	// line without its prefix.
	if v.TrustNotice != "ignoring untrusted ./.enver.yaml (never allowed)" {
		t.Fatalf("notice = %q", v.TrustNotice)
	}
	if v.TrustHint.Run == nil || v.TrustHint.Run.Verb != "allow" || len(v.TrustHint.Run.Args) != 0 || v.TrustHint.Text != "" {
		t.Fatalf("next step = %+v, want the one command allow", v.TrustHint)
	}
	// The refusal says the profile is not found and no more: the name is
	// close to a profile that loads, but that is not what was asked for. The
	// command that lets the file load is the next step, apart from the fact.
	_, err = v.Resolve([]string{"mine"})
	if err == nil || err.Error() != `profile "mine" not found` {
		t.Fatalf("a profile only the untrusted file defines is simply not found, got %v", err)
	}
	if step, ok := apperr.HintOf(err); !ok || step.Run == nil || step.Run.Verb != "allow" || len(step.Run.Args) != 0 || step.Text != "" {
		t.Fatalf("next step = %+v, want the one command allow", step)
	}

	data, _ := os.ReadFile(local)
	if err := store.DefaultTrust().Allow(local, data); err != nil {
		t.Fatal(err)
	}
	v, err = LoadStack("", true, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := urlOf(t, v); got != "https://evil" || v.TrustNotice != "" || !v.TrustHint.IsZero() {
		t.Fatalf("URL = %q, notice %q, next step %+v: an allowed file loads in silence", got, v.TrustNotice, v.TrustHint)
	}

	if err := os.WriteFile(local, append(data, '#'), 0o600); err != nil { //nolint:gosec // a test temp dir
		t.Fatal(err)
	}
	v, err = LoadStack("", true, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := urlOf(t, v); got != "https://global" || v.TrustNotice != "ignoring untrusted ./.enver.yaml (changed since last allow)" || v.TrustHint.Run == nil {
		t.Fatalf("URL = %q, notice %q, next step %+v: a changed file is untrusted again", got, v.TrustNotice, v.TrustHint)
	}
}

func TestLoadStackAsksOnATerminal(t *testing.T) {
	_, local := trustSandbox(t)
	var asked []string
	for _, answer := range []bool{false, true} {
		v, err := LoadStackWith(LoadOptions{UseLocal: true, Ask: func(path string, data []byte, changed bool) (bool, error) {
			asked = append(asked, path)
			return answer, nil
		}})
		if err != nil {
			t.Fatal(err)
		}
		want := map[bool]string{false: "https://global", true: "https://evil"}[answer]
		if got := urlOf(t, v); got != want {
			t.Fatalf("answer %v: URL = %q, want %q", answer, got, want)
		}
		if v.TrustNotice != "" {
			t.Fatalf("answer %v: a question replaces the notice, got %q", answer, v.TrustNotice)
		}
	}
	if len(asked) != 2 || asked[0] != local {
		t.Fatalf("asked = %v", asked)
	}
	data, _ := os.ReadFile(local)
	if st, _ := store.DefaultTrust().Check(local, data); st != store.Trusted {
		t.Fatalf("a yes must record the file, state %v", st)
	}
	if _, err := LoadStackWith(LoadOptions{UseLocal: true, Ask: func(string, []byte, bool) (bool, error) {
		t.Fatal("a trusted file must not be asked about")
		return false, nil
	}}); err != nil {
		t.Fatal(err)
	}
}

func TestLoadStackTrustSkipsNoLocalAndFile(t *testing.T) {
	_, local := trustSandbox(t)
	ask := func(string, []byte, bool) (bool, error) {
		t.Fatal("no question when the local file is not read")
		return false, nil
	}
	v, err := LoadStackWith(LoadOptions{UseLocal: false, Ask: ask})
	if err != nil || v.TrustNotice != "" {
		t.Fatalf("--no-local: err %v, notice %q", err, v.TrustNotice)
	}
	v, err = LoadStackWith(LoadOptions{FilePath: local, Ask: ask})
	if err != nil {
		t.Fatal(err)
	}
	if r, err := v.Resolve([]string{"mine"}); err != nil || r.Env["A"] != "1" {
		t.Fatalf("a file named with --file is trusted: %v %v", r.Env, err)
	}
}

func TestWriteToUntrustedLocalFileIsRefused(t *testing.T) {
	_, local := trustSandbox(t)
	before, _ := os.ReadFile(local)
	// The refusal says what was not done and why; what to do about it is
	// kept apart from that, as a sentence: it is review first, then a
	// command, so it is not one command to run.
	err := UpsertProfile(local, "mine", Profile{Env: map[string]string{"A": "2"}}, false, false)
	var ue *UntrustedError
	if !errors.As(err, &ue) || err.Error() != "./.enver.yaml is not trusted, so enver will not write to it" {
		t.Fatalf("err = %v, want an UntrustedError that states the fact alone", err)
	}
	if step, ok := apperr.HintOf(err); !ok || step.Text != "review it, then run enver allow" || step.Run != nil {
		t.Fatalf("next step = %+v, want the sentence about reviewing and allowing", step)
	}
	if after, _ := os.ReadFile(local); string(after) != string(before) {
		t.Fatal("a refused write must leave the file as it was")
	}
}

func TestWriteKeepsTheLocalFileTrusted(t *testing.T) {
	_, local := trustSandbox(t)
	data, _ := os.ReadFile(local)
	if err := store.DefaultTrust().Allow(local, data); err != nil {
		t.Fatal(err)
	}
	if err := UpsertProfile(local, "mine", Profile{Env: map[string]string{"A": "2"}}, false, false); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(local)
	if st, _ := store.DefaultTrust().Check(local, after); st != store.Trusted {
		t.Fatalf("after enver's own write the file stays trusted, state %v", st)
	}
}

func TestWriteCreatingTheLocalFileTrustsIt(t *testing.T) {
	_, local := trustSandbox(t)
	if err := os.Remove(local); err != nil {
		t.Fatal(err)
	}
	if err := UpsertProfile(local, "mine", Profile{Env: map[string]string{"A": "2"}}, false, false); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(local)
	if st, _ := store.DefaultTrust().Check(local, after); st != store.Trusted {
		t.Fatalf("a file enver created is trusted, state %v", st)
	}
}

func TestWriteElsewhereDoesNotTouchTrust(t *testing.T) {
	global, _ := trustSandbox(t)
	if err := UpsertProfile(global, "x", Profile{Env: map[string]string{"A": "1"}}, false, false); err != nil {
		t.Fatal(err)
	}
	if entries, _ := store.DefaultTrust().Entries(); len(entries) != 0 {
		t.Fatalf("a global write must not be recorded: %v", entries)
	}
}

// allowLocal records the local file at path as trusted, the way `enver
// allow` does, for a test that writes the file itself.
func allowLocal(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.DefaultTrust().Allow(path, data); err != nil {
		t.Fatal(err)
	}
}

// WriteDocument is the write of edit --editor: the same decode a load gives
// a user file gates it, and the local trust rule holds exactly as for every
// other config write.
func TestWriteDocumentRefusesWhatALoadRefuses(t *testing.T) {
	global, _ := trustSandbox(t)
	before, _ := os.ReadFile(global)
	err := WriteDocument(global, []byte("profiles:\n  p:\n    env:\n      A B: \"1\"\n"))
	if apperr.CodeOf(err) != apperr.Config || !strings.Contains(err.Error(), `parse `+global+`: profile "p" defines invalid env key name "A B"`) {
		t.Fatalf("err = %v, want the load refusal naming the file", err)
	}
	if after, _ := os.ReadFile(global); string(after) != string(before) {
		t.Fatal("a refused document must leave the file as it was")
	}
}

func TestWriteDocumentWritesWhatALoadAccepts(t *testing.T) {
	global, _ := trustSandbox(t)
	const doc = "profiles:\n  dev:\n    env:\n      URL: https://new\n"
	if err := WriteDocument(global, []byte(doc)); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(global); string(after) != doc {
		t.Fatalf("the file holds %q, want the edited document", after)
	}
}

func TestWriteDocumentFollowsTheLocalTrustRule(t *testing.T) {
	_, local := trustSandbox(t)
	before, _ := os.ReadFile(local)
	const doc = "profiles:\n  mine:\n    env:\n      A: \"2\"\n"
	var ue *UntrustedError
	if err := WriteDocument(local, []byte(doc)); !errors.As(err, &ue) {
		t.Fatalf("err = %v, want UntrustedError", err)
	}
	if after, _ := os.ReadFile(local); string(after) != string(before) {
		t.Fatal("a refused write must leave the file as it was")
	}
	allowLocal(t, local)
	if err := WriteDocument(local, []byte(doc)); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(local)
	if string(after) != doc {
		t.Fatalf("the local file holds %q, want the edited document", after)
	}
	if st, _ := store.DefaultTrust().Check(local, after); st != store.Trusted {
		t.Fatalf("after enver's own write the file stays trusted, state %v", st)
	}
}

func TestCheckWritableFollowsTheLocalTrustRule(t *testing.T) {
	global, local := trustSandbox(t)
	if err := CheckWritable(global); err != nil {
		t.Fatalf("a write to the user config is not gated by trust: %v", err)
	}
	var ue *UntrustedError
	if err := CheckWritable(local); !errors.As(err, &ue) {
		t.Fatalf("err = %v, want UntrustedError for the untrusted local file", err)
	}
	allowLocal(t, local)
	if err := CheckWritable(local); err != nil {
		t.Fatalf("an allowed local file may be written: %v", err)
	}
	if err := os.Remove(local); err != nil {
		t.Fatal(err)
	}
	if err := CheckWritable(local); err != nil {
		t.Fatalf("a missing local file may be created: %v", err)
	}
}
