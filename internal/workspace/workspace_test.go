package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/store"
)

func TestDescribe(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	merged := Describe(Flags{ConfigPath: "g.yaml", NoLocal: true, KeyPath: "k"})
	if merged.Mode != Merged || merged.Opts.ConfigPath != "g.yaml" || !merged.Opts.NoLocal || merged.Opts.KeyPath != "k" {
		t.Fatalf("merged = %+v", merged)
	}
	if merged.WriteTarget() != store.LocalPath() || merged.TargetLayer() != config.LayerLocal {
		t.Fatalf("default target = %s / %s", merged.WriteTarget(), merged.TargetLayer())
	}
	global := Describe(Flags{Global: true})
	if global.WriteTarget() != store.GlobalPath("") || global.TargetLayer() != config.LayerGlobal {
		t.Fatalf("--global target = %s / %s", global.WriteTarget(), global.TargetLayer())
	}
	file := Describe(Flags{File: "team.yaml"})
	if file.Mode != SingleFile || file.Opts.FilePath != "team.yaml" || file.WriteTarget() != "team.yaml" || file.TargetLayer() != config.LayerFile {
		t.Fatalf("--file = %+v", file)
	}
}

func TestNewAppliesChdirAndFile(t *testing.T) {
	// TempDir before the chdir restore: cleanups run in reverse, so the
	// working directory leaves dir before dir is removed (Windows refuses to
	// delete the current directory).
	dir := t.TempDir()
	wd, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(wd) })

	ws, err := New(Flags{Chdir: dir, File: "team.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	cwd, _ := os.Getwd()
	if real, _ := filepath.EvalSymlinks(dir); cwd != real && cwd != dir {
		t.Fatalf("cwd = %s, want %s", cwd, dir)
	}
	if !strings.HasSuffix(ws.Remotes().Root(), filepath.Join(".enver", "team.yaml")) || ws.Mode != SingleFile {
		t.Fatalf("store = %s, mode %v", ws.Remotes().Root(), ws.Mode)
	}
	if got := Describe(Flags{}).Remotes(); got != store.DefaultRemotes() {
		t.Fatalf("merged store = %v, want the machine-wide one", got)
	}
	if _, err := New(Flags{File: "x.yaml", Global: true}); err == nil || !strings.Contains(err.Error(), "--global") {
		t.Fatalf("--file with --global = %v", err)
	}
}

func TestContext(t *testing.T) {
	if FromContext(context.Background()) != nil || FromContext(nil) != nil { //nolint:staticcheck // nil context is the case under test
		t.Fatal("an empty context carries no workspace")
	}
	ws := Describe(Flags{})
	if FromContext(WithContext(context.Background(), ws)) != ws {
		t.Fatal("round trip lost the workspace")
	}
}
