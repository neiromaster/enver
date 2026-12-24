package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/app/profiles"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/model/change"
	"github.com/neiromaster/enver/internal/store"
	"github.com/spf13/cobra"
)

func TestImportMergeCreate(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	envBytes := []byte("# db\nDB_HOST=h\nDB_URL=$DB_HOST/x\nNEW=1\n")
	summary, err := app.ImportEnv(bytes.NewReader(envBytes), cfgPath, "prod", "", app.ImportOptions{})
	if err != nil {
		t.Fatalf("ImportEnv: %v", err)
	}
	if !strings.Contains(summary, "imported 3") || !strings.Contains(summary, "created") {
		t.Errorf("summary: %q", summary)
	}
	prof, _, ok, err := config.ReadProfile(cfgPath, "prod")
	if err != nil || !ok {
		t.Fatalf("profile not written: %v", err)
	}
	if prof.Env["DB_URL"] != "$DB_HOST/x" || prof.Env["DB_HOST"] != "h" {
		t.Errorf("raw values not stored: %+v", prof.Env)
	}
}

func TestImportMergeKeepsExisting(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	_ = config.UpsertProfile(cfgPath, "p", config.Profile{Env: map[string]string{"OLD": "1", "SHARED": "old"}}, false, false)
	summary, err := app.ImportEnv(bytes.NewReader([]byte("SHARED=new\nNEW=2\n")), cfgPath, "p", "", app.ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	prof, _, _, _ := config.ReadProfile(cfgPath, "p")
	if prof.Env["OLD"] != "1" {
		t.Errorf("merge should keep OLD: %+v", prof.Env)
	}
	if prof.Env["SHARED"] != "new" {
		t.Errorf("merge should override SHARED: %+v", prof.Env)
	}
	if !strings.Contains(summary, "merge") {
		t.Errorf("summary should say merge: %q", summary)
	}
}

func TestImportReplaceRemovesAbsent(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	_ = config.UpsertProfile(cfgPath, "p", config.Profile{Env: map[string]string{"OLD": "1"}}, false, false)
	_, err := app.ImportEnv(bytes.NewReader([]byte("NEW=2\n")), cfgPath, "p", "", app.ImportOptions{Replace: true, Force: true})
	if err != nil {
		t.Fatal(err)
	}
	prof, _, _, _ := config.ReadProfile(cfgPath, "p")
	if _, ok := prof.Env["OLD"]; ok {
		t.Errorf("replace should remove OLD: %+v", prof.Env)
	}
	if prof.Env["NEW"] != "2" {
		t.Errorf("replace should add NEW: %+v", prof.Env)
	}
}

// TestImportReplaceClearsUnset pins the --replace contract: like the profile's
// own env, the unset list is wiped, so an imported key the old profile fenced
// survives the import instead of being silently stripped.
func TestImportReplaceClearsUnset(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	_ = config.UpsertProfile(cfgPath, "p", config.Profile{Env: map[string]string{"K": "old"}, Unset: config.Unsets{"A"}}, false, false)
	if _, err := app.ImportEnv(bytes.NewReader([]byte("A=1\n")), cfgPath, "p", "", app.ImportOptions{Replace: true, Force: true}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "unset") {
		t.Errorf("replace should drop the unset field:\n%s", data)
	}
	cfg, err := config.LoadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	prof := cfg.Profiles["p"]
	if prof.Env["A"] != "1" {
		t.Errorf("replace should import A unfenced: %+v", prof.Env)
	}
	if len(prof.Unset) != 0 {
		t.Errorf("replace should clear unset, got %v", prof.Unset)
	}
}

func TestImportReplaceKeepsDefault(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	_ = config.UpsertProfile(cfgPath, "p", config.Profile{Env: map[string]string{"OLD": "1"}}, true, false)
	_, err := app.ImportEnv(bytes.NewReader([]byte("NEW=2\n")), cfgPath, "p", "", app.ImportOptions{Replace: true, Force: true})
	if err != nil {
		t.Fatal(err)
	}
	prof, isDefault, _, _ := config.ReadProfile(cfgPath, "p")
	if !isDefault {
		t.Errorf("replace should keep default pointer; isDefault=%v", isDefault)
	}
	if prof.Env["NEW"] != "2" {
		t.Errorf("replace should add NEW: %+v", prof.Env)
	}
}

func TestCompleteImport(t *testing.T) {
	en := newCLI()
	path := filepath.Join(t.TempDir(), "config.yaml")
	for _, p := range []string{"prod", "dev", "stage"} {
		if err := config.UpsertProfile(path, p, config.Profile{Env: map[string]string{"A": "1"}}, false, false); err != nil {
			t.Fatal(err)
		}
	}
	// Completion reads the parsed root flags through the workspace, as a real
	// __complete run does.
	en.saveGlobalFlags(t)
	en.globalFlags.configPath = path
	en.globalFlags.global = true
	cmd := &cobra.Command{}

	// arg 0 is a file path: defer to the shell, no suggestions.
	got, dir := en.completeImport(cmd, nil, "")
	if dir != cobra.ShellCompDirectiveDefault || len(got) != 0 {
		t.Errorf("arg0: got %v (dir=%v), want Default with no suggestions", got, dir)
	}

	// arg 1 is a profile name: list profiles, no file completion.
	got, dir = en.completeImport(cmd, []string{"file.env"}, "")
	if dir != cobra.ShellCompDirectiveNoFileComp {
		t.Errorf("arg1: dir=%v, want NoFileComp", dir)
	}
	if len(got) != 3 {
		t.Errorf("arg1: got %v, want 3 profiles", got)
	}

	// prefix filtering: "d" matches only dev.
	got, _ = en.completeImport(cmd, []string{"file.env"}, "d")
	if len(got) != 1 || got[0] != "dev" {
		t.Errorf("arg1 prefix \"d\": got %v, want [dev]", got)
	}
}

func TestCompleteImportExtends(t *testing.T) {
	en := newCLI()
	path := filepath.Join(t.TempDir(), "config.yaml")
	for _, p := range []string{"prod", "dev", "stage"} {
		if err := config.UpsertProfile(path, p, config.Profile{Env: map[string]string{"A": "1"}}, false, false); err != nil {
			t.Fatal(err)
		}
	}
	cmd := &cobra.Command{}
	cmd.Flags().String("config", "", "")
	cmd.Flags().Bool("no-local", false, "")
	_ = cmd.Flags().Set("config", path)
	_ = cmd.Flags().Set("no-local", "true")

	got, dir := en.completeImportExtends(cmd, nil, "")
	if dir != cobra.ShellCompDirectiveNoFileComp {
		t.Errorf("empty: dir=%v, want NoFileComp", dir)
	}
	if len(got) != 3 {
		t.Errorf("empty: got %v, want 3 profiles", got)
	}

	got, _ = en.completeImportExtends(cmd, nil, "d")
	if len(got) != 1 || got[0] != "dev" {
		t.Errorf("segment \"d\": got %v, want [dev]", got)
	}

	got, _ = en.completeImportExtends(cmd, nil, "prod,")
	if len(got) != 2 {
		t.Fatalf("after comma: got %v, want stage and dev", got)
	}
	for _, c := range got {
		if c == "prod,prod" || !strings.HasPrefix(c, "prod,") {
			t.Errorf("after comma: candidate %q must keep the typed prefix and skip picked parents", c)
		}
	}

	got, _ = en.completeImportExtends(cmd, nil, "prod,d")
	if len(got) != 1 || got[0] != "prod,dev" {
		t.Errorf("segment after prefix: got %v, want [prod,dev]", got)
	}
}

func TestImportExtendsCreate(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := config.UpsertProfile(cfgPath, "base", config.Profile{Env: map[string]string{"ROOT": "1"}}, false, false); err != nil {
		t.Fatal(err)
	}
	summary, err := app.ImportEnv(bytes.NewReader([]byte("OWN=2\n")), cfgPath, "child", "base", app.ImportOptions{})
	if err != nil {
		t.Fatalf("ImportEnv: %v", err)
	}
	if !strings.Contains(summary, "extends:") || !strings.Contains(summary, "→ base") {
		t.Errorf("create with --extends should report the extends change: %q", summary)
	}
	prof, _, _, _ := config.ReadProfile(cfgPath, "child")
	if !prof.Extends.Has("base") {
		t.Errorf("child.Extends = %q, want base", prof.Extends)
	}
	if prof.Env["OWN"] != "2" {
		t.Errorf("child.Env = %+v, want OWN=2", prof.Env)
	}
}

// TestImportExtendsMissingParent runs at the command level: parents are
// validated against the merged view in RunE, not inside app.ImportEnv.
func TestImportExtendsMissingParent(t *testing.T) {
	en := newCLI()
	global := en.importFixtureLayers(t)
	en.globalFlags.configPath = global
	en.globalFlags.global = true
	en.globalFlags.noLocal = true

	err := en.runImportCmd(t, "A=1\n", "p", "--extends", "ghost")
	if err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("expected missing-parent error, got: %v", err)
	}
}

func TestImportExtendsMergePreserved(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := config.UpsertProfile(cfgPath, "base", config.Profile{Env: map[string]string{"X": "1"}}, false, false); err != nil {
		t.Fatal(err)
	}
	if err := config.UpsertProfile(cfgPath, "p", config.Profile{Extends: config.Extends{"base"}, Env: map[string]string{"Y": "2"}}, false, false); err != nil {
		t.Fatal(err)
	}
	if _, err := app.ImportEnv(bytes.NewReader([]byte("Z=3\n")), cfgPath, "p", "", app.ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	prof, _, _, _ := config.ReadProfile(cfgPath, "p")
	if !prof.Extends.Has("base") {
		t.Errorf("merge without --extends should preserve base; got %q", prof.Extends)
	}
}

func TestImportExtendsReplacePreserved(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := config.UpsertProfile(cfgPath, "base", config.Profile{Env: map[string]string{"X": "1"}}, false, false); err != nil {
		t.Fatal(err)
	}
	if err := config.UpsertProfile(cfgPath, "p", config.Profile{Extends: config.Extends{"base"}, Env: map[string]string{"OLD": "1"}}, false, false); err != nil {
		t.Fatal(err)
	}
	if _, err := app.ImportEnv(bytes.NewReader([]byte("NEW=2\n")), cfgPath, "p", "", app.ImportOptions{Replace: true, Force: true}); err != nil {
		t.Fatal(err)
	}
	prof, _, _, _ := config.ReadProfile(cfgPath, "p")
	if !prof.Extends.Has("base") {
		t.Errorf("replace without --extends should preserve base; got %q", prof.Extends)
	}
	if _, ok := prof.Env["OLD"]; ok {
		t.Errorf("replace should drop OLD: %+v", prof.Env)
	}
	if prof.Env["NEW"] != "2" {
		t.Errorf("replace should add NEW: %+v", prof.Env)
	}
}

func TestImportEmptyErrors(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	_, err := app.ImportEnv(bytes.NewReader([]byte("")), cfgPath, "p", "", app.ImportOptions{})
	if err == nil || !strings.Contains(err.Error(), "no variables to import") {
		t.Fatalf("expected no-variables error, got: %v", err)
	}
	if _, _, ok, _ := config.ReadProfile(cfgPath, "p"); ok {
		t.Error("empty import must not create a profile")
	}
}

func TestImportAllSkippedNamesTheLines(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	_, err := app.ImportEnv(bytes.NewReader([]byte("1BAD=x\njusttext\n")), cfgPath, "p", "", app.ImportOptions{})
	if err == nil || !strings.Contains(err.Error(), "no variables to import") {
		t.Fatalf("expected no-variables error, got: %v", err)
	}
	want := "skipped 2 lines: line 1 (invalid key name), line 2 (missing =)"
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("error should name the skipped lines, got: %v", err)
	}
	if _, _, ok, _ := config.ReadProfile(cfgPath, "p"); ok {
		t.Error("all-skipped import must not create a profile")
	}
}

func TestImportEmptyWithExtendsOK(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := config.UpsertProfile(cfgPath, "base", config.Profile{Env: map[string]string{"X": "1"}}, false, false); err != nil {
		t.Fatal(err)
	}
	if _, err := app.ImportEnv(bytes.NewReader([]byte("")), cfgPath, "child", "base", app.ImportOptions{}); err != nil {
		t.Fatalf("empty import with --extends should succeed: %v", err)
	}
	prof, _, _, _ := config.ReadProfile(cfgPath, "child")
	if !prof.Extends.Has("base") {
		t.Errorf("child.Extends = %q, want base", prof.Extends)
	}
}

func TestImportDiffMerge(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	_ = config.UpsertProfile(cfgPath, "p", config.Profile{Env: map[string]string{"A": "1", "B": "old"}}, false, false)
	summary, err := app.ImportEnv(bytes.NewReader([]byte("B=new\nC=2\n")), cfgPath, "p", "", app.ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(summary, "— merge") || !strings.Contains(summary, "~ B = new") || !strings.Contains(summary, "+ C = 2") {
		t.Errorf("merge diff missing lines:\n%s", summary)
	}
	if strings.Contains(summary, "+ A") {
		t.Errorf("unchanged/inherited A should not appear:\n%s", summary)
	}
}

// TestImportDiffCreateShowsValues pins the diff contract: the summary echoes the
// imported values verbatim. The data came straight from the user's own .env
// file, so masking would force an unmask dance just to verify what changed.
func TestImportDiffCreateShowsValues(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	summary, err := app.ImportEnv(bytes.NewReader([]byte("API_TOKEN=sk-live-secret\nA=1\n")), cfgPath, "p", "", app.ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(summary, "+ API_TOKEN = sk-live-secret") {
		t.Errorf("secret value must be shown in full:\n%s", summary)
	}
	if !strings.Contains(summary, "+ A = 1") {
		t.Errorf("non-secret value should show in full:\n%s", summary)
	}
}

func TestImportDiffReplaceRemoves(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	_ = config.UpsertProfile(cfgPath, "p", config.Profile{Env: map[string]string{"A": "1", "B": "2"}}, false, false)
	summary, err := app.ImportEnv(bytes.NewReader([]byte("C=3\n")), cfgPath, "p", "", app.ImportOptions{Replace: true, Force: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"- A = 1", "- B = 2", "+ C = 3", "— replaced"} {
		if !strings.Contains(summary, want) {
			t.Errorf("missing %q in:\n%s", want, summary)
		}
	}
}

func TestImportReplaceConfirmDeclined(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	_ = config.UpsertProfile(cfgPath, "p", config.Profile{Env: map[string]string{"OLD": "1"}}, false, false)
	refuse := func(string, bool) (bool, error) { return false, nil }
	summary, err := app.ImportEnv(bytes.NewReader([]byte("NEW=2\n")), cfgPath, "p", "", app.ImportOptions{Replace: true, Confirm: refuse})
	if err != nil {
		t.Fatalf("declined confirm should not error: %v", err)
	}
	if summary != "" {
		t.Errorf("declined confirm should print nothing, got: %q", summary)
	}
	prof, _, _, _ := config.ReadProfile(cfgPath, "p")
	if _, ok := prof.Env["OLD"]; !ok {
		t.Error("declined confirm must not remove OLD")
	}
	if _, ok := prof.Env["NEW"]; ok {
		t.Error("declined confirm must not add NEW")
	}
}

func TestImportReplaceConfirmAccepted(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	_ = config.UpsertProfile(cfgPath, "p", config.Profile{Env: map[string]string{"OLD": "1"}}, false, false)
	accept := func(msg string, _ bool) (bool, error) {
		if !strings.Contains(msg, "remove 1 key") || !strings.Contains(msg, "OLD") {
			t.Errorf("confirm prompt missing count/key: %q", msg)
		}
		return true, nil
	}
	if _, err := app.ImportEnv(bytes.NewReader([]byte("NEW=2\n")), cfgPath, "p", "", app.ImportOptions{Replace: true, Confirm: accept}); err != nil {
		t.Fatal(err)
	}
	prof, _, _, _ := config.ReadProfile(cfgPath, "p")
	if _, ok := prof.Env["OLD"]; ok {
		t.Error("accepted confirm should remove OLD")
	}
	if prof.Env["NEW"] != "2" {
		t.Error("accepted confirm should add NEW")
	}
}

func TestImportReplaceConfirmNonInteractive(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	_ = config.UpsertProfile(cfgPath, "p", config.Profile{Env: map[string]string{"OLD": "1"}}, false, false)
	broken := func(string, bool) (bool, error) { return false, io.EOF }
	_, err := app.ImportEnv(bytes.NewReader([]byte("NEW=2\n")), cfgPath, "p", "", app.ImportOptions{Replace: true, Confirm: broken})
	if err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("expected --force hint on failed confirm, got: %v", err)
	}
	prof, _, _, _ := config.ReadProfile(cfgPath, "p")
	if _, ok := prof.Env["OLD"]; !ok {
		t.Error("failed confirm must not remove OLD")
	}
}

func TestImportReplaceForceSkipsConfirm(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	_ = config.UpsertProfile(cfgPath, "p", config.Profile{Env: map[string]string{"OLD": "1"}}, false, false)
	called := false
	never := func(string, bool) (bool, error) { called = true; return false, nil }
	if _, err := app.ImportEnv(bytes.NewReader([]byte("NEW=2\n")), cfgPath, "p", "", app.ImportOptions{Replace: true, Force: true, Confirm: never}); err != nil {
		t.Fatal(err)
	}
	if called {
		t.Error("confirm must not be called under --force")
	}
	prof, _, _, _ := config.ReadProfile(cfgPath, "p")
	if _, ok := prof.Env["OLD"]; ok {
		t.Error("--force should still remove OLD")
	}
}

func TestImportExtendsList(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := config.UpsertProfile(cfgPath, "a", config.Profile{Env: map[string]string{"K": "1"}}, false, false); err != nil {
		t.Fatal(err)
	}
	if err := config.UpsertProfile(cfgPath, "b", config.Profile{Env: map[string]string{"K": "2"}}, false, false); err != nil {
		t.Fatal(err)
	}
	envBytes := []byte("X=y\n")
	summary, err := app.ImportEnv(bytes.NewReader(envBytes), cfgPath, "p", "a,b", app.ImportOptions{})
	if err != nil {
		t.Fatalf("ImportEnv: %v", err)
	}
	if !strings.Contains(summary, "extends:") || !strings.Contains(summary, "→ a, b") {
		t.Errorf("create with --extends a,b should report multi-parent extends: %q", summary)
	}
	prof, _, ok, err := config.ReadProfile(cfgPath, "p")
	if err != nil || !ok {
		t.Fatalf("ReadProfile p: ok=%v err=%v", ok, err)
	}
	if !prof.Extends.Has("a") || !prof.Extends.Has("b") || len(prof.Extends) != 2 {
		t.Fatalf("p.Extends = %v, want [a b]", prof.Extends)
	}
}

func TestImportReplaceConfirmsUnsetClearing(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	_ = config.UpsertProfile(cfgPath, "p", config.Profile{Env: map[string]string{"FOO": "1"}, Unset: []string{"SECRET"}}, false, false)
	prompted := false
	accept := func(msg string, _ bool) (bool, error) {
		prompted = true
		if !strings.Contains(msg, "SECRET") {
			t.Errorf("confirm prompt must name the unset entries being cleared: %q", msg)
		}
		return true, nil
	}
	if _, err := app.ImportEnv(bytes.NewReader([]byte("FOO=1\n")), cfgPath, "p", "", app.ImportOptions{Replace: true, Confirm: accept}); err != nil {
		t.Fatal(err)
	}
	if !prompted {
		t.Fatal("identical env keys must still confirm when the unset list would be cleared")
	}
	prof, _, _, _ := config.ReadProfile(cfgPath, "p")
	if len(prof.Unset) != 0 {
		t.Fatalf("unset = %v, want cleared after an accepted confirm", prof.Unset)
	}
}

func TestImportReplaceDeclinedUnsetConfirmPreservesFence(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	_ = config.UpsertProfile(cfgPath, "p", config.Profile{Env: map[string]string{"FOO": "1"}, Unset: []string{"SECRET"}}, false, false)
	refuse := func(string, bool) (bool, error) { return false, nil }
	summary, err := app.ImportEnv(bytes.NewReader([]byte("FOO=1\n")), cfgPath, "p", "", app.ImportOptions{Replace: true, Confirm: refuse})
	if err != nil {
		t.Fatalf("declined confirm should not error: %v", err)
	}
	if summary != "" {
		t.Errorf("declined confirm should print nothing, got: %q", summary)
	}
	prof, _, _, _ := config.ReadProfile(cfgPath, "p")
	if len(prof.Unset) != 1 {
		t.Fatal("declined confirm must keep the fence intact")
	}
}

// TestImportMergeLiftsTheOwnUnset resolves against the real file the import
// just wrote. One copy may not both set and unset a key, so the import lifts
// the profile's own unset of an imported key; the change-set plan is what
// counts the lifted fences, so the import is handed the plan of the change
// set here, as the command hands it. The summary notes the lift, the file
// still loads, and the key reaches the resolved env.
func TestImportMergeLiftsTheOwnUnset(t *testing.T) {
	en := newCLI()
	global := en.importFixtureLayers(t)
	_ = config.UpsertProfile(global, "p", config.Profile{Unset: []string{"A"}}, false, false)
	en.globalFlags.configPath = global
	en.globalFlags.global = true
	en.globalFlags.noLocal = true
	ws := en.wsOf(nil)
	plan := func(changes []change.Change) ([]string, error) {
		res, err := profiles.Plan(ws, "p", profiles.Options{}, changes...)
		return res.Unfenced, err
	}
	resolve := func(name string) (config.Resolved, error) {
		view, err := config.LoadStack("", false, global)
		if err != nil {
			return config.Resolved{}, err
		}
		return view.Resolve([]string{name})
	}
	summary, err := app.ImportEnv(bytes.NewReader([]byte("A=1\nB=2\n")), global, "p", "", app.ImportOptions{Resolve: resolve, Plan: plan})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(summary, "+ A = 1") || !strings.Contains(summary, "unset A lifted") || strings.Contains(summary, "fenced") {
		t.Errorf("the lifted key must report as added with the lift noted, got:\n%s", summary)
	}
	if !strings.Contains(summary, "+ B = 2") {
		t.Errorf("an untouched key still reports as added, got:\n%s", summary)
	}
	r, err := resolve("p")
	if err != nil {
		t.Fatalf("the written file must load: %v", err)
	}
	if r.Env["A"] != "1" {
		t.Fatalf("A = %q, want the imported value", r.Env["A"])
	}
}

// TestImportSummaryNotesSkippedLines pins the loud-skip contract: lines the
// parser drops surface in the summary, so a half-landed import is never silent.
func TestImportSummaryNotesSkippedLines(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	r := strings.NewReader("A=1\nbad-name=2\nnoeq\nB=3\n")
	summary, err := app.ImportEnv(r, cfgPath, "a", "", app.ImportOptions{})
	if err != nil {
		t.Fatalf("ImportEnv: %v", err)
	}
	for _, want := range []string{"skipped 2 lines", "line 2 (invalid key name)", "line 3 (missing =)"} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary %q missing %q", summary, want)
		}
	}
}

// runImportCmd executes the import command against a fixture directory with
// the given flags, writing env into a local .env file. dir is the chdir root
// holding global.yaml; the caller has already wired globalFlags. Flags are
// parsed through the command's own flag set — calling RunE with raw args
// would leave the bound vars unset.
func (en *cli) runImportCmd(t *testing.T, envBody string, args ...string) error {
	t.Helper()
	envFile := filepath.Join(t.TempDir(), "vars.env")
	if err := os.WriteFile(envFile, []byte(envBody), 0o644); err != nil {
		t.Fatal(err)
	}
	savedExtends, savedReplace, savedForce := en.importExtends, en.importReplace, en.importForce
	t.Cleanup(func() { en.importExtends, en.importReplace, en.importForce = savedExtends, savedReplace, savedForce })
	if err := en.importCmd.ParseFlags(append([]string{envFile}, args...)); err != nil {
		t.Fatal(err)
	}
	return en.importCmd.RunE(&cobra.Command{}, en.importCmd.Flags().Args())
}

func (en *cli) importFixtureLayers(t *testing.T) string {
	t.Helper()
	en.saveGlobalFlags(t)

	dir := t.TempDir()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "global.yaml")
}

// TestImportExtendsSelfCycleRefused pins the cycle guard: import must refuse
// an extends value that loops, like add and edit do, instead of writing a
// profile that fails resolution later.
func TestImportExtendsSelfCycleRefused(t *testing.T) {
	en := newCLI()
	global := en.importFixtureLayers(t)
	if err := config.UpsertProfile(global, "a", config.Profile{Env: map[string]string{"A": "1"}}, false, false); err != nil {
		t.Fatal(err)
	}
	en.globalFlags.configPath = global
	en.globalFlags.global = true
	en.globalFlags.noLocal = true

	err := en.runImportCmd(t, "OWN=2\n", "a", "--extends", "a")
	if err == nil || !strings.Contains(err.Error(), "would create a cycle") {
		t.Fatalf("err=%v, want cycle refusal", err)
	}
	prof, _, _, _ := config.ReadProfile(global, "a")
	if prof.Env["OWN"] != "" {
		t.Fatalf("profile was written despite cycle refusal: %+v", prof)
	}
}

// TestImportExtendsParentFromOtherLayerAccepted pins the merged-view rule:
// a parent living only in the other layer is a valid extends target for
// import, exactly as it is for add and edit.
func TestImportExtendsParentFromOtherLayerAccepted(t *testing.T) {
	en := newCLI()
	global := en.importFixtureLayers(t)
	if err := config.UpsertProfile(global, "gparent", config.Profile{Env: map[string]string{"ROOT": "1"}}, false, false); err != nil {
		t.Fatal(err)
	}
	en.globalFlags.configPath = global
	en.globalFlags.global = false
	en.globalFlags.noLocal = false
	// A new profile goes to the user config unless pinned; this one is local.
	en.globalFlags.local = true

	if err := en.runImportCmd(t, "OWN=2\n", "child", "--extends", "gparent"); err != nil {
		t.Fatalf("merged-view parent rejected: %v", err)
	}
	local := store.LocalPath()
	prof, _, _, _ := config.ReadProfile(local, "child")
	if !prof.Extends.Has("gparent") {
		t.Fatalf("child.Extends = %q, want gparent", prof.Extends)
	}
}

// TestImportIntoRemoteNameNamesIt pins that a name only remote content provides
// is a patch target for import the way it is for add: the summary says which
// record it patches. The copy the import writes then owns the name, so the
// steady state — a base under an existing copy — is the same open item edit has.
func TestImportIntoRemoteNameNamesIt(t *testing.T) {
	en := newCLI()
	cfgPath, _ := en.remoteWriteFixture(t, "profiles:\n  base:\n    env:\n      OTHER: keep\n")
	out := captureStdout(t, func() {
		if err := en.runImportCmd(t, "A=1\n", "llm/base"); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, `✓ imported 1 var into "llm/base" in `+displayPath(cfgPath)+` — created
→ patches remote "llm": its content stays the base, these keys override it`) {
		t.Errorf("the import must name the remote it patches and the file:\n%s", out)
	}
	// The user config declares the record, so the patch copy goes there.
	if _, _, ok, _ := config.ReadProfile(cfgPath, "llm/base"); !ok {
		t.Fatal("the patch copy must land in the user config that declares the record")
	}
}

// TestImportRefusesGlobalInvisibleRecord pins the -g guard add and edit apply:
// a patch copy may land in the global file only when that file declares the
// record the name resolves through. Import wrote the copy regardless; the
// refusal is now add's, byte for byte, and the refusal writes nothing.
func TestImportRefusesGlobalInvisibleRecord(t *testing.T) {
	en := newCLI()
	globalPath, _ := en.remoteLocalOnlyFixture(t)
	err := en.runImportCmd(t, "A=1\n", "llm/ollama")
	const want = `profile "llm/ollama" comes from remote "llm" not declared by the global config; a global patch would resolve differently outside this directory — re-run without -g`
	if err == nil || err.Error() != want {
		t.Fatalf("a global import over a locally declared record must be refused with %q, got %v", want, err)
	}
	if _, _, ok, _ := config.ReadProfile(globalPath, "llm/ollama"); ok {
		t.Fatal("the refused import must not write the copy")
	}

	// The same record in the global file makes the copy mean what it means
	// here, so the import proceeds and names the remote.
	record := "remotes:\n  llm:\n    url: https://example.com/enver.yaml\n"
	if err := os.WriteFile(globalPath, []byte(record), 0o600); err != nil {
		t.Fatal(err)
	}
	out := captureStdout(t, func() {
		if err := en.runImportCmd(t, "A=1\n", "llm/ollama"); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, `patches remote "llm"`) {
		t.Errorf("a global import over a globally declared record must name the remote:\n%s", out)
	}
}

// TestImportIntoPatchedCopyKeepsTheNote pins the steady state the first import
// creates: the second import into the same name still reports the remote the
// copy patches, because the under-view keeps showing it under the copy.
func TestImportIntoPatchedCopyKeepsTheNote(t *testing.T) {
	en := newCLI()
	en.remoteWriteFixture(t, "profiles:\n  ollama:\n    env:\n      MODEL: glm\n")
	if err := en.runImportCmd(t, "MODEL=llama3\n", "llm/ollama"); err != nil {
		t.Fatal(err)
	}
	out := captureStdout(t, func() {
		if err := en.runImportCmd(t, "TEMP=0.7\n", "llm/ollama"); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, `patches remote "llm"`) {
		t.Fatalf("the second import must still name the remote under the copy:\n%s", out)
	}
}

// TestImportIntoPatchedCopyUnderFileKeepsTheNote pins the --file target: the
// file's own record and copy, the under-view skipping the file fold.
func TestImportIntoPatchedCopyUnderFileKeepsTheNote(t *testing.T) {
	en := newCLI()
	dir := chdirTemp(t)
	en.saveGlobalFlags(t)
	storeDir := filepath.Join(dir, ".enver", "team.yaml")
	if err := os.MkdirAll(storeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(storeDir, "llm.yaml"), []byte("profiles:\n  ollama:\n    env:\n      MODEL: glm\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(storeDir, "llm.meta"), []byte("url: https://example.com/team.yaml\npulled-at: 2026-11-15T10:00:00Z\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "team.yaml")
	if err := os.WriteFile(file, []byte("remotes:\n  llm:\n    url: https://example.com/team.yaml\nprofiles:\n  llm/ollama:\n    env:\n      MODEL: from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	en.globalFlags.file = file

	out := captureStdout(t, func() {
		if err := en.runImportCmd(t, "TEMP=0.7\n", "llm/ollama"); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, `patches remote "llm"`) {
		t.Fatalf("a --file import into an existing copy must name the remote:\n%s", out)
	}
}

// TestImportGlobalCopyOfLocalRecordStaysPlain pins the --global rule on an
// existing copy: no note for a record the global file does not declare, and
// none of the bootstrap's refusal.
func TestImportGlobalCopyOfLocalRecordStaysPlain(t *testing.T) {
	en := newCLI()
	globalPath, _ := en.remoteLocalOnlyFixture(t)
	en.saveGlobalFlags(t)
	en.globalFlags.global = true
	if err := config.UpsertProfile(globalPath, "llm/ollama", config.Profile{Env: map[string]string{"MODEL": "llama3"}}, false, true); err != nil {
		t.Fatal(err)
	}

	out := captureStdout(t, func() {
		if err := en.runImportCmd(t, "TEMP=0.7\n", "llm/ollama"); err != nil {
			t.Fatalf("an existing global copy must not be refused: %v", err)
		}
	})
	if strings.Contains(out, "patches remote") {
		t.Fatalf("a global copy of a locally declared record must not report a remote:\n%s", out)
	}
}

// TestImportGlobalCopyOfVisibleRecordKeepsTheNote pins the affirmative -g
// direction on an existing copy: when the global file declares the record the
// name resolves through, patchRemoteFor returns that record, so a -g import
// into the copy it holds names the remote rather than going plain.
func TestImportGlobalCopyOfVisibleRecordKeepsTheNote(t *testing.T) {
	en := newCLI()
	globalPath, _ := en.remoteLocalOnlyFixture(t)
	record := "remotes:\n  llm:\n    url: https://example.com/enver.yaml\n"
	if err := os.WriteFile(globalPath, []byte(record), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := config.UpsertProfile(globalPath, "llm/ollama", config.Profile{Env: map[string]string{"MODEL": "llama3"}}, false, true); err != nil {
		t.Fatal(err)
	}

	out := captureStdout(t, func() {
		if err := en.runImportCmd(t, "TEMP=0.7\n", "llm/ollama"); err != nil {
			t.Fatalf("a global import over a visible record must not be refused: %v", err)
		}
	})
	if !strings.Contains(out, `patches remote "llm"`) {
		t.Errorf("a global import over a globally declared record must name the remote:\n%s", out)
	}
}
