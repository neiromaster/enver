package workspace

import (
	"context"
	"errors"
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

func TestCryptScanSnapshotScope(t *testing.T) {
	const ciphertext = "enc:v4:argon2id:3:65536:1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	const ordinary = "profiles:\n  build:\n    env:\n      TOKEN: " + ciphertext + "\n"
	const snapshot = "sealed: 1\n" + ordinary
	for _, tc := range []struct {
		name, path, body, file string
		refuse                 bool
	}{
		{"implicit-global", "global.yaml", snapshot, "other.yaml", true},
		{"implicit-local", store.LocalFilename, snapshot, "other.yaml", true},
		{"ordinary-global", "global.yaml", ordinary, "other.yaml", false},
		{"ordinary-local", store.LocalFilename, ordinary, "other.yaml", false},
		{"explicit", "snapshot.yaml", snapshot, "snapshot.yaml", false},
		{"explicit-global", "global.yaml", snapshot, "global.yaml", false},
		{"explicit-local", store.LocalFilename, snapshot, store.LocalFilename, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			ws := Describe(Flags{ConfigPath: filepath.Join(dir, "global.yaml"), File: tc.file})
			if err := os.WriteFile(tc.path, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			scan, err := ws.CryptScan()
			if tc.refuse {
				if err == nil || !strings.Contains(err.Error(), "snapshot metadata requires --file") || scan.Salt != nil || scan.Sample.Value != "" {
					t.Error("implicit snapshot must be rejected before selecting a salt or sample")
				}
				return
			}
			if err != nil || len(scan.Salt) == 0 || scan.Sample.Name != "TOKEN" || scan.Sample.Value != ciphertext {
				t.Error("expected salt and sample from selected config")
			}
		})
	}
}

func TestCryptScanSampleOrder(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	global := filepath.Join(dir, "global.yaml")
	for path, name := range map[string]string{global: "G", store.LocalPath(): "L"} {
		body := "profiles:\n  build:\n    env:\n      " + name + ": enc:v4:argon2id:3:65536:1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA\n"
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Link(global, "alias.yaml"); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"global.yaml", "alias.yaml"} {
		t.Run(file, func(t *testing.T) {
			ws := Describe(Flags{ConfigPath: global, File: file})
			scan, err := ws.CryptScan()
			if err != nil || scan.Sample.Name != "G" {
				t.Error("an explicit alias must not move the global sample behind local")
			}
		})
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

func TestTargetFor(t *testing.T) {
	dir := t.TempDir()
	wd, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(wd) })
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	global := filepath.Join(dir, "global.yaml")
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(global, "profiles:\n  g:\n    env:\n      A: \"1\"\n  both:\n    env:\n      A: \"1\"\n")
	write(filepath.Join(dir, ".enver.yaml"), "profiles:\n  l:\n    env:\n      A: \"1\"\n  both:\n    env:\n      A: \"1\"\n")

	layer := func(ws *Workspace) string {
		if ws.Global {
			return "global"
		}
		return "local"
	}
	base := Describe(Flags{ConfigPath: global})
	for name, want := range map[string]string{"g": "global", "l": "local", "new": "global", "": "global"} {
		got, err := base.TargetFor(name, nil)
		if err != nil || layer(got) != want || !got.Resolved {
			t.Errorf("TargetFor(%q) = %v, %v; want %s", name, got, err, want)
		}
	}
	var both *BothLayersError
	if _, err := base.TargetFor("both", nil); !errors.As(err, &both) || both.Name != "both" {
		t.Errorf("both layers without a chooser = %v", err)
	}
	pickLocal := func(string, []string) (int, error) { return 1, nil }
	if got, err := base.TargetFor("both", pickLocal); err != nil || layer(got) != "local" {
		t.Errorf("both layers with a chooser = %v, %v", got, err)
	}
	if got, _ := Describe(Flags{ConfigPath: global, NoLocal: true}).TargetFor("l", nil); layer(got) != "global" {
		t.Error("--no-local must hide the local file from the lookup")
	}
	if got, _ := Describe(Flags{ConfigPath: global, Local: true}).TargetFor("g", nil); layer(got) != "local" || got.Resolved {
		t.Error("--local pins the local file and is not a resolution")
	}
	if _, err := New(Flags{Local: true, Global: true}); err == nil {
		t.Error("--local with --global must be refused")
	}
}
