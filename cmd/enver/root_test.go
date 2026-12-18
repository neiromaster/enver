package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/render"
	"github.com/neiromaster/enver/internal/store"
	"github.com/neiromaster/enver/internal/ui"
	"github.com/spf13/cobra"
)

// TestWriteTarget covers the write-scope rule: local .enver.yaml in cwd by
// default, the global config under --global (honoring --config).
func TestWriteTarget(t *testing.T) {
	en := newCLI()
	en.saveGlobalFlags(t)

	// EvalSymlinks: on macOS t.TempDir() returns /var/... but Getwd resolves the
	// /var → /private/var symlink, so compare against the resolved path.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}

	en.globalFlags.configPath = ""
	en.globalFlags.global = false
	if got, want := en.wsOf(nil).WriteTarget(), filepath.Join(dir, store.LocalFilename); got != want {
		t.Fatalf("local target = %q, want %q", got, want)
	}

	en.globalFlags.global = true
	if got, want := en.wsOf(nil).WriteTarget(), store.GlobalPath(""); got != want {
		t.Fatalf("global target = %q, want %q", got, want)
	}

	en.globalFlags.configPath = "/custom/g.yaml"
	if got := en.wsOf(nil).WriteTarget(); got != "/custom/g.yaml" {
		t.Fatalf("--config override ignored on global target: %q", got)
	}
}

func TestApplyChdir(t *testing.T) {
	en := newCLI()
	en.saveGlobalFlags(t)

	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}

	// Empty --chdir leaves cwd untouched.
	en.globalFlags.chdir = ""
	if err := en.applyChdir(); err != nil {
		t.Fatalf("applyChdir() with empty chdir: %v", err)
	}
	if got, _ := os.Getwd(); got != wd {
		t.Fatalf("cwd changed to %q despite empty --chdir", got)
	}

	// Non-empty --chdir switches, and LocalPath resolves under it.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Restore cwd before TempDir's cleanup removes dir: cleanups run LIFO, and
	// Windows cannot remove a directory that is still the process cwd.
	t.Cleanup(func() { _ = os.Chdir(wd) })
	en.globalFlags.chdir = dir
	if err := en.applyChdir(); err != nil {
		t.Fatalf("applyChdir(): %v", err)
	}
	if got, _ := os.Getwd(); got != dir {
		t.Fatalf("cwd = %q, want %q", got, dir)
	}
	if got, want := store.LocalPath(), filepath.Join(dir, store.LocalFilename); got != want {
		t.Fatalf("LocalPath after chdir = %q, want %q", got, want)
	}

	// A bogus directory surfaces as an error.
	en.globalFlags.chdir = filepath.Join(dir, "does-not-exist")
	if err := en.applyChdir(); err == nil {
		t.Fatal("applyChdir() into a missing directory should fail")
	}
}

// TestCompletionAppliesChdir pins that --chdir reaches profile completion.
// PersistentPreRunE (which applies chdir for normal runs) does not run during
// shell completion, so the completion functions must apply it themselves.
func TestCompletionAppliesChdir(t *testing.T) {
	en := newCLI()
	en.saveGlobalFlags(t)

	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}

	proj, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := config.UpsertProfile(filepath.Join(proj, store.LocalFilename), "projdev", config.Profile{Env: map[string]string{"A": "1"}}, false, false); err != nil {
		t.Fatal(err)
	}

	// Neutral cwd with no local config; --chdir points at the project.
	neutral, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Restore cwd before TempDir's cleanup removes the dirs: cleanups run LIFO,
	// and Windows cannot remove a directory that is still the process cwd.
	t.Cleanup(func() { _ = os.Chdir(wd) })
	if err := os.Chdir(neutral); err != nil {
		t.Fatal(err)
	}
	en.globalFlags.chdir = proj

	cmd := &cobra.Command{}
	cmd.Flags().String("config", "", "")
	cmd.Flags().Bool("global", false, "")
	cmd.Flags().Bool("no-local", false, "")

	got, directive := en.completeProfileInTarget(cmd, nil, "")
	if directive != cobra.ShellCompDirectiveNoFileComp {
		t.Fatalf("directive = %v, want NoFileComp", directive)
	}
	if len(got) != 1 || got[0] != "projdev" {
		t.Fatalf("completion = %v, want [projdev] (from --chdir target)", got)
	}
}

// TestNotFoundInTargetHintsRemotePatch pins the miss a remote-only name produces:
// remote content is a read-only base, so the writer's remedy is a patch copy in
// the user layer, and the hint names both the remote and the command that makes
// one. A name no layer provides keeps the plain miss.
func TestNotFoundInTargetHintsRemotePatch(t *testing.T) {
	en := newCLI()
	_, merged := en.remoteWriteFixture(t, "profiles:\n  ollama:\n    env:\n      MODEL: llama\n")
	const name = "llm/ollama"
	if !merged.Has(name) {
		t.Fatalf("fixture premise: %q must resolve through the remote projection (%v)", name, merged.ProfileNames())
	}

	err := notFoundInTarget(en.wsOf(nil), name, store.LocalPath(), "default")
	if err == nil {
		t.Fatal("a remote-only name must not resolve in the write target")
	}
	// The refusal names the remote in its fact and carries the command that
	// makes a patch copy as its next step, apart from the fact.
	for _, want := range []string{`remote "llm"`, "add a patch copy first"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want it to carry %q", err, want)
		}
	}
	if text := err.Error(); strings.Contains(text, "enver ") {
		t.Fatalf("the command is the next step, not part of the fact: %q", text)
	}
	step, ok := apperr.HintOf(err)
	if !ok || step.Run == nil || !strings.HasPrefix(render.Command(step.Run, sessionOf(en.wsOf(nil))), "enver add ") || step.Run.Args[0] != name {
		t.Fatalf("next step = %+v, want the add of %s", step, name)
	}

	if err := notFoundInTarget(en.wsOf(nil), "ghost", store.LocalPath(), "default"); err == nil || err.Error() != `profile "ghost" not found` {
		t.Fatalf("a name no layer provides must keep the plain miss, got %v", err)
	}

	// The patch copy lands in the write target, so the step carries the scope
	// flag the refused write carried.
	en.globalFlags.global = true
	err = notFoundInTarget(en.wsOf(nil), name, store.GlobalPath(en.globalFlags.configPath), "default")
	step, ok = apperr.HintOf(err)
	if err == nil || !ok || !slices.Equal(step.Run.Args, []string{"-g", name}) {
		t.Fatalf("a global-scope miss must point at the scoped patch copy, got %v (step %+v)", err, step)
	}
}

func TestTargetLayer(t *testing.T) {
	en := newCLI()
	en.saveGlobalFlags(t)
	cases := []struct {
		file   string
		global bool
		want   string
	}{
		{"", false, config.LayerLocal},
		{"", true, config.LayerGlobal},
		{"team.yaml", true, config.LayerFile},
	}
	for _, c := range cases {
		en.globalFlags.file, en.globalFlags.global = c.file, c.global
		if got := en.wsOf(nil).TargetLayer(); got != c.want {
			t.Fatalf("targetLayer(file=%q, global=%v) = %q, want %q", c.file, c.global, got, c.want)
		}
	}
}

// TestPatchRemoteForSeesTheRemoteUnderACopy pins the shared seam: a bootstrap
// names the remote from the merged view, an existing copy from the under-view,
// and a name nothing provides gets nothing.
func TestPatchRemoteForSeesTheRemoteUnderACopy(t *testing.T) {
	en := newCLI()
	_, merged := en.remoteWriteFixture(t, "profiles:\n  ollama:\n    env:\n      MODEL: glm\n")
	const name = "llm/ollama"
	target := store.LocalPath()
	targetCfg, err := config.LoadFile(target)
	if err != nil {
		t.Fatal(err)
	}

	view := underViewFor(stageFor(en.wsOf(nil), merged), name, true)
	if remote, err := patchRemoteFor(en.wsOf(nil), view, targetCfg, name, true); err != nil || remote != "llm" {
		t.Fatalf("bootstrap: remote = %q err = %v, want llm", remote, err)
	}

	under := stageFor(en.wsOf(nil), merged)
	if err := commitAdd(en.wsOf(nil), target, name, nil, []ui.EnvEntry{{Key: "MODEL", Value: "llama3"}}, under, targetCfg, false); err != nil {
		t.Fatal(err)
	}
	merged, err = app.LoadStack(en.wsOf(nil).Opts)
	if err != nil {
		t.Fatal(err)
	}
	if got := merged.Layer(name); got != config.LayerLocal {
		t.Fatalf("control: the copy must own the name now, layer = %q", got)
	}
	targetCfg, err = config.LoadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	view = underViewFor(stageFor(en.wsOf(nil), merged), name, false)
	if got := view.Layer(name); got != "remote:llm" {
		t.Fatalf("under-view layer = %q, want remote:llm", got)
	}
	if remote, err := patchRemoteFor(en.wsOf(nil), view, targetCfg, name, false); err != nil || remote != "llm" {
		t.Fatalf("steady: remote = %q err = %v, want llm", remote, err)
	}

	fresh := underViewFor(stageFor(en.wsOf(nil), merged), "fresh", false)
	if remote, err := patchRemoteFor(en.wsOf(nil), fresh, targetCfg, "fresh", false); err != nil || remote != "" {
		t.Fatalf("a name nothing provides: remote = %q err = %v, want none", remote, err)
	}
}

// TestPatchRemoteForRefusesOnlyABootstrap pins the --global rule: a record the
// global file does not declare is refused on a bootstrap and simply yields no
// base once the global file already holds the copy.
func TestPatchRemoteForRefusesOnlyABootstrap(t *testing.T) {
	en := newCLI()
	globalPath, merged := en.remoteLocalOnlyFixture(t)
	const name = "llm/ollama"
	en.saveGlobalFlags(t)
	en.globalFlags.global = true

	targetCfg, err := config.LoadFile(globalPath)
	if err != nil {
		t.Fatal(err)
	}
	view := underViewFor(stageFor(en.wsOf(nil), merged), name, true)
	if _, err := patchRemoteFor(en.wsOf(nil), view, targetCfg, name, true); err == nil || !strings.Contains(err.Error(), "not declared by the global config") {
		t.Fatalf("a bootstrap over a locally declared record must be refused, got %v", err)
	}

	if err := config.UpsertProfile(globalPath, name, config.Profile{Env: map[string]string{"MODEL": "llama3"}}, false, true); err != nil {
		t.Fatal(err)
	}
	targetCfg, err = config.LoadFile(globalPath)
	if err != nil {
		t.Fatal(err)
	}
	merged, err = app.LoadStack(en.wsOf(nil).Opts)
	if err != nil {
		t.Fatal(err)
	}
	view = underViewFor(stageFor(en.wsOf(nil), merged), name, false)
	if remote, err := patchRemoteFor(en.wsOf(nil), view, targetCfg, name, false); err != nil || remote != "" {
		t.Fatalf("an existing global copy of an invisible record gets no base: remote = %q err = %v", remote, err)
	}
}

// TestRemoteBackdropResolvesPatchedParents pins the merged-view ruling for the
// under-view: with a copy of llm/prod in the target, the base drops that copy
// alone and resolves the remote's chain through the user's patch of its parent,
// so the backdrop is the base the copy really overrides.
func TestRemoteBackdropResolvesPatchedParents(t *testing.T) {
	en := newCLI()
	en.remoteWriteFixture(t, "profiles:\n  base:\n    env:\n      HOST: http://remote\n  prod:\n    extends: base\n    env:\n      MODEL: glm\n")
	if err := os.WriteFile(store.LocalPath(), []byte("profiles:\n  llm/base:\n    env:\n      HOST: http://patched\n  llm/prod:\n    env:\n      MODEL: llama3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	allowIfLocal(t, store.LocalPath())
	merged, err := app.LoadStack(en.wsOf(nil).Opts)
	if err != nil {
		t.Fatal(err)
	}
	if got := merged.Layer("llm/prod"); got != config.LayerLocal {
		t.Fatalf("control: the copy must own llm/prod in the merged view, layer = %q", got)
	}
	view := underViewFor(stageFor(en.wsOf(nil), merged), "llm/prod", false)
	env, marked, warns := remoteBackdrop(en.wsOf(nil), view, "llm/prod")
	if env["HOST"] != "http://patched" || env["MODEL"] != "glm" {
		t.Fatalf("backdrop = %v, want the patched parent's HOST under the remote's MODEL, the copy dropped", env)
	}
	if marked != nil || warns != nil {
		t.Fatalf("a plain backdrop carries no marks or warnings: %v %v", marked, warns)
	}
}
