package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/store"
	"github.com/spf13/cobra"
)

// Write-target integration tests: with the layer pinned by --local or
// --global, each mutator writes that file and never leaks to the other layer.
// (Unpinned, a write follows the layer holding the profile; the e2e tests
// cover that rule.) add/edit are interactive-only (see noninteractive_test.go).

// chdirTemp chdir to a temp dir, resolving the macOS /var symlink so LocalPath() holds.
func chdirTemp(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
	return dir
}

// saveGlobalFlags snapshots the package globalFlags and clears the hint text
// derived from it on cleanup: a test that applies flags would otherwise leave
// the next one a hint naming its temp directory. Clearing rather than restoring
// keeps a taint from one test out of every test that follows it.
func (en *cli) saveGlobalFlags(t *testing.T) {
	t.Helper()
	saved := en.globalFlags
	t.Cleanup(func() { en.globalFlags = saved })
}

// twoLayers builds distinct global and local files, each with profile "p" (A=g
// in global, A=l in local). noLocal makes the merged read deterministic; the
// caller picks the write target via globalFlags.global.
func (en *cli) twoLayers(t *testing.T) (globalPath, localPath string) {
	t.Helper()
	dir := chdirTemp(t)
	en.saveGlobalFlags(t)
	globalPath = filepath.Join(dir, "global.yaml")
	localPath = store.LocalPath()
	if err := config.UpsertProfile(globalPath, "p", config.Profile{Env: map[string]string{"A": "g"}}, false, false); err != nil {
		t.Fatalf("global upsert: %v", err)
	}
	if err := config.UpsertProfile(localPath, "p", config.Profile{Env: map[string]string{"A": "l"}}, false, false); err != nil {
		t.Fatalf("local upsert: %v", err)
	}
	en.globalFlags.configPath = globalPath
	en.globalFlags.noLocal = true
	return globalPath, localPath
}

func profileExists(path, name string) bool {
	_, _, ok, _ := config.ReadProfile(path, name)
	return ok
}

func profileDefault(path, name string) bool {
	_, isDefault, _, _ := config.ReadProfile(path, name)
	return isDefault
}

func profileEnv(path, name, key string) string {
	prof, _, _, _ := config.ReadProfile(path, name)
	return prof.Env[key]
}

// targetAndOther returns the write target (the file the command should mutate)
// and the other layer (which must stay unchanged), given the --global choice.
func targetAndOther(global bool, globalPath, localPath string) (target, other string) {
	if global {
		return globalPath, localPath
	}
	return localPath, globalPath
}

func TestDuplicateWriteTarget(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	for _, global := range []bool{false, true} {
		name := "local"
		if global {
			name = "global"
		}
		t.Run(name, func(t *testing.T) {
			gPath, lPath := en.twoLayers(t)
			en.globalFlags.global, en.globalFlags.local = global, !global
			if err := en.duplicateCmd.RunE(&cobra.Command{}, []string{"p", "q"}); err != nil {
				t.Fatalf("duplicate: %v", err)
			}
			target, other := targetAndOther(global, gPath, lPath)
			if !profileExists(target, "q") {
				t.Fatalf("q should be in %s", target)
			}
			if profileExists(other, "q") {
				t.Fatalf("q must not leak into %s", other)
			}
		})
	}
}

// TestDuplicateSourceInOtherLayerHintsAtIt pins that a source only the other
// layer holds is refused with the layer that holds it, whatever decides the
// absence: with the layer pinned the file asked holds no copy, and a bare
// "not found" would send the user looking in the file they named.
func TestDuplicateSourceInOtherLayerHintsAtIt(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	for _, global := range []bool{false, true} {
		name := "local pinned, source global"
		if global {
			name = "global pinned, source local"
		}
		t.Run(name, func(t *testing.T) {
			gPath, lPath := en.twoLayers(t)
			_, source := targetAndOther(global, gPath, lPath)
			if err := config.UpsertProfile(source, "origin", config.Profile{Env: map[string]string{"A": "1"}}, false, false); err != nil {
				t.Fatalf("upsert origin into %s: %v", source, err)
			}
			en.globalFlags.global, en.globalFlags.local = global, !global

			err := en.duplicateCmd.RunE(&cobra.Command{}, []string{"origin", "copy"})
			if err == nil {
				t.Fatal("a source the pinned file does not hold must be refused")
			}
			if got := apperr.CodeOf(err); got != apperr.Config {
				t.Fatalf("the refusal is a configuration problem: code %d, want %d (err: %v)", got, apperr.Config, err)
			}
			want := `profile "origin" not found in local .enver.yaml; it is global — pass --global (-g)`
			if global {
				want = `profile "origin" not found in global config; it is local — run without --global`
			}
			if err.Error() != want {
				t.Fatalf("the refusal must name the layer that holds the source:\n got: %v\nwant: %s", err, want)
			}
			if profileExists(source, "copy") {
				t.Fatalf("nothing may be written into the layer that holds the source: %s", source)
			}
		})
	}
}

func TestRenameWriteTarget(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	for _, global := range []bool{false, true} {
		name := "local"
		if global {
			name = "global"
		}
		t.Run(name, func(t *testing.T) {
			gPath, lPath := en.twoLayers(t)
			en.globalFlags.global, en.globalFlags.local = global, !global
			if err := en.renameCmd.RunE(&cobra.Command{}, []string{"p", "q"}); err != nil {
				t.Fatalf("rename: %v", err)
			}
			target, other := targetAndOther(global, gPath, lPath)
			if !profileExists(target, "q") || profileExists(target, "p") {
				t.Fatalf("target should have q (not p): target=%s", target)
			}
			if !profileExists(other, "p") || profileExists(other, "q") {
				t.Fatalf("other layer must keep p (not q): other=%s", other)
			}
		})
	}
}

func TestRemoveWriteTarget(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	prev := en.removeYes
	en.removeYes = true
	t.Cleanup(func() { en.removeYes = prev })
	for _, global := range []bool{false, true} {
		name := "local"
		if global {
			name = "global"
		}
		t.Run(name, func(t *testing.T) {
			gPath, lPath := en.twoLayers(t)
			en.globalFlags.global, en.globalFlags.local = global, !global
			if err := en.removeCmd.RunE(&cobra.Command{}, []string{"p"}); err != nil {
				t.Fatalf("remove: %v", err)
			}
			target, other := targetAndOther(global, gPath, lPath)
			if profileExists(target, "p") {
				t.Fatalf("p should be removed from %s", target)
			}
			if !profileExists(other, "p") {
				t.Fatalf("p must remain in the other layer %s", other)
			}
		})
	}
}

// TestRemoveRefusesWhenExtendedFromOtherLayer pins that a profile another
// layer extends is not removed while that child still names it: the file is
// rewritten alone, so the child would be left pointing at nothing.
func TestRemoveRefusesWhenExtendedFromOtherLayer(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	prev := en.removeYes
	en.removeYes = true
	t.Cleanup(func() { en.removeYes = prev })
	for _, global := range []bool{false, true} {
		name := "parent local, child global"
		if global {
			name = "parent global, child local"
		}
		t.Run(name, func(t *testing.T) {
			gPath, lPath := en.twoLayers(t)
			parent, childFile := targetAndOther(global, gPath, lPath)
			if err := config.UpsertProfile(childFile, "kid", config.Profile{Extends: config.Extends{"p"}}, false, false); err != nil {
				t.Fatalf("upsert kid into %s: %v", childFile, err)
			}
			en.globalFlags.global, en.globalFlags.local = global, !global
			// Both layers are read: the child that extends the profile is in the other one.
			en.globalFlags.noLocal = false
			before, err := os.ReadFile(parent)
			if err != nil {
				t.Fatal(err)
			}

			err = en.removeCmd.RunE(&cobra.Command{}, []string{"p"})
			if err == nil {
				t.Fatal("a profile another layer extends must not be removed")
			}
			want := `refusing to remove "p": extended by [kid]; repoint or remove those first`
			if err.Error() != want {
				t.Fatalf("the refusal must name the profiles that extend it:\n got: %v\nwant: %s", err, want)
			}
			after, err := os.ReadFile(parent)
			if err != nil {
				t.Fatal(err)
			}
			if string(after) != string(before) {
				t.Fatalf("the file was rewritten despite the refusal:\n%s", after)
			}
		})
	}
}

func TestDefaultWriteTarget(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	for _, global := range []bool{false, true} {
		name := "local"
		if global {
			name = "global"
		}
		t.Run(name, func(t *testing.T) {
			gPath, lPath := en.twoLayers(t)
			en.globalFlags.global, en.globalFlags.local = global, !global
			if err := en.defaultCmd.RunE(&cobra.Command{}, []string{"p"}); err != nil {
				t.Fatalf("default: %v", err)
			}
			target, other := targetAndOther(global, gPath, lPath)
			if !profileDefault(target, "p") {
				t.Fatalf("p should be the default in %s", target)
			}
			if profileDefault(other, "p") {
				t.Fatalf("default must not flip in the other layer %s", other)
			}
		})
	}
}

func TestImportWriteTarget(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	for _, global := range []bool{false, true} {
		name := "local"
		if global {
			name = "global"
		}
		t.Run(name, func(t *testing.T) {
			gPath, lPath := en.twoLayers(t)
			en.globalFlags.global, en.globalFlags.local = global, !global
			if err := en.importCmd.RunE(&cobra.Command{}, []string{writeEnvFile(t), "newprof"}); err != nil {
				t.Fatalf("import: %v", err)
			}
			target, other := targetAndOther(global, gPath, lPath)
			if profileEnv(target, "newprof", "X") != "1" {
				t.Fatalf("newprof should be imported into %s", target)
			}
			if profileExists(other, "newprof") {
				t.Fatalf("newprof must not leak into %s", other)
			}
		})
	}
}

func TestEncryptWriteTarget(t *testing.T) {
	en := newCLI()
	dir := chdirTemp(t)
	en.saveGlobalFlags(t)
	keyPath := filepath.Join(dir, "key")
	if err := store.GenerateKey(keyPath, true); err != nil {
		t.Fatalf("generate key: %v", err)
	}
	en.globalFlags.keyPath = keyPath

	gPath := filepath.Join(dir, "global.yaml")
	lPath := store.LocalPath()
	if err := config.UpsertProfile(gPath, "p", config.Profile{Env: map[string]string{"A": "g"}}, false, false); err != nil {
		t.Fatal(err)
	}
	if err := config.UpsertProfile(lPath, "p", config.Profile{Env: map[string]string{"A": "l"}}, false, false); err != nil {
		t.Fatal(err)
	}
	en.globalFlags.configPath = gPath
	en.globalFlags.noLocal = true

	for _, global := range []bool{false, true} {
		name := "local"
		if global {
			name = "global"
		}
		t.Run(name, func(t *testing.T) {
			// Re-create both layers so each subtest starts from plaintext.
			_ = config.UpsertProfile(gPath, "p", config.Profile{Env: map[string]string{"A": "g"}}, false, true)
			_ = config.UpsertProfile(lPath, "p", config.Profile{Env: map[string]string{"A": "l"}}, false, true)
			en.globalFlags.global, en.globalFlags.local = global, !global
			cmd := &cobra.Command{}
			cmd.Flags().Bool("all", false, "")
			_ = cmd.Flags().Set("all", "true")
			if err := en.encryptCmd.RunE(cmd, nil); err != nil {
				t.Fatalf("encrypt: %v", err)
			}
			target, other := targetAndOther(global, gPath, lPath)
			if !strings.HasPrefix(profileEnv(target, "p", "A"), "enc:") {
				t.Fatalf("target %s value should be encrypted: %q", target, profileEnv(target, "p", "A"))
			}
			if strings.HasPrefix(profileEnv(other, "p", "A"), "enc:") {
				t.Fatalf("other layer %s must stay plaintext: %q", other, profileEnv(other, "p", "A"))
			}
		})
	}
}

// TestCompleteProfileMergedForReads pins #3: read commands get merged completion,
// so global-only profiles are suggested even with no local .enver.yaml.
func TestCompleteProfileMergedForReads(t *testing.T) {
	en := newCLI()
	dir := chdirTemp(t)
	en.saveGlobalFlags(t)
	gPath := filepath.Join(dir, "global.yaml")
	if err := config.UpsertProfile(gPath, "dev", config.Profile{Env: map[string]string{"A": "1"}}, false, false); err != nil {
		t.Fatal(err)
	}
	// No local .enver.yaml in dir -- a global-only setup, the default layout.
	cmd := &cobra.Command{}
	cmd.Flags().String("config", "", "")
	cmd.Flags().Bool("no-local", false, "")
	_ = cmd.Flags().Set("config", gPath)

	got, directive := en.completeProfile(cmd, nil, "")
	if directive != cobra.ShellCompDirectiveNoFileComp {
		t.Fatalf("directive=%v, want NoFileComp", directive)
	}
	if len(got) != 1 || got[0] != "dev" {
		t.Fatalf("completeProfile = %v, want [dev] from the merged view", got)
	}
}
