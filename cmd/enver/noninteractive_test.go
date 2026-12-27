package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/config"
	"github.com/spf13/cobra"
)

// Force interactive=false explicitly rather than relying on go test's stdin.
func (en *cli) setNonInteractive(t *testing.T) {
	t.Helper()
	prev := en.interactive
	en.interactive = func() bool { return false }
	t.Cleanup(func() { en.interactive = prev })
}

func writeEnvFile(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "in.env")
	if err := os.WriteFile(p, []byte("X=1\n"), 0o600); err != nil {
		t.Fatalf("write env file: %v", err)
	}
	return p
}

func TestAddNonInteractiveErrors(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	en.withGlobalConfig(t, writeTempConfig(t, "p", map[string]string{"A": "1"}, nil, false))

	if err := en.doAdd(&cobra.Command{}, nil); err == nil || !strings.Contains(err.Error(), "interactive") {
		t.Fatalf("expected interactive error, got: %v", err)
	}
	// A name argument does not make add non-interactive; var entry is a TUI flow.
	if err := en.doAdd(&cobra.Command{}, []string{"q"}); err == nil {
		t.Fatal("add with a name arg must still error when non-interactive")
	}
}

func TestEditNonInteractiveErrors(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	en.withGlobalConfig(t, writeTempConfig(t, "p", map[string]string{"A": "1"}, nil, false))

	if err := en.doEdit(&cobra.Command{}, nil); err == nil || !strings.Contains(err.Error(), "interactive") {
		t.Fatalf("expected interactive error, got: %v", err)
	}
	if err := en.doEdit(&cobra.Command{}, []string{"p"}); err == nil {
		t.Fatal("edit with a profile arg must still error when non-interactive")
	}
}

func TestRemoveNonInteractiveMissingProfile(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	en.withGlobalConfig(t, writeTempConfig(t, "p", map[string]string{"A": "1"}, nil, false))
	prev := en.removeYes
	en.removeYes = false
	t.Cleanup(func() { en.removeYes = prev })

	if err := en.removeCmd.RunE(&cobra.Command{}, nil); err == nil || !strings.Contains(err.Error(), "profile name required") {
		t.Fatalf("expected profile-name-required error, got: %v", err)
	}
}

func TestRemoveNonInteractiveNeedsYes(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	en.withGlobalConfig(t, writeTempConfig(t, "p", map[string]string{"A": "1"}, nil, false))
	prev := en.removeYes
	en.removeYes = false
	t.Cleanup(func() { en.removeYes = prev })

	if err := en.removeCmd.RunE(&cobra.Command{}, []string{"p"}); err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("expected --yes hint, got: %v", err)
	}
}

func TestRemoveNonInteractiveWithYesWorks(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	path := writeTempConfig(t, "p", map[string]string{"A": "1"}, nil, false)
	en.withGlobalConfig(t, path)
	prev := en.removeYes
	en.removeYes = true
	t.Cleanup(func() { en.removeYes = prev })

	if err := en.removeCmd.RunE(&cobra.Command{}, []string{"p"}); err != nil {
		t.Fatalf("non-interactive remove with --yes should work: %v", err)
	}
	if _, _, ok, _ := config.ReadProfile(en.globalFlags.configPath, "p"); ok {
		t.Fatal("profile should have been removed")
	}
}

func TestImportNonInteractiveMissingProfile(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	en.withGlobalConfig(t, writeTempConfig(t, "p", map[string]string{"A": "1"}, nil, false))

	if err := en.importCmd.RunE(&cobra.Command{}, []string{writeEnvFile(t)}); err == nil || !strings.Contains(err.Error(), "profile name required") {
		t.Fatalf("expected profile-name-required error, got: %v", err)
	}
}

func TestImportNonInteractiveWithProfileWorks(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	en.withGlobalConfig(t, writeTempConfig(t, "p", map[string]string{"A": "1"}, nil, false))

	if err := en.importCmd.RunE(&cobra.Command{}, []string{writeEnvFile(t), "newprof"}); err != nil {
		t.Fatalf("non-interactive import with profile should work: %v", err)
	}
	prof, _, ok, _ := config.ReadProfile(en.globalFlags.configPath, "newprof")
	if !ok || prof.Env["X"] != "1" {
		t.Fatalf("profile not imported: %+v ok=%v", prof, ok)
	}
}

func TestKeygenNonInteractiveErrors(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	prev := en.keygenRandom
	en.keygenRandom = false
	t.Cleanup(func() { en.keygenRandom = prev })

	if err := en.keygenCmd.RunE(&cobra.Command{}, nil); err == nil || err.Error() != "keygen is interactive; use --random" {
		t.Fatalf("expected the interactive-only refusal, got: %v", err)
	}
}

func TestRenameNonInteractiveMissingArgs(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	en.withGlobalConfig(t, writeTempConfig(t, "p", map[string]string{"A": "1"}, nil, false))

	if err := en.renameCmd.RunE(&cobra.Command{}, nil); err == nil || !strings.Contains(err.Error(), "profile name required") {
		t.Fatalf("expected profile-name-required, got: %v", err)
	}
	if err := en.renameCmd.RunE(&cobra.Command{}, []string{"p"}); err == nil || !strings.Contains(err.Error(), "new name required") {
		t.Fatalf("expected new-name-required, got: %v", err)
	}
}

func TestRenameNonInteractiveWorks(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	en.withGlobalConfig(t, writeTempConfig(t, "p", map[string]string{"A": "1"}, nil, false))

	if err := en.renameCmd.RunE(&cobra.Command{}, []string{"p", "q"}); err != nil {
		t.Fatalf("non-interactive rename should work: %v", err)
	}
	if _, _, ok, _ := config.ReadProfile(en.globalFlags.configPath, "q"); !ok {
		t.Fatal("profile should have been renamed to q")
	}
}

func TestDuplicateNonInteractiveMissingArgs(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	en.withGlobalConfig(t, writeTempConfig(t, "p", map[string]string{"A": "1"}, nil, false))

	if err := en.duplicateCmd.RunE(&cobra.Command{}, nil); err == nil || !strings.Contains(err.Error(), "profile name required") {
		t.Fatalf("expected profile-name-required, got: %v", err)
	}
	if err := en.duplicateCmd.RunE(&cobra.Command{}, []string{"p"}); err == nil || !strings.Contains(err.Error(), "new name required") {
		t.Fatalf("expected new-name-required, got: %v", err)
	}
}

func TestDuplicateNonInteractiveWorks(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	en.withGlobalConfig(t, writeTempConfig(t, "p", map[string]string{"A": "1"}, nil, false))

	if err := en.duplicateCmd.RunE(&cobra.Command{}, []string{"p", "q"}); err != nil {
		t.Fatalf("non-interactive duplicate should work: %v", err)
	}
	if _, _, ok, _ := config.ReadProfile(en.globalFlags.configPath, "q"); !ok {
		t.Fatal("profile q should exist after duplicate")
	}
}

// TestDuplicateNonInteractiveCopiesExtends pins that duplicating a profile which
// extends another preserves the copy's extends — the forceExtends=true set-path
// in UpsertProfile that TestDuplicateNonInteractiveWorks (extends-free source)
// and TestUpsertForceExtendsClearsExisting (clear half) leave uncovered.
func TestDuplicateNonInteractiveCopiesExtends(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	path := writeTempConfig(t, "base", map[string]string{"A": "1"}, nil, false)
	if err := config.UpsertProfile(path, "dev", config.Profile{Extends: config.Extends{"base"}, Env: map[string]string{"B": "2"}}, false, false); err != nil {
		t.Fatalf("upsert dev: %v", err)
	}
	en.withGlobalConfig(t, path)

	if err := en.duplicateCmd.RunE(&cobra.Command{}, []string{"dev", "dev-copy"}); err != nil {
		t.Fatalf("duplicate dev: %v", err)
	}
	prof, _, ok, _ := config.ReadProfile(path, "dev-copy")
	if !ok {
		t.Fatal("dev-copy should exist after duplicate")
	}
	if !prof.Extends.Has("base") {
		t.Fatalf("dev-copy extends = %q, want %q (duplicate must copy extends)", prof.Extends, "base")
	}
}

// TestDuplicateRefusesATakenNameBeforeTheSourceIsLookedUp pins the order of
// the two refusals: the new name is asked of the rule over the document
// before the source is looked up, so a taken name is refused with that fact
// even when the source is not there to copy.
func TestDuplicateRefusesATakenNameBeforeTheSourceIsLookedUp(t *testing.T) {
	en := newCLI()
	en.setNonInteractive(t)
	en.withGlobalConfig(t, writeTempConfig(t, "p", map[string]string{"A": "1"}, nil, false))

	err := en.duplicateCmd.RunE(&cobra.Command{}, []string{"ghost", "p"})
	if err == nil || !strings.Contains(err.Error(), `profile "p" already exists`) {
		t.Fatalf("a taken name must be refused first, got: %v", err)
	}
}
