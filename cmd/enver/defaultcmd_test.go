package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/render"
	"github.com/neiromaster/enver/internal/store"
	"github.com/spf13/cobra"
)

// TestDefaultCorruptTargetFileErrorsLoudly pins that a broken write-target file
// surfaces its parse error instead of masquerading as a missing profile.
// Reachable only when reading skips the target: under --no-local app.Load
// never opens the local file, so the target reload is the first to trip.

// TestDefaultShowWithoutDefaultHintsTheFix pins that with no default set a bare
// `enver default` refuses with the fact alone and carries the next step apart
// from it, as the one command that sets the default.
func TestDefaultShowWithoutDefaultHintsTheFix(t *testing.T) {
	en := newCLI()
	global := writeTempConfig(t, "prod", map[string]string{"A": "1"}, nil, false)
	en.withGlobalConfig(t, global)
	en.globalFlags.noLocal = true

	err := en.defaultCmd.RunE(&cobra.Command{}, nil)
	if err == nil {
		t.Fatal("showing with no default set must error")
	}
	if err.Error() != "no default profile set" {
		t.Fatalf("error = %q, want the fact alone", err.Error())
	}
	hint, ok := apperr.HintOf(err)
	if !ok || hint.Run == nil || hint.Text != "" {
		t.Fatalf("the next step must be one command, got %+v", hint)
	}
	if got, want := render.Command(hint.Run, render.Session{}), "enver default <profile>"; got != want {
		t.Fatalf("step = %q, want %q", got, want)
	}
}

// TestDefaultNoProfilesHintsCreation pins the first-run branch of a bare
// `enver default`: a config with no profiles cannot answer the default
// question, so the refusal states the fact alone and carries the next step
// apart from it, as a sentence naming both ways to create the first profile.
func TestDefaultNoProfilesHintsCreation(t *testing.T) {
	en := newCLI()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("profiles: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	en.withGlobalConfig(t, path)

	err := en.defaultCmd.RunE(&cobra.Command{}, nil)
	if err == nil {
		t.Fatal("default on an empty config must error")
	}
	wantFirstRun(t, err)
}

// wantFirstRun checks that err is the first-run refusal: the fact on its own,
// and the next step apart from it as the sentence that names both commands.
func wantFirstRun(t *testing.T, err error) {
	t.Helper()
	var typed *apperr.Error
	if !errors.As(err, &typed) {
		t.Fatalf("error = %v, want the first-run refusal", err)
	}
	if got, want := typed.Msg, "no profiles defined yet"; got != want {
		t.Errorf("fact = %q, want %q", got, want)
	}
	if typed.Hint.Run != nil {
		t.Errorf("the step must be a sentence, got a command: %v", typed.Hint.Run)
	}
	if got, want := typed.Hint.Text, "run enver add, or enver import <file> <profile>"; got != want {
		t.Errorf("step = %q, want %q", got, want)
	}
}

// TestDefaultDanglingDefaultOnEmptyConfigHintsCreation pins that a default
// pointing at nothing on an otherwise empty config is still a first run:
// creating the profile is what makes the default resolve again, so a bare
// `enver default` hands back the same remedy as an empty config rather than a
// miss for a profile nothing can supply.
func TestDefaultDanglingDefaultOnEmptyConfigHintsCreation(t *testing.T) {
	en := newCLI()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("default: dev\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	en.withGlobalConfig(t, path)

	err := en.defaultCmd.RunE(&cobra.Command{}, nil)
	if err == nil {
		t.Fatal("default on a dangling-default config must error")
	}
	wantFirstRun(t, err)
}

func TestDefaultCorruptTargetFileErrorsLoudly(t *testing.T) {
	en := newCLI()
	global := writeTempConfig(t, "prod", map[string]string{"A": "1"}, nil, true)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".enver.yaml"), []byte("profiles: [broken"), 0o644); err != nil {
		t.Fatalf("write corrupt local config: %v", err)
	}
	t.Chdir(dir)

	en.saveGlobalFlags(t)
	en.globalFlags.configPath = global
	en.globalFlags.noLocal = true
	// Pinned to the local file, which is the corrupt one.
	en.globalFlags.local = true

	err := en.defaultCmd.RunE(&cobra.Command{}, []string{"prod"})
	if err == nil {
		t.Fatal("expected a parse error for the corrupt target file, got nil")
	}
	if strings.Contains(err.Error(), "not found") {
		t.Fatalf("corrupt target file misreported as missing profile: %v", err)
	}
}

// TestDefaultClearWithPositionalArgErrors pins that --clear cannot be paired
// with a profile name: the clear branch ignores the positional entirely, so
// accepting both would silently clear a default the user meant to change.
func TestDefaultClearWithPositionalArgErrors(t *testing.T) {
	en := newCLI()
	path := writeTempConfig(t, "prod", map[string]string{"A": "1"}, nil, true)
	en.withGlobalConfig(t, path)

	if err := en.defaultCmd.Flags().Set("clear", "true"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = en.defaultCmd.Flags().Set("clear", "false") })

	err := en.defaultCmd.RunE(&cobra.Command{}, []string{"staging"})
	if err == nil || !strings.Contains(err.Error(), "--clear takes no profile") {
		t.Fatalf("err=%v, want clear-arg conflict", err)
	}
	cfg, err := config.LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Default != "prod" {
		t.Fatalf("default = %q, want prod untouched", cfg.Default)
	}
}

// TestDefaultClearNamesTheLayerThatHoldsTheDefault pins the cross-layer dead
// end: with the layer pinned, --clear touches that file only. When it holds no
// default and the other layer does, the note names the layer and the command
// that reaches it, and nothing is cleared. Unpinned, --clear goes to the layer
// that holds the default.
func TestDefaultClearNamesTheLayerThatHoldsTheDefault(t *testing.T) {
	en := newCLI()
	global := writeTempConfig(t, "prod", map[string]string{"A": "1"}, nil, true)
	chdirTemp(t)
	if err := os.WriteFile(store.LocalPath(), []byte("profiles: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	allowIfLocal(t, store.LocalPath())
	en.withGlobalConfig(t, global)
	en.globalFlags.global = false
	en.globalFlags.local = true
	en.globalFlags.noLocal = false
	if err := en.defaultCmd.Flags().Set("clear", "true"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = en.defaultCmd.Flags().Set("clear", "false") })

	out := captureStdout(t, func() {
		if err := en.defaultCmd.RunE(&cobra.Command{}, nil); err != nil {
			t.Fatal(err)
		}
	})
	if want := `(the default profile "prod" is set in the global config, not in this file — run ` + "`" + hint(en.wsOf(nil), "default", "--clear", "-g") + "`" + `)`; !strings.Contains(out, want) {
		t.Errorf("a local clear over a global default:\n%s\nwant %s", out, want)
	}
	if cfg, err := config.LoadFile(global); err != nil || cfg.Default != "prod" {
		t.Errorf("the note must clear nothing in the global file: %v, default %q", err, cfg.Default)
	}

	en.globalFlags.global, en.globalFlags.local = true, false
	out = captureStdout(t, func() {
		if err := en.defaultCmd.RunE(&cobra.Command{}, nil); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, "✓ cleared default profile") {
		t.Errorf("-g reaches the global default:\n%s", out)
	}
	if cfg, err := config.LoadFile(global); err != nil || cfg.Default != "" {
		t.Errorf("the global default must be gone: %v, default %q", err, cfg.Default)
	}

	// The mirror image: the local file holds the default, the target is global.
	local := "default: dev\nprofiles:\n  dev:\n    env:\n      B: 2\n"
	if err := os.WriteFile(store.LocalPath(), []byte(local), 0o600); err != nil {
		t.Fatal(err)
	}
	allowIfLocal(t, store.LocalPath())
	out = captureStdout(t, func() {
		if err := en.defaultCmd.RunE(&cobra.Command{}, nil); err != nil {
			t.Fatal(err)
		}
	})
	if want := `(the default profile "dev" is set in the local .enver.yaml, not in the global config — run ` + "`" + hint(en.wsOf(nil), "default", "--clear") + "`" + ` without --global)`; !strings.Contains(out, want) {
		t.Errorf("a global clear over a local default:\n%s\nwant %s", out, want)
	}
	if data, err := os.ReadFile(store.LocalPath()); err != nil || string(data) != local {
		t.Errorf("the note must clear nothing in the local file: %v\n%s", err, data)
	}

	// Unpinned, the clear reaches the one layer that sets a default.
	en.globalFlags.global = false
	out = captureStdout(t, func() {
		if err := en.defaultCmd.RunE(&cobra.Command{}, nil); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, "✓ cleared default profile") {
		t.Errorf("an unpinned clear must reach the local default:\n%s", out)
	}
	if cfg, err := config.LoadFile(store.LocalPath()); err != nil || cfg.Default != "" {
		t.Errorf("the local default must be gone: %v, default %q", err, cfg.Default)
	}
}
