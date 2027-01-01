package config

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/resolve"
	"github.com/neiromaster/enver/internal/store"
)

func TestValidateFindsDanglingAndCycle(t *testing.T) {
	cfg := Config{Profiles: map[string]Profile{
		"ok":     {Extends: Extends{"base"}},
		"base":   {Env: map[string]string{"K": "v"}},
		"dangle": {Extends: Extends{"ghost"}},
		"a":      {Extends: Extends{"b"}},
		"b":      {Extends: Extends{"a"}},
		"empty":  {},
	}}
	kinds := map[string]IssueKind{}
	for _, is := range Validate(cfg) {
		kinds[is.Profile] = is.Kind
	}
	if kinds["dangle"] != "dangling-extends" {
		t.Errorf("dangle = %q, want dangling-extends", kinds["dangle"])
	}
	if kinds["a"] != "cycle" {
		t.Errorf("a = %q, want cycle", kinds["a"])
	}
	if kinds["empty"] != "empty" {
		t.Errorf("empty = %q, want empty", kinds["empty"])
	}
	if _, bad := kinds["ok"]; bad {
		t.Error("healthy profile reported an issue")
	}
}

func TestValidateSeverityExit(t *testing.T) {
	cfg := Config{Profiles: map[string]Profile{"x": {Extends: Extends{"ghost"}}}}
	hasErr := false
	for _, is := range Validate(cfg) {
		if is.Severity == "error" {
			hasErr = true
		}
	}
	if !hasErr {
		t.Error("dangling extends should be an error severity")
	}
}

func TestValidateDeepDanglingNotLabeledCycle(t *testing.T) {
	// a -> b -> ghost ; b's dangling ref to ghost is the real issue.
	cfg := Config{Profiles: map[string]Profile{
		"a": {Extends: Extends{"b"}},
		"b": {Extends: Extends{"ghost"}},
	}}
	got := map[string]IssueKind{}
	for _, is := range Validate(cfg) {
		got[is.Profile] = is.Kind
	}
	if got["b"] != "dangling-extends" {
		t.Errorf("b = %q, want dangling-extends", got["b"])
	}
	if got["a"] == "cycle" {
		t.Error("a mislabeled as cycle (deep dangling should not be)")
	}
}

func TestValidateGlobalReportsMalformedFile(t *testing.T) {
	globalPath := filepath.Join(t.TempDir(), "global.yaml")
	if err := os.WriteFile(globalPath, []byte("a: 'unterminated\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateGlobal(globalPath); err == nil {
		t.Fatal("ValidateGlobal swallowed a parse error and reported the file valid")
	}
}

// TestValidatePlaintextSecret pins the marked-but-unencrypted warning: the mark
// promises encryption at rest, so a plaintext value under it is a health
// finding — a warning, never an error, because the config still works.
func TestValidatePlaintextSecret(t *testing.T) {
	plain := Config{Profiles: map[string]Profile{
		"p": {
			Env:    map[string]string{"PROJECT_PATH": "/home/anna"},
			Marked: map[string]bool{"PROJECT_PATH": true},
		},
	}}
	issues := Validate(plain)
	if len(issues) != 1 {
		t.Fatalf("issues = %+v, want exactly one plaintext-secret warning", issues)
	}
	got := issues[0]
	if got.Kind != KindPlaintextSecret || got.Severity != SeverityWarning || got.Target != "PROJECT_PATH" {
		t.Fatalf("issue = %+v, want a plaintext-secret warning for PROJECT_PATH", got)
	}
	if want := `p: "PROJECT_PATH" is marked secret but stored in plaintext`; got.String() != want {
		t.Errorf("issue text = %q, want %q", got.String(), want)
	}

	enc, err := crypto.EncryptValue("/home/anna", "K", make([]byte, 32), []byte("0123456789abcdef"), crypto.CurrentParams)
	if err != nil {
		t.Fatal(err)
	}
	encrypted := Config{Profiles: map[string]Profile{
		"p": {
			Env:    map[string]string{"PROJECT_PATH": enc},
			Marked: map[string]bool{"PROJECT_PATH": true},
		},
	}}
	for _, is := range Validate(encrypted) {
		if is.Kind == KindPlaintextSecret {
			t.Fatalf("encrypted secret flagged as plaintext: %+v", is)
		}
		if is.Severity == SeverityError {
			t.Fatalf("a marked profile must not raise errors: %+v", is)
		}
	}
}

func TestValidateOwnPlaintextURLCredential(t *testing.T) {
	cfg := Config{Profiles: map[string]Profile{
		"work": {Env: map[string]string{
			"DATABASE_URL": "postgres://user:pass@db.internal:5432/app",
			"API_BASE_URL": "https://api.example.com/v1",
		}},
	}}
	issues := ValidateOwn(cfg)
	if len(issues) != 1 {
		t.Fatalf("issues = %+v, want exactly the URL credential", issues)
	}
	got := issues[0]
	if got.Kind != KindPlaintextSecret || got.Severity != SeverityWarning || got.Target != "DATABASE_URL" {
		t.Fatalf("issue = %+v, want a plaintext-secret warning for DATABASE_URL", got)
	}
	if want := `work: "DATABASE_URL" embeds URL credentials but is stored in plaintext`; got.String() != want {
		t.Fatalf("issue = %q, want %q", got.String(), want)
	}
	sealed := Config{Profiles: map[string]Profile{
		"work": {Env: map[string]string{"DATABASE_URL": "enc:v4:AAAA"}},
	}}
	for _, is := range ValidateOwn(sealed) {
		if is.Kind == KindPlaintextSecret {
			t.Fatalf("ciphertext flagged as plaintext: %+v", is)
		}
	}
}

func TestValidateGlobalIsolated(t *testing.T) {
	dir := t.TempDir()
	globalPath := filepath.Join(dir, "global.yaml")
	// broken extends dev, but dev is not defined in the global file.
	if err := os.WriteFile(globalPath, []byte("profiles:\n  broken:\n    extends: dev\n    env:\n      A: \"1\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// ValidateGlobal loads the global file alone, so "dev" dangles and the issue
	// is attributed to the global scope.
	issues, err := ValidateGlobal(globalPath)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, is := range issues {
		if is.Profile == "broken" && is.Kind == "dangling-extends" && is.Target == "dev" && is.File == "global" {
			found = true
		}
	}
	if !found {
		t.Fatalf("ValidateGlobal did not flag broken→dev in isolation")
	}

	// Over the merged config — where dev exists (e.g. from a local layer) — the
	// same extends resolves fine and Validate must not flag it.
	merged := Config{Profiles: map[string]Profile{
		"broken": {Extends: Extends{"dev"}, Env: map[string]string{"A": "1"}},
		"dev":    {Env: map[string]string{"X": "2"}},
	}}
	for _, is := range Validate(merged) {
		if is.Profile == "broken" && is.Kind == "dangling-extends" {
			t.Fatalf("merged Validate should not flag broken when dev is present: %v", is)
		}
	}
}

// TestValidateCrossLayerUnsetIsSilent pins the layer rule: a local unset
// stripping a global definition is the documented pattern and draws no
// finding; only one copy that sets and unsets a key is refused.
func TestValidateCrossLayerUnsetIsSilent(t *testing.T) {
	global := Config{Profiles: map[string]Profile{"p": {
		Env: map[string]string{"A": "from-global", "B": "keep"},
	}}}
	local := Config{Profiles: map[string]Profile{"p": {Unset: []string{"A"}}}}
	for _, is := range stackOfConfigs(global, local).Validate() {
		if is.Profile == "p" {
			t.Errorf("cross-layer unset reported as %s, want silence:\n%v", is.Kind, is)
		}
	}

	sameCopy := Config{Profiles: map[string]Profile{"p": {
		Env: map[string]string{"A": "1"}, Unset: []string{"A"},
	}}}
	if !hasIssue(SetAndUnset(sameCopy), KindLayerSemantics) {
		t.Error("one copy that sets and unsets a key must be reported")
	}
}

func TestValidateOwn(t *testing.T) {
	cfg := Config{Profiles: map[string]Profile{
		"empty":  {},
		"plain":  {Env: map[string]string{"K": "v"}},
		"marked": {Env: map[string]string{"S": "x"}, Marked: map[string]bool{"S": true}},
	}}
	kinds := map[string]IssueKind{}
	for _, is := range ValidateOwn(cfg) {
		kinds[is.Profile] = is.Kind
	}
	for p, want := range map[string]IssueKind{"empty": KindEmpty, "marked": KindPlaintextSecret} {
		if kinds[p] != want {
			t.Errorf("%s = %s, want %s", p, kinds[p], want)
		}
	}
	if _, ok := kinds["plain"]; ok {
		t.Error("a healthy profile was reported")
	}
}

func TestIssueReasonMarkedEmpty(t *testing.T) {
	is := Issue{Kind: KindMarkedEmpty, Severity: SeverityWarning}
	if is.Severity != SeverityWarning || is.Reason() != "marked for publication but declares neither profiles nor remotes" {
		t.Fatalf("marked-empty issue = %s / %q", is.Severity, is.Reason())
	}
}

// TestValidateDefaultDangling pins the top-level default as a health finding:
// a default naming no profile breaks every command that falls back to it, so
// it is an error whose text stands alone, with no profile to prefix it.
func TestValidateDefaultDangling(t *testing.T) {
	issues := ValidateDefault(Config{Default: "ghost", Profiles: map[string]Profile{"dev": {}}})
	if len(issues) != 1 {
		t.Fatalf("issues = %+v, want exactly one dangling-default error", issues)
	}
	got := issues[0]
	if got.Kind != KindDanglingDefault || got.Severity != SeverityError || got.Target != "ghost" {
		t.Fatalf("issue = %+v, want a dangling-default error naming ghost", got)
	}
	if want := `default "ghost" names no profile`; got.String() != want {
		t.Errorf("issue text = %q, want %q", got.String(), want)
	}
}

// TestValidateDefaultClean pins the silent cases: no default at all, and a
// default naming a profile the config declares.
func TestValidateDefaultClean(t *testing.T) {
	if got := ValidateDefault(Config{}); got != nil {
		t.Errorf("no default = %+v, want nil", got)
	}
	cfg := Config{Default: "dev", Profiles: map[string]Profile{"dev": {}}}
	if got := ValidateDefault(cfg); got != nil {
		t.Errorf("a default naming a declared profile = %+v, want nil", got)
	}
}

// TestValidateDefaultToleratesDeclaredRecords pins what a named file checked
// offline must not fail on: a default a declared record can still supply is
// legal before the pull, whether the name lands under the record prefix or,
// for a no-prefix record, bare.
func TestValidateDefaultToleratesDeclaredRecords(t *testing.T) {
	prefixed := Config{
		Default: "llm/ollama",
		Remotes: map[string]RemoteRecord{"llm": {URL: "https://example.com/llm.yaml"}},
	}
	if got := ValidateDefault(prefixed); got != nil {
		t.Errorf("a default a declared record projects = %+v, want nil", got)
	}
	bare := Config{
		Default: "bare",
		Remotes: map[string]RemoteRecord{"r": {URL: "https://example.com/r.yaml", NoPrefix: true}},
	}
	if got := ValidateDefault(bare); got != nil {
		t.Errorf("a bare default under a no-prefix record = %+v, want nil", got)
	}
}

// TestValidateIncludesDefault pins the merged view carrying the check:
// config.Validate is what validate's no-files mode calls.
func TestValidateIncludesDefault(t *testing.T) {
	cfg := Config{Default: "ghost", Profiles: map[string]Profile{"dev": {Env: map[string]string{"K": "v"}}}}
	for _, is := range Validate(cfg) {
		if is.Kind == KindDanglingDefault && is.Target == "ghost" && is.Severity == SeverityError {
			return
		}
	}
	t.Fatalf("Validate on a dangling default = %+v, want the dangling-default error", Validate(cfg))
}

func hasIssue(issues []Issue, kind IssueKind) bool {
	for _, is := range issues {
		if is.Kind == kind {
			return true
		}
	}
	return false
}

// TestValidateRemoteDanglingErrors pins the grading every dangling extends gets:
// strict scoping leaves no authorship to grade, because a remote file cannot
// name a parent outside its own namespace, so a reference no profile defines is
// always an error — whoever declared it. The pull hint survives: a parent whose
// prefix is a declared but unpulled record still names the pull that supplies it.
func TestValidateRemoteDanglingErrors(t *testing.T) {
	t.Run("remote-declared profile is an error", func(t *testing.T) {
		cfg := Config{
			Profiles: map[string]Profile{
				"llm/qwen": {Extends: Extends{"base"}, Env: map[string]string{"MODEL": "qwen"}},
			},
		}
		issues := Validate(cfg)
		if len(issues) != 1 {
			t.Fatalf("issues = %+v, want exactly the dangling finding", issues)
		}
		got := issues[0]
		if got.Kind != KindDanglingExtends || got.Target != "base" {
			t.Fatalf("issue = %+v, want dangling-extends on base", got)
		}
		if got.Severity != SeverityError {
			t.Fatalf("severity = %q, want error: no layer can legitimately declare a parent nobody defines", got.Severity)
		}
		if want := `llm/qwen: extends "base" which does not exist`; got.String() != want {
			t.Errorf("issue text = %q, want %q", got.String(), want)
		}
	})

	t.Run("an unpulled provider adds the pull hint", func(t *testing.T) {
		cfg := Config{
			Profiles: map[string]Profile{
				"llm/qwen": {Extends: Extends{"other/base"}},
			},
			Remotes: map[string]RemoteRecord{"other": {URL: "https://example.com/other.yaml"}},
		}
		issues := Validate(cfg)
		if len(issues) != 1 {
			t.Fatalf("issues = %+v, want one dangling error", issues)
		}
		if got := issues[0]; got.Severity != SeverityError {
			t.Errorf("severity = %q, want error", got.Severity)
		}
		// The pull is no longer a word of the text: the finding carries it as
		// its step, apart from the fact, and the shell prints it on a line of
		// its own with the flags of the invocation.
		wantStep(t, issues[0].Step, apperr.Hint{Run: &apperr.Command{Verb: "pull", Args: []string{"other"}}})
	})

	t.Run("a pulled provider adds no pull hint", func(t *testing.T) {
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		rs := store.DefaultRemotes()
		if err := os.MkdirAll(rs.Dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := WriteRemoteContent(rs, "other", []byte("profiles:\n  base:\n    env:\n      K: v\n")); err != nil {
			t.Fatal(err)
		}
		cfg := Config{
			Profiles: map[string]Profile{
				"llm/qwen": {Extends: Extends{"other/base"}},
			},
			Remotes: map[string]RemoteRecord{"other": {URL: "https://example.com/other.yaml"}},
		}
		issues := Validate(cfg)
		if len(issues) != 1 {
			t.Fatalf("issues = %+v, want one dangling error", issues)
		}
		// The pull is no longer spelled in the text, so its absence there says
		// nothing: what must be missing is the step itself.
		if got := issues[0]; !got.Step.IsZero() || strings.Contains(got.String(), "enver pull") {
			t.Errorf("issue %+v promises a pull that cannot supply a missing upstream profile", got)
		}
	})

	t.Run("user-declared dangling stays an error", func(t *testing.T) {
		cfg := Config{
			Profiles: map[string]Profile{"mine": {Extends: Extends{"other/base"}}},
			Remotes:  map[string]RemoteRecord{"other": {URL: "https://example.com/other.yaml"}},
		}
		issues := Validate(cfg)
		if len(issues) != 1 {
			t.Fatalf("issues = %+v, want exactly the dangling finding", issues)
		}
		got := issues[0]
		if got.Severity != SeverityError {
			t.Fatalf("severity = %q, want error: the user's own declaration is theirs to fix", got.Severity)
		}
		// The pull that would supply the parent is the step of the finding,
		// carried apart from the fact like every command step.
		wantStep(t, got.Step, apperr.Hint{Run: &apperr.Command{Verb: "pull", Args: []string{"other"}}})
	})
}

// TestValidateGlobalOverRemotes pins what the isolated-global pass audits: the
// global file over the remote layers it sits on, never the local file. A global
// profile extending a remote-provided profile resolves through the layers and
// must not read as dangling; a global profile naming a local-only or nonexistent
// parent stays this pass's error; remote content's own findings stay with the
// merged pass.
func TestValidateGlobalOverRemotes(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	rs := store.DefaultRemotes()
	if err := os.MkdirAll(rs.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := WriteRemoteContent(rs, "llm", []byte("profiles:\n  base:\n    env:\n      K: v\n")); err != nil {
		t.Fatal(err)
	}
	if err := WriteRemoteState(rs, "llm", RemoteState{URL: "https://example.com/llm.yaml"}); err != nil {
		t.Fatal(err)
	}
	proj := t.TempDir()
	if err := os.WriteFile(filepath.Join(proj, store.LocalFilename), []byte("profiles:\n  localprov:\n    env:\n      L: v\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(chdir(t, proj))

	globalPath := filepath.Join(t.TempDir(), "global.yaml")
	body := "remotes:\n  llm:\n    url: https://example.com/llm.yaml\n" +
		"profiles:\n" +
		"  wrapper:\n    extends: llm/base\n" +
		"  needslocal:\n    extends: localprov\n" +
		"  mine:\n    extends: ghost\n"
	if err := os.WriteFile(globalPath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	issues, err := ValidateGlobal(globalPath)
	if err != nil {
		t.Fatal(err)
	}
	byProfile := map[string]Issue{}
	for _, is := range issues {
		if is.File != "global" {
			t.Fatalf("issue %+v attributed to the merged view, want this pass", is)
		}
		byProfile[is.Profile] = is
	}
	if _, flagged := byProfile["wrapper"]; flagged {
		t.Fatalf("a global profile extending a pulled remote's profile was flagged: %+v", byProfile["wrapper"])
	}
	if _, flagged := byProfile["llm/base"]; flagged {
		t.Fatalf("remote content was attributed to the global pass: %+v", byProfile["llm/base"])
	}
	for _, name := range []string{"needslocal", "mine"} {
		got, flagged := byProfile[name]
		if !flagged || got.Kind != KindDanglingExtends || got.Severity != SeverityError {
			t.Fatalf("%s: issue = %+v, want a dangling error: a local-only or unknown parent breaks this file", name, got)
		}
	}
}

// TestProfileNotFoundPullHint pins the hint a miss carries when the name is a
// prefixed profile of a declared but unpulled remote: show, x, and every other
// read path report the pull that supplies it, and no pull is promised when the
// prefix is undeclared or the record's content is already on disk.
func TestProfileNotFoundPullHint(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	rs := store.DefaultRemotes()
	if err := os.MkdirAll(rs.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{
		Profiles: map[string]Profile{"dev": {Env: map[string]string{"K": "v"}}},
		Remotes:  map[string]RemoteRecord{"other": {URL: "https://example.com/other.yaml"}},
	}
	// The pull that would supply the profile is the next step of the refusal,
	// as a command: the text is the miss alone, and the shell prints the pull
	// under it with the flags of the session.
	var err error
	_, err = viewOf(cfg).Resolve([]string{"other/base"})
	checkNotFound(t, notFoundCase{name: "never pulled", fact: `profile "other/base" not found`, hint: apperr.Hint{Run: &apperr.Command{Verb: "pull", Args: []string{"other"}}}}, err)

	if err := WriteRemoteContent(rs, "other", []byte("profiles:\n  base:\n    env:\n      K: v\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := viewOf(cfg).Resolve([]string{"other/base"}); err == nil || strings.Contains(err.Error(), "enver pull") {
		t.Fatalf("err = %v, want no pull hint once the record has content", err)
	}

	if _, err := viewOf(cfg).Resolve([]string{"nosuch/base"}); err == nil || strings.Contains(err.Error(), "enver pull") {
		t.Fatalf("err = %v, want no pull hint for an undeclared prefix", err)
	}
}

// TestUnpulledRecordRefusesANameOutsideTheRule: the load refuses a config
// that declares a record name outside the single-level rule, so no run reaches
// the predicate with such a name in hand. The predicate still refuses it on
// its own: a record name becomes a profile prefix and a directory under the
// remotes dir, and a suggested pull must never carry one that could leave
// that directory.
func TestUnpulledRecordRefusesANameOutsideTheRule(t *testing.T) {
	rs := store.DefaultRemotes()
	for _, name := range []string{"../llm", "team/llm", ".hidden", "", "ll m"} {
		records := map[string]RemoteRecord{name: {URL: "https://example.com/llm.yaml"}}
		if _, ok := unpulledRecord(records, rs, name+"/base"); ok {
			t.Errorf("record name %q is outside the rule, want no record reported", name)
		}
	}
	if name, ok := unpulledRecord(map[string]RemoteRecord{"llm": {URL: "https://example.com/llm.yaml"}}, rs, "llm/base"); !ok || name != "llm" {
		t.Errorf("a declared record with content never pulled: got %q, %v; want \"llm\", true", name, ok)
	}
}

// TestValidateUnsetLayerMatrix pins every layer × direction cell of the
// unset rules in one table: what the view of both files reports, and which
// file the loader refuses because one copy sets and unsets the key (enver
// validate explains that refusal from a lenient read of each file).
func TestValidateUnsetLayerMatrix(t *testing.T) {
	const k = "TOKEN"
	prof := func(env, unset bool) Profile {
		var p Profile
		if env {
			p.Env = map[string]string{k: "v"}
		}
		if unset {
			p.Unset = []string{k}
		}
		return p
	}
	cases := []struct {
		name         string
		gEnv, gUnset bool
		lEnv, lUnset bool
		wantMerged   []string
		wantRefused  string
	}{
		{name: "local override of a live global key", gEnv: true, lEnv: true},
		{name: "local unset strips a global key (the feature)", gEnv: true, lUnset: true},
		{name: "local definition survives a global-layer unset (closest wins)", gUnset: true, lEnv: true},
		{name: "global defines and unsets its own key", gEnv: true, gUnset: true, wantRefused: "global"},
		{name: "local defines and unsets its own key", lEnv: true, lUnset: true, wantRefused: "local"},
		{name: "a local unset does not hide a global contradiction", gEnv: true, gUnset: true, lUnset: true, wantRefused: "global"},
		{name: "local define and unset beside a global unset", gUnset: true, lEnv: true, lUnset: true, wantRefused: "local"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			global := Config{Profiles: map[string]Profile{"dev": prof(tc.gEnv, tc.gUnset)}}
			local := Config{Profiles: map[string]Profile{"dev": prof(tc.lEnv, tc.lUnset)}}
			refused := ""
			for label, cfg := range map[string]Config{"global": global, "local": local} {
				for _, is := range SetAndUnset(cfg) {
					if is.Target != k || is.Detail != DetailSetAndUnset {
						t.Fatalf("%s: finding = %+v, want set-and-unset of %s", label, is, k)
					}
					refused = label
				}
			}
			if refused != tc.wantRefused {
				t.Fatalf("refused file = %q, want %q", refused, tc.wantRefused)
			}
			if refused != "" {
				return
			}
			var got []string
			for _, is := range stackOfConfigs(global, local).Validate() {
				got = append(got, string(is.Kind)+":"+is.Target)
			}
			if !reflect.DeepEqual(got, tc.wantMerged) {
				t.Fatalf("issues = %v, want %v", got, tc.wantMerged)
			}
		})
	}
}

// stackOfConfigs is the view of a global file under a local one.
func stackOfConfigs(global, local Config) StackView {
	return StackView{Stack: resolve.Stack{
		{Kind: resolve.Global, Doc: global.Model()},
		{Kind: resolve.Local, Doc: local.Model()},
	}}
}

// TestValidateUnsetChainMatrix pins the extends-chain direction of the same
// rules inside one layer: a child unset stripping a parent key is the feature
// (silent), and a child redefinition overriding an ancestor's unset is the
// closest-wins feature too (silent). Only a same-profile define+unset pair is
// a contradiction.
func TestValidateUnsetChainMatrix(t *testing.T) {
	feature := Config{Profiles: map[string]Profile{
		"base":  {Env: map[string]string{"TOKEN": "v"}},
		"child": {Extends: Extends{"base"}, Unset: []string{"TOKEN"}},
	}}
	for _, is := range Validate(feature) {
		if is.Profile == "child" {
			t.Fatalf("child unsetting a parent key is the feature, reported as %+v", is)
		}
	}

	closest := Config{Profiles: map[string]Profile{
		"base":  {Unset: []string{"TOKEN"}},
		"child": {Extends: Extends{"base"}, Env: map[string]string{"TOKEN": "mine"}},
	}}
	for _, is := range Validate(closest) {
		if is.Profile == "child" {
			t.Fatalf("child redefinition overriding an ancestor unset is the feature, reported as %+v", is)
		}
	}
}

// layer is one document of a hand-built stack, decoded the way the loader
// reads it.
func layer(t *testing.T, kind resolve.LayerKind, record, src string) resolve.Layer {
	t.Helper()
	doc, err := model.Decode([]byte(src), "test")
	if err != nil {
		t.Fatal(err)
	}
	return resolve.Layer{Kind: kind, Record: record, Doc: doc}
}

func layerSemantics(issues []Issue) []string {
	var out []string
	for _, is := range issues {
		if is.Kind == KindLayerSemantics {
			out = append(out, is.Profile+":"+is.Detail+":"+is.Target)
		}
	}
	return out
}

// TestValidateParentOrderChanged pins the migration warning for parents
// several copies list: the parent now keeps its topmost copy's place, so the
// copies' combined order can differ from what older releases resolved. A
// parent only one copy lists draws nothing.
func TestValidateParentOrderChanged(t *testing.T) {
	view := StackView{Stack: resolve.Stack{
		layer(t, resolve.Global, "", "profiles:\n  a: {env: {K: a}}\n  b: {env: {K: b}}\n  c: {env: {J: c}}\n  dev: {extends: [a, b]}\n"),
		layer(t, resolve.Local, "", "profiles:\n  dev: {extends: [a, c]}\n"),
	}}
	if got, want := layerSemantics(view.Validate()), []string{"dev:parent-order:a"}; !slices.Equal(got, want) {
		t.Fatalf("findings = %v, want %v", got, want)
	}
	is := view.parentOrderIssues("dev")[0]
	if want := `dev: several copies extend "a"; it now keeps the place the topmost copy gives it, which can change which parent's value wins`; is.String() != want {
		t.Fatalf("text = %q, want %q", is.String(), want)
	}

	single := StackView{Stack: resolve.Stack{
		layer(t, resolve.Global, "", "profiles:\n  a: {env: {K: a}}\n  dev: {extends: a}\n"),
		layer(t, resolve.Local, "", "profiles:\n  dev: {env: {J: l}}\n"),
	}}
	if got := layerSemantics(single.Validate()); len(got) != 0 {
		t.Fatalf("one copy listing the parent drew %v", got)
	}
}

// TestValidateUnsetHidesHigher pins the migration warning for an unset that
// now also hides a value a parent brings from a higher layer: in the user
// layers, and with a remote author's unset under a user's patch. An unset
// whose hidden value comes from its own layer or below resolved the same in
// older releases and draws nothing; neither does an unset a higher copy
// already overrides.
func TestValidateUnsetHidesHigher(t *testing.T) {
	user := StackView{Stack: resolve.Stack{
		layer(t, resolve.Global, "", "profiles:\n  p1: {unset: [A]}\n"),
		layer(t, resolve.Local, "", "profiles:\n  p0: {env: {A: l}}\n  p1: {extends: [p0]}\n"),
	}}
	got := user.unsetHidesHigherIssues("p1")
	if len(got) != 1 {
		t.Fatalf("findings = %+v, want one", got)
	}
	if want := `p1: the global copy's unset of "A" now also hides the value p0 (local) brings from a higher layer; set "A" in the topmost copy to keep it`; got[0].String() != want {
		t.Fatalf("text = %q, want %q", got[0].String(), want)
	}
	if got := layerSemantics(user.Validate()); !slices.Equal(got, []string{"p1:unset-hides-higher:A"}) {
		t.Fatalf("Validate findings = %v", got)
	}

	remote := StackView{Stack: resolve.Stack{
		layer(t, resolve.Remote, "llm", "profiles:\n  llm/dev: {unset: [K]}\n"),
		layer(t, resolve.Global, "", "profiles:\n  llm/dev: {extends: [mine]}\n  mine: {env: {K: g}}\n"),
	}}
	if got := layerSemantics(remote.Validate()); !slices.Equal(got, []string{"llm/dev:unset-hides-higher:K"}) {
		t.Fatalf("remote findings = %v", got)
	}

	for name, view := range map[string]StackView{
		"parent in the unset's own layer": {Stack: resolve.Stack{
			layer(t, resolve.Global, "", "profiles:\n  base: {env: {K: b}}\n  dev: {extends: base, unset: [K]}\n"),
		}},
		"parent below the unset": {Stack: resolve.Stack{
			layer(t, resolve.Global, "", "profiles:\n  base: {env: {K: b}}\n  dev: {extends: base}\n"),
			layer(t, resolve.Local, "", "profiles:\n  dev: {unset: [K]}\n"),
		}},
		"a higher copy sets the key": {Stack: resolve.Stack{
			layer(t, resolve.Global, "", "profiles:\n  dev: {unset: [K]}\n"),
			layer(t, resolve.Local, "", "profiles:\n  base: {env: {K: l}}\n  dev: {extends: base, env: {K: mine}}\n"),
		}},
	} {
		if got := layerSemantics(view.Validate()); len(got) != 0 {
			t.Errorf("%s: drew %v, want nothing", name, got)
		}
	}
}

// TestMarkedPlaintextNamesTheDecidingLayer pins where a marked plaintext value
// is attributed: the copy whose mention of the key decides, so the encrypt
// hint names the file that really holds the value.
func TestMarkedPlaintextNamesTheDecidingLayer(t *testing.T) {
	view := StackView{Stack: resolve.Stack{
		layer(t, resolve.Global, "", "profiles:\n  dev: {env: {~TOKEN: g, ~OLD: g}}\n"),
		layer(t, resolve.Local, "", "profiles:\n  dev: {env: {~TOKEN: l}, unset: [OLD]}\n"),
	}}
	got := view.MarkedPlaintext()
	want := []MarkedValue{{Profile: "dev", Key: "TOKEN", Layer: LayerLocal}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("MarkedPlaintext = %+v, want %+v", got, want)
	}
}

// TestValidateNamesValuesThisBuildCannotRead: a value in a format this build
// cannot read is neither plaintext nor ciphertext to it. It is an error — no
// key opens it, so the profile does not load — under the ~ mark as without
// it, and the finding carries the advice for that format instead of the
// encrypt hint, which this build cannot carry out. Whatever the format, the
// advice is the two steps that work — no release that reads the value writes
// the current format — and the retired one also says that it is no longer
// read. A report line is one line, so the advice joins the fact on it: the
// next step the refusal carries apart from its text follows the fact after a
// semicolon.
func TestValidateNamesValuesThisBuildCannotRead(t *testing.T) {
	for name, tc := range map[string]struct{ value, text string }{
		"the retired format": {retiredV3, `unsupported encrypted value "enc:v3:"; this enver version no longer reads enc:v3; run enver decrypt with an earlier release, then enver encrypt with this one`},
		"an older format":    {"enc:v2:YWJj", `unsupported encrypted value "enc:v2:"; run enver decrypt with a release that reads that format, then enver encrypt with this build`},
	} {
		for _, marked := range []bool{false, true} {
			profile := Profile{Env: map[string]string{"K": tc.value}}
			if marked {
				profile.Marked = map[string]bool{"K": true}
			}
			issues := Validate(Config{Profiles: map[string]Profile{"work": profile}})
			if len(issues) != 1 {
				t.Fatalf("%s, marked %t: issues = %+v, want exactly one unreadable-value error", name, marked, issues)
			}
			got := issues[0]
			if got.Kind != KindUnreadableValue || got.Severity != SeverityError || got.Target != "K" {
				t.Fatalf("%s, marked %t: issue = %+v, want an unreadable-value error for K", name, marked, got)
			}
			if want := `work: "K": ` + tc.text; got.String() != want {
				t.Errorf("%s, marked %t: issue text = %q, want %q", name, marked, got.String(), want)
			}
			if strings.Contains(got.String(), "\n") {
				t.Errorf("%s, marked %t: a report line must stay one line: %q", name, marked, got.String())
			}
		}
	}
}

// TestValidateReadableSecretsIgnoresUnreadableCiphertext: the file-mode
// warning is about plaintext others can read. A value no build can read here
// is ciphertext still, so it never triggers it.
func TestValidateReadableSecretsIgnoresUnreadableCiphertext(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("mode bits say nothing about access on Windows")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("profiles: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Profiles: map[string]Profile{
		"p": {Env: map[string]string{"K": retiredV3}, Marked: map[string]bool{"K": true}},
	}}
	if issues := ValidateFileAccess(path, "global", cfg); len(issues) != 0 {
		t.Fatalf("issues = %+v, want none: unreadable ciphertext is not plaintext", issues)
	}
	cfg.Profiles["p"].Env["PLAIN"] = "x"
	cfg.Profiles["p"].Marked["PLAIN"] = true
	if issues := ValidateFileAccess(path, "global", cfg); len(issues) != 1 || issues[0].Kind != KindReadableSecrets {
		t.Fatalf("issues = %+v, want the readable-secrets warning once a marked plaintext value sits in the file", issues)
	}
}

// TestMarkedPlaintextSkipsUnreadableCiphertext: the encrypt hint lists the
// marked values encrypt can seal. A value this build cannot read is not one
// of them — encrypt refuses the file — so the hint stays out of the way of
// the unreadable-value error that says what to do.
func TestMarkedPlaintextSkipsUnreadableCiphertext(t *testing.T) {
	view := StackView{Stack: resolve.Stack{
		layer(t, resolve.Global, "", "profiles:\n  dev: {env: {~OLD: "+retiredV3+", ~TOKEN: g}}\n"),
	}}
	got := view.MarkedPlaintext()
	want := []MarkedValue{{Profile: "dev", Key: "TOKEN", Layer: LayerGlobal}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("MarkedPlaintext = %+v, want %+v", got, want)
	}
}

// TestIssueCarriesItsStepAsData: a finding does not spell a command inside
// its text. It carries the step apart from the fact, as a refusal does, so
// the shell that prints the report can put it on a line of its own with the
// flags of the session. This layer knows no such flags and builds no command
// line.
func TestIssueCarriesItsStepAsData(t *testing.T) {
	cfg := Config{
		Profiles: map[string]Profile{
			"llm/qwen": {Extends: Extends{"other/base"}},
		},
		Remotes: map[string]RemoteRecord{"other": {URL: "https://example.com/other.yaml"}},
	}
	issues := Validate(cfg)
	if len(issues) != 1 {
		t.Fatalf("issues = %+v, want one dangling error", issues)
	}
	got := issues[0]
	wantStep(t, got.Step, apperr.Hint{Run: &apperr.Command{Verb: "pull", Args: []string{"other"}}})
	if text := got.Reason(); strings.Contains(text, "enver pull") {
		t.Errorf("the fact must not spell the command; it goes on a line of its own: %q", text)
	}
	if want := `extends "other/base" which does not exist (remote "other" is declared but its content is not pulled)`; got.Reason() != want {
		t.Errorf("fact = %q, want %q", got.Reason(), want)
	}
}

// TestIssueKeepsASentenceStepOnItsLine: a sentence is not one command to
// copy, so it stays on the line of the fact, after it, as before. The step
// of a value this build cannot read is such a sentence.
func TestIssueKeepsASentenceStepOnItsLine(t *testing.T) {
	cfg := Config{Profiles: map[string]Profile{"p": {Env: map[string]string{"K": retiredV3}}}}
	issues := Validate(cfg)
	var found *Issue
	for i := range issues {
		if issues[i].Kind == KindUnreadableValue {
			found = &issues[i]
		}
	}
	if found == nil {
		t.Fatalf("issues = %+v, want the unreadable-value error", issues)
	}
	if found.Step.Run != nil || found.Step.Text == "" {
		t.Fatalf("step = %+v, want a sentence", found.Step)
	}
	if !strings.HasSuffix(found.Reason(), "; "+found.Step.Text) {
		t.Errorf("fact = %q, want it to end with the sentence step %q", found.Reason(), found.Step.Text)
	}
}

// TestReadableSecretsNamesBothWaysToItsOwnFile: the file-mode warning offers
// two ways, and each is carried as data with the file the warning is about.
// Making the file private is a command of another program, chmod, with the
// path as its argument; encrypt writes one file, the one the warning is
// about: the global file with -g, the local one without a flag, and a file
// named on the command line with --file. This layer builds no command line,
// so neither way is spelled inside the fact.
func TestReadableSecretsNamesBothWaysToItsOwnFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("mode bits say nothing about access on Windows")
	}
	cfg := Config{Profiles: map[string]Profile{
		"p": {Env: map[string]string{"K": "plain"}, Marked: map[string]bool{"K": true}},
	}}
	for _, tc := range []struct {
		what    string
		label   string
		encrypt *apperr.Command
	}{
		{"the global file", "global", &apperr.Command{Verb: "encrypt", Args: []string{"-g"}}},
		{"the local file", "local", &apperr.Command{Verb: "encrypt"}},
		// A file named on the command line is neither the global nor the
		// local one, so the command names it: an encrypt without a file
		// writes the local one and leaves this file as it is.
		{"a named file", "", &apperr.Command{Verb: "encrypt", File: "<path>"}},
	} {
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte("profiles: {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		issues := ValidateFileAccess(path, tc.label, cfg)
		if len(issues) != 1 {
			t.Fatalf("%s: issues = %+v, want one warning", tc.what, issues)
		}
		want := tc.encrypt
		if want.File == "<path>" {
			want = &apperr.Command{Verb: "encrypt", File: path}
		}
		wantStep(t, issues[0].Step, apperr.Hint{
			Run: &apperr.Command{Program: "chmod", Args: []string{"600", path}},
			Or:  want,
		})
		if want := path + " is readable by other users (mode 0644) and holds plaintext secrets"; issues[0].Reason() != want {
			t.Errorf("%s: fact = %q, want %q", tc.what, issues[0].Reason(), want)
		}
	}
}

// TestMarkedPlaintextKeys: the per-profile list a save's encrypt offer counts
// holds the ~-marked values stored in plaintext and nothing else: an
// encrypted value is sealed already, an unmarked one is not a candidate, and
// a value this build cannot read is ciphertext it cannot call plaintext.
func TestMarkedPlaintextKeys(t *testing.T) {
	cfg := Config{Profiles: map[string]Profile{
		"p": {
			Env: map[string]string{
				"B":       "plain-b",
				"A":       "plain-a",
				"SEALED":  "enc:v4:AAAA",
				"FOREIGN": retiredV3,
				"PLAIN":   "x",
			},
			Marked: map[string]bool{"B": true, "A": true, "SEALED": true, "FOREIGN": true},
		},
		"q": {Env: map[string]string{"T": "plain"}, Marked: map[string]bool{"T": true}},
	}}
	if got, want := MarkedPlaintextKeys(cfg, "p"), []string{"A", "B"}; !reflect.DeepEqual(got, want) {
		t.Errorf("MarkedPlaintextKeys(p) = %v, want %v", got, want)
	}
	if got, want := MarkedPlaintextKeys(cfg, "q"), []string{"T"}; !reflect.DeepEqual(got, want) {
		t.Errorf("MarkedPlaintextKeys(q) = %v, want %v", got, want)
	}
	if got := MarkedPlaintextKeys(cfg, "missing"); got != nil {
		t.Errorf("MarkedPlaintextKeys(missing) = %v, want nil", got)
	}
}
