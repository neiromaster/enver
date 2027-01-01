package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/store"
)

func TestVersionPhysicalDestination(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix symlink traversal of ..")
	}
	for _, tc := range []struct {
		name          string
		link, missing bool
	}{
		{"direct", false, false}, {"final", true, false}, {"direct-create", false, true}, {"final-create", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.MkdirAll(filepath.Join(dir, "real", "child"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("real/child", filepath.Join(dir, "alias")); err != nil {
				t.Fatal(err)
			}
			const suffix = "alias/../config.yaml"
			path := dir + "/" + suffix
			if tc.link {
				path = filepath.Join(dir, "link")
				if err := os.Symlink(suffix, path); err != nil {
					t.Fatal(err)
				}
			}
			actual := filepath.Join(dir, "real", "config.yaml")
			other := filepath.Join(dir, "config.yaml")
			const before = "profiles: {}\n"
			if err := os.WriteFile(other, []byte(before), 0600); err != nil {
				t.Fatal(err)
			}
			if !tc.missing {
				if err := os.WriteFile(actual, []byte(before), 0600); err != nil {
					t.Fatal(err)
				}
			}
			_, v, err := ReadDocument(path)
			if err != nil {
				t.Fatal(err)
			}
			_, physical, err := ReadDocument(actual)
			if err != nil || v != physical {
				t.Error("alias and destination have different versions")
			}
			const after = "profiles: {dev: {env: {}}}\n"
			if err := WriteDocumentAt(path, []byte(after), v); err != nil {
				t.Fatal(err)
			}
			for file, want := range map[string]string{actual: after, path: after, other: before} {
				if got, err := os.ReadFile(file); err != nil || string(got) != want {
					t.Error("wrong destination for replacement")
				}
			}
			if tc.link {
				if _, err := os.Readlink(path); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestVersionAtLockedWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	_, v, err := ReadDocument(path)
	if err != nil {
		t.Fatal(err)
	}
	const fresh = "profiles: {}\n"
	if err := os.WriteFile(path, []byte(fresh), 0600); err != nil {
		t.Fatal(err)
	}
	err = writeConfigFileAt(path, []byte("{}"), store.Config, v)
	got, readErr := os.ReadFile(path)
	if err == nil || !strings.Contains(err.Error(), "changed") || readErr != nil || string(got) != fresh {
		t.Fatal("replacement ignored newer version")
	}
}

func TestVersionLocalAlias(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix symlink traversal of ..")
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.MkdirAll(filepath.Join(dir, "real", "child"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real/child", filepath.Join(dir, "alias")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("alias/../config.yaml", store.LocalPath()); err != nil {
		t.Fatal(err)
	}
	path := dir + "/alias/../config.yaml"
	data := []byte("profiles: {}")
	if err := WriteDocument(path, data); err != nil {
		t.Fatal(err)
	}
	if state, err := store.DefaultTrust().Check(store.LocalPath(), data); err != nil || state != store.Trusted {
		t.Fatal("creating local through alias lost trust")
	}
	if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if CheckWritable(path) == nil || WriteDocument(path, data) == nil {
		t.Fatal("alias bypassed local trust")
	}
}

func TestVersionLocalLinkLimit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix symlink chain")
	}
	for _, links := range []int{40, 41} {
		t.Run(fmt.Sprint(links), func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			t.Chdir(t.TempDir())
			path := "actual.yaml"
			name := store.LocalFilename
			for i := 1; i <= links; i++ {
				next := fmt.Sprintf("link%d", i)
				if i == links {
					next = path
				}
				if err := os.Symlink(next, name); err != nil {
					t.Fatal(err)
				}
				name = next
			}
			before := []byte("profiles: {}")
			after := []byte("{}")
			if err := os.WriteFile(path, before, 0600); err != nil {
				t.Fatal(err)
			}
			for _, err := range []error{CheckWritable(path), WriteDocument(path, after)} {
				var untrusted *UntrustedError
				if err == nil || (links == 40) != errors.As(err, &untrusted) {
					t.Error("expected untrusted at limit and resolution error beyond it")
				}
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != string(before) {
				t.Fatal("refused write changed target")
			}
			trust := store.DefaultTrust()
			if state, err := trust.Check(path, after); err != nil || state == store.Trusted {
				t.Fatal("refused write granted trust")
			}
			if links == 40 {
				if err := trust.Allow(path, before); err != nil {
					t.Fatal(err)
				}
				if err := WriteDocument(path, after); err != nil {
					t.Fatal(err)
				}
				if state, err := trust.Check(path, after); err != nil || state != store.Trusted {
					t.Fatal("authorized write lost trust")
				}
			}
		})
	}
}

func TestVersionRejectsTransientTree(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	original := []byte("profiles: {dev: {env: {}}}")
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	_, v, err := ReadDocument(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("profiles: {removed: {env: {}}}"), 0600); err != nil {
		t.Fatal(err)
	}
	root, _, treeErr := readRoot(path, v)
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := v.read(path); err != nil {
		t.Fatal("replacement check should see original version again")
	}
	if root != nil || treeErr == nil || !strings.Contains(treeErr.Error(), "changed") {
		t.Fatal("accepted tree from transient version")
	}
}
