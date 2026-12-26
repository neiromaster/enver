package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/store"
	"github.com/spf13/cobra"
)

func TestValidateProfileName(t *testing.T) {
	good := []string{"a", "anth", "glm-2", "prod_db", "A1", "0base", "llm/ollama"}
	bad := []string{"", "-x", "x y", "x!", ".y", "café", "llm/a/b", "/x", "llm/", "llm//x", "llm/-x", "llm/café"}
	for _, n := range good {
		if err := validateProfileName(n); err != nil {
			t.Errorf("good name %q rejected: %v", n, err)
		}
	}
	for _, n := range bad {
		if err := validateProfileName(n); err == nil {
			t.Errorf("bad name %q accepted", n)
		}
	}
}

// TestAddCompletesExistingProfiles pins that add offers existing profile
// names like every other profile-argument mutator: an existing name is a
// valid re-seed for the extends/env flow.
func TestAddCompletesExistingProfiles(t *testing.T) {
	en := newCLI()
	path := writeTempConfig(t, "dev", map[string]string{"A": "1"}, nil, true)
	en.withGlobalConfig(t, path)

	cmd := &cobra.Command{}
	cmd.Flags().String("config", "", "")
	cmd.Flags().Bool("global", false, "")
	_ = cmd.Flags().Set("config", path)
	_ = cmd.Flags().Set("global", "true")

	if en.addCmd.ValidArgsFunction == nil {
		t.Fatal("add has no profile completion")
	}
	got, dir := en.addCmd.ValidArgsFunction(cmd, nil, "")
	if dir != cobra.ShellCompDirectiveNoFileComp {
		t.Fatalf("dir=%v, want NoFileComp", dir)
	}
	found := false
	for _, c := range got {
		if c == "dev" {
			found = true
		}
	}
	if !found {
		t.Fatalf("completions = %v, want dev", got)
	}
}

// TestPromptProfileNameReprompts pins the shared prompted-name contract:
// invalid input re-prompts instead of hard-erroring, and only a failed read
// (EOF) aborts. rename and duplicate lean on the same helper.
func TestPromptProfileNameReprompts(t *testing.T) {
	var titles []string
	inputs := []string{"  ", "bad name!", "  ok-name "}
	i := 0
	read := func(title string) (string, error) {
		titles = append(titles, title)
		v := inputs[i]
		i++
		return v, nil
	}

	got, ok := promptProfileName("New name", read)
	if !ok {
		t.Fatal("valid third input must return ok")
	}
	if got != "ok-name" {
		t.Fatalf("got %q, want trimmed ok-name", got)
	}
	if len(titles) != 3 {
		t.Errorf("prompted %d times, want 3 (re-prompt on invalid)", len(titles))
	}
	for _, ti := range titles {
		if ti != "New name" {
			t.Errorf("prompt title %q must follow the caller", ti)
		}
	}
}

func TestPromptProfileNameAbortsOnReadFailure(t *testing.T) {
	if _, ok := promptProfileName("New name", func(string) (string, error) {
		return "", io.EOF
	}); ok {
		t.Fatal("a failed read must abort, not re-prompt forever")
	}
}

// remoteWriteFixture lands a pulled remote's content together with a global file
// declaring its record, and returns the view a writer answers against. The
// cwd is the fixture's directory, so the local layer is store.LocalPath() and the
// remote's content sits where a re-pull would look for it.
func (en *cli) remoteWriteFixture(t *testing.T, content string) (cfgPath string, merged config.StackView) {
	t.Helper()
	dir := chdirTemp(t)
	en.saveGlobalFlags(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	rs := store.DefaultRemotes()

	if err := config.WriteRemoteContent(rs, "llm", []byte(content)); err != nil {
		t.Fatalf("write remote content: %v", err)
	}
	if err := config.WriteRemoteState(rs, "llm", config.RemoteState{URL: "https://example.com/enver.yaml", PulledAt: time.Now()}); err != nil {
		t.Fatalf("write remote state: %v", err)
	}
	cfgPath = filepath.Join(dir, "global.yaml")
	body := "remotes:\n  llm:\n    url: https://example.com/enver.yaml\n"
	if err := os.WriteFile(cfgPath, []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	en.globalFlags.configPath = cfgPath
	en.globalFlags.global = false
	en.globalFlags.noLocal = false
	merged, err := app.LoadStack(en.wsOf(nil).Opts)
	if err != nil {
		t.Fatalf("load merged: %v", err)
	}
	return cfgPath, merged
}

// TestAddBootstrapOverRemote pins add's patch placement: a profile that exists
// only as remote content is exactly what add creates a user-layer copy of, and
// the closing report says which remote it patches.
func TestAddBootstrapOverRemote(t *testing.T) {
	en := newCLI()
	const content = "profiles:\n  ollama:\n    env:\n      ~GH_TOKEN: remote-secret\n      MODEL: llama\n"
	_, merged := en.remoteWriteFixture(t, content)
	const name = "llm/ollama"

	if !merged.Has(name) {
		t.Fatalf("fixture premise: %q must resolve through the remote projection (%v)", name, merged.ProfileNames())
	}
	if !config.IsRemoteLayer(merged.Layer(name)) {
		t.Fatalf("fixture premise: %q must be remote-provided, layer = %q", name, merged.Layer(name))
	}
	target := store.LocalPath()
	targetCfg, err := config.LoadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := targetCfg.Profiles[name]; ok {
		t.Fatalf("fixture premise: the write target must not declare %q yet", name)
	}

	patchRemote, err := addPlacement(en.wsOf(nil), merged, targetCfg, target, name)
	if err != nil {
		t.Fatalf("a remote-provided name is the patch bootstrap, not a scope error: %v", err)
	}
	if patchRemote != "llm" {
		t.Fatalf("patchRemote = %q, want llm", patchRemote)
	}

	sum := addSummary(en.wsOf(nil), name, target, patchRemote, false)
	if !strings.Contains(sum, `remote "llm"`) || !strings.Contains(sum, "patches") {
		t.Fatalf("the summary must say the copy patches remote content:\n%s", sum)
	}
}

// TestAddRefusesCrossLayerShadow pins the scope rule: a name the other user layer
// already declares is not add's to copy, since a second, shadowing copy in this
// layer would override the user's own profile per key. The refusal is the shared
// scope hint, and the layer that owns the profile still writes it.
func TestAddRefusesCrossLayerShadow(t *testing.T) {
	en := newCLI()
	globalPath, localPath := en.twoLayers(t)
	en.globalFlags.noLocal = false
	const name = "llm/ollama"
	if err := config.UpsertProfile(globalPath, name, config.Profile{
		Env:    map[string]string{"MODEL": "x"},
		Marked: map[string]bool{"MODEL": true},
	}, false, false); err != nil {
		t.Fatal(err)
	}
	merged, err := app.LoadStack(en.wsOf(nil).Opts)
	if err != nil {
		t.Fatalf("load merged: %v", err)
	}
	if layer := merged.Layer(name); layer != config.LayerGlobal {
		t.Fatalf("fixture premise: %q must be the global layer's, got %q", name, layer)
	}
	targetCfg, err := config.LoadFile(localPath)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := addPlacement(en.wsOf(nil), merged, targetCfg, localPath, name); err == nil || !strings.Contains(err.Error(), "--global") {
		t.Fatalf("a name the global layer owns must be refused with the scope hint, got %v", err)
	}

	en.globalFlags.global = true
	globalCfg, err := config.LoadFile(globalPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := addPlacement(en.wsOf(nil), merged, globalCfg, globalPath, name); err != nil {
		t.Fatalf("the layer that owns the profile writes it: %v", err)
	}

	en.globalFlags.global = false
	if _, err := addPlacement(en.wsOf(nil), merged, targetCfg, localPath, "fresh"); err != nil {
		t.Fatalf("a name no layer declares must be writable: %v", err)
	}
}

// remoteLocalOnlyFixture lands a pulled remote's content and declares its record
// in the local .enver.yaml alone, which is what a -g write cannot see: the
// merged view the guard is answered against still carries the record, the
// global file the patch would land in does not.
func (en *cli) remoteLocalOnlyFixture(t *testing.T) (globalPath string, merged config.StackView) {
	t.Helper()
	dir := chdirTemp(t)
	en.saveGlobalFlags(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	rs := store.DefaultRemotes()

	if err := config.WriteRemoteContent(rs, "llm", []byte("profiles:\n  ollama:\n    env:\n      MODEL: llama\n")); err != nil {
		t.Fatalf("write remote content: %v", err)
	}
	if err := config.WriteRemoteState(rs, "llm", config.RemoteState{URL: "https://example.com/enver.yaml", PulledAt: time.Now()}); err != nil {
		t.Fatalf("write remote state: %v", err)
	}
	record := "remotes:\n  llm:\n    url: https://example.com/enver.yaml\n"
	if err := os.WriteFile(store.LocalPath(), []byte(record), 0o600); err != nil {
		t.Fatalf("write local config: %v", err)
	}
	allowIfLocal(t, store.LocalPath())
	globalPath = filepath.Join(dir, "global.yaml")
	en.globalFlags.configPath = globalPath
	en.globalFlags.global = true
	en.globalFlags.noLocal = false
	merged, err := app.LoadStack(en.wsOf(nil).Opts)
	if err != nil {
		t.Fatalf("load merged: %v", err)
	}
	return globalPath, merged
}

// TestAddPlacementRefusesGlobalInvisibleRecord pins the -g guard: a global patch
// may only be bootstrapped over a record the global file itself declares. When
// only the local file declares it, the same profile resolves through a record the
// global file does not have, so the global patch would mean something different
// outside this directory — the refusal says so and points at dropping -g. A
// global file declaring the same record keeps the bootstrap working.
func TestAddPlacementRefusesGlobalInvisibleRecord(t *testing.T) {
	en := newCLI()
	globalPath, merged := en.remoteLocalOnlyFixture(t)
	const name = "llm/ollama"
	if !merged.Has(name) {
		t.Fatalf("fixture premise: %q must resolve through the local record's projection (%v)", name, merged.ProfileNames())
	}
	targetCfg, err := config.LoadFile(globalPath)
	if err != nil {
		t.Fatalf("load target: %v", err)
	}
	if _, ok := targetCfg.Remotes["llm"]; ok {
		t.Fatal("fixture premise: the global target must not declare the record")
	}

	_, err = addPlacement(en.wsOf(nil), merged, targetCfg, globalPath, name)
	const want = `profile "llm/ollama" comes from remote "llm" not declared by the global config; a global patch would resolve differently outside this directory — re-run without -g`
	if err == nil || err.Error() != want {
		t.Fatalf("a global patch over a locally declared record must be refused with %q, got %v", want, err)
	}

	// The same record in the global file makes the patch mean what it means here,
	// so the bootstrap proceeds.
	if err := os.WriteFile(globalPath, []byte("remotes:\n  llm:\n    url: https://example.com/enver.yaml\n"), 0o600); err != nil {
		t.Fatalf("write global config: %v", err)
	}
	merged, err = app.LoadStack(en.wsOf(nil).Opts)
	if err != nil {
		t.Fatalf("load merged after declaring the record globally: %v", err)
	}
	targetCfg, err = config.LoadFile(globalPath)
	if err != nil {
		t.Fatalf("load target after declaring the record globally: %v", err)
	}
	patchRemote, err := addPlacement(en.wsOf(nil), merged, targetCfg, globalPath, name)
	if err != nil {
		t.Fatalf("a record the global file declares keeps the -g bootstrap working: %v", err)
	}
	if patchRemote != "llm" {
		t.Fatalf("patchRemote = %q, want llm", patchRemote)
	}
}

// TestAddReportRemoteNamesTheRemoteUnderACopy pins add's closing report on an
// existing copy: it names the remote the copy patches, and nothing for a name
// nothing provides.
func TestAddReportRemoteNamesTheRemoteUnderACopy(t *testing.T) {
	en := newCLI()
	en.remoteWriteFixture(t, "profiles:\n  ollama:\n    env:\n      MODEL: glm\n")
	target := store.LocalPath()
	if err := config.UpsertProfile(target, "llm/ollama", config.Profile{Env: map[string]string{"MODEL": "llama3"}}, false, true); err != nil {
		t.Fatal(err)
	}
	merged, err := app.LoadStack(en.wsOf(nil).Opts)
	if err != nil {
		t.Fatal(err)
	}
	targetCfg, err := config.LoadFile(target)
	if err != nil {
		t.Fatal(err)
	}

	remote, err := addReportRemote(en.wsOf(nil), stageFor(en.wsOf(nil), merged), targetCfg, "llm/ollama", "")
	if err != nil || remote != "llm" {
		t.Fatalf("report remote = %q err = %v, want llm", remote, err)
	}
	if remote, err := addReportRemote(en.wsOf(nil), stageFor(en.wsOf(nil), merged), targetCfg, "llm/ollama", "bootstrap-wins"); err != nil || remote != "bootstrap-wins" {
		t.Fatalf("a bootstrap placement must pass through: %q %v", remote, err)
	}
	if remote, err := addReportRemote(en.wsOf(nil), stageFor(en.wsOf(nil), merged), targetCfg, "fresh", ""); err != nil || remote != "" {
		t.Fatalf("a new name reports no remote: %q %v", remote, err)
	}
}
