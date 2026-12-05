package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/store"
	"github.com/spf13/cobra"
)

// TestDefaultCorruptTargetFileErrorsLoudly pins that a broken write-target file
// surfaces its parse error instead of masquerading as a missing profile.
// Reachable only when reading skips the target: under --no-local app.Load
// never opens the local file, so the target reload is the first to trip.
func TestDefaultShowWithoutDefaultHintsTheFix(t *testing.T) {
	global := writeTempConfig(t, "prod", map[string]string{"A": "1"}, nil, false)
	withGlobalConfig(t, global)
	globalFlags.noLocal = true

	err := defaultCmd.RunE(&cobra.Command{}, nil)
	if err == nil {
		t.Fatal("showing with no default set must error")
	}
	if !strings.Contains(err.Error(), "enver default") {
		t.Fatalf("error should hint the fix, got: %v", err)
	}
}

// TestDefaultNoProfilesHintsCreation pins the first-run branch of a bare
// `enver default`: a config with no profiles cannot answer the default
// question, so the error names both ways to create the first profile.
func TestDefaultNoProfilesHintsCreation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("profiles: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	withGlobalConfig(t, path)

	err := defaultCmd.RunE(&cobra.Command{}, nil)
	if err == nil {
		t.Fatal("default on an empty config must error")
	}
	for _, want := range []string{"enver add", "enver import <file> <profile>"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q misses %q", err.Error(), want)
		}
	}
}

// TestDefaultDanglingDefaultOnEmptyConfigHintsCreation pins that a default
// pointing at nothing on an otherwise empty config is still a first run:
// creating the profile is what makes the default resolve again, so a bare
// `enver default` hands back the same remedy as an empty config rather than a
// miss for a profile nothing can supply.
func TestDefaultDanglingDefaultOnEmptyConfigHintsCreation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("default: dev\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	withGlobalConfig(t, path)

	err := defaultCmd.RunE(&cobra.Command{}, nil)
	if err == nil {
		t.Fatal("default on a dangling-default config must error")
	}
	for _, want := range []string{"enver add", "enver import <file> <profile>"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q misses %q", err.Error(), want)
		}
	}
}

func TestDefaultCorruptTargetFileErrorsLoudly(t *testing.T) {
	global := writeTempConfig(t, "prod", map[string]string{"A": "1"}, nil, true)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".enver.yaml"), []byte("profiles: [broken"), 0o644); err != nil {
		t.Fatalf("write corrupt local config: %v", err)
	}
	t.Chdir(dir)

	saveGlobalFlags(t)
	globalFlags.configPath = global
	globalFlags.noLocal = true
	// Pinned to the local file, which is the corrupt one.
	globalFlags.local = true

	err := defaultCmd.RunE(&cobra.Command{}, []string{"prod"})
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
	path := writeTempConfig(t, "prod", map[string]string{"A": "1"}, nil, true)
	withGlobalConfig(t, path)

	if err := defaultCmd.Flags().Set("clear", "true"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = defaultCmd.Flags().Set("clear", "false") })

	err := defaultCmd.RunE(&cobra.Command{}, []string{"staging"})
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
	global := writeTempConfig(t, "prod", map[string]string{"A": "1"}, nil, true)
	chdirTemp(t)
	if err := os.WriteFile(store.LocalPath(), []byte("profiles: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	withGlobalConfig(t, global)
	globalFlags.global = false
	globalFlags.local = true
	globalFlags.noLocal = false
	if err := defaultCmd.Flags().Set("clear", "true"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = defaultCmd.Flags().Set("clear", "false") })

	out := captureStdout(t, func() {
		if err := defaultCmd.RunE(&cobra.Command{}, nil); err != nil {
			t.Fatal(err)
		}
	})
	if want := `(the default profile "prod" is set in the global config, not in this file — run ` + "`" + hint(wsOf(nil), "default", "--clear", "-g") + "`" + `)`; !strings.Contains(out, want) {
		t.Errorf("a local clear over a global default:\n%s\nwant %s", out, want)
	}
	if cfg, err := config.LoadFile(global); err != nil || cfg.Default != "prod" {
		t.Errorf("the note must clear nothing in the global file: %v, default %q", err, cfg.Default)
	}

	globalFlags.global, globalFlags.local = true, false
	out = captureStdout(t, func() {
		if err := defaultCmd.RunE(&cobra.Command{}, nil); err != nil {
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
	out = captureStdout(t, func() {
		if err := defaultCmd.RunE(&cobra.Command{}, nil); err != nil {
			t.Fatal(err)
		}
	})
	if want := `(the default profile "dev" is set in the local .enver.yaml, not in the global config — run ` + "`" + hint(wsOf(nil), "default", "--clear") + "`" + ` without --global)`; !strings.Contains(out, want) {
		t.Errorf("a global clear over a local default:\n%s\nwant %s", out, want)
	}
	if data, err := os.ReadFile(store.LocalPath()); err != nil || string(data) != local {
		t.Errorf("the note must clear nothing in the local file: %v\n%s", err, data)
	}

	// Unpinned, the clear reaches the one layer that sets a default.
	globalFlags.global = false
	out = captureStdout(t, func() {
		if err := defaultCmd.RunE(&cobra.Command{}, nil); err != nil {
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
