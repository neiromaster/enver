package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/config"
	"github.com/spf13/cobra"
)

// runPublish invokes the command the way a caller would: --file in the global
// flags, the mode flags as the caller set them, and stdout captured.
func runPublish(t *testing.T, file string, set, clear bool) (string, error) {
	t.Helper()
	resetFile(t, file)
	config.HintFlags = hintFlags()
	prevSet, prevClear := publishSet, publishClear
	publishSet, publishClear = set, clear
	t.Cleanup(func() { publishSet, publishClear = prevSet, prevClear })
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	err := publishCmd.RunE(cmd, nil)
	return out.String(), err
}

// writePublishFile writes a config file into a fresh temp dir and returns its
// path, so each case owns its bytes.
func writePublishFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "team.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPublishShowsState(t *testing.T) {
	marked := writePublishFile(t, "publish: true\nprofiles:\n  base:\n    env:\n      K: v\n")
	if out, err := runPublish(t, marked, false, false); err != nil || out != "publish: true\n" {
		t.Fatalf("show on a marked file = %q, %v", out, err)
	}
	unmarked := writePublishFile(t, "profiles:\n  base:\n    env:\n      K: v\n")
	if out, err := runPublish(t, unmarked, false, false); err != nil || out != "publish: false\n" {
		t.Fatalf("show on an unmarked file = %q, %v", out, err)
	}
}

func TestPublishSetWritesMarkAndValidatesSoftly(t *testing.T) {
	t.Run("clean", func(t *testing.T) {
		path := writePublishFile(t, "profiles:\n  base:\n    env:\n      K: v\n")
		out, err := runPublish(t, path, true, false)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, "✓ publish mark set") {
			t.Fatalf("stdout misses the success line:\n%s", out)
		}
		if strings.Contains(out, "fix the warnings") {
			t.Fatalf("a clean file must not carry the warnings hint:\n%s", out)
		}
		if marked, err := config.PublishState(path); err != nil || !marked {
			t.Fatalf("the file is not marked after --set: marked = %v, %v", marked, err)
		}
	})

	t.Run("warnings only", func(t *testing.T) {
		path := writePublishFile(t, "publish: true\n")
		out, err := runPublish(t, path, true, false)
		if err != nil {
			t.Fatal(err)
		}
		warning := strings.Index(out, "warning:")
		set := strings.Index(out, "✓ publish mark set")
		hint := strings.Index(out, "fix the warnings, then run: enver validate --file "+path)
		if warning < 0 || set < 0 || hint < 0 {
			t.Fatalf("stdout misses a warning, the success line, or the hint:\n%s", out)
		}
		if warning > set || set > hint {
			t.Fatalf("the warning, the success line, and the hint are out of order:\n%s", out)
		}
		if marked, err := config.PublishState(path); err != nil || !marked {
			t.Fatalf("a warning must not block the mark: marked = %v, %v", marked, err)
		}
	})
}

func TestPublishSetRefusesErrorsAndLeavesFileUnchanged(t *testing.T) {
	content := "profiles:\n  \"a/b\":\n    env:\n      K: v\n"
	path := writePublishFile(t, content)
	out, err := runPublish(t, path, true, false)
	if err == nil || !strings.Contains(err.Error(), "the file was left unchanged; make sure it is intact and is a valid enver config") {
		t.Fatalf("--set on a file with errors = %v", err)
	}
	if !strings.Contains(out, "error:") {
		t.Fatalf("stdout misses the error line:\n%s", out)
	}
	got, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(got) != content {
		t.Fatalf("the file changed:\n%s", got)
	}
}

func TestPublishClearRemovesMark(t *testing.T) {
	path := writePublishFile(t, "publish: true\nprofiles:\n  base:\n    env:\n      K: v\n")
	out, err := runPublish(t, path, false, true)
	if err != nil || !strings.Contains(out, "✓ publish mark cleared") {
		t.Fatalf("clear on a marked file = %q, %v", out, err)
	}
	if marked, err := config.PublishState(path); err != nil || marked {
		t.Fatalf("the mark survived --clear: marked = %v, %v", marked, err)
	}

	unmarked := writePublishFile(t, "profiles:\n  base:\n    env:\n      K: v\n")
	out, err = runPublish(t, unmarked, false, true)
	if err != nil || !strings.Contains(out, "✓ publish mark cleared") {
		t.Fatalf("clear on an unmarked file = %q, %v", out, err)
	}
	if marked, err := config.PublishState(unmarked); err != nil || marked {
		t.Fatalf("clear on an unmarked file marked it: marked = %v, %v", marked, err)
	}
}

func TestPublishRefusesBadInvocations(t *testing.T) {
	t.Run("no file", func(t *testing.T) {
		if _, err := runPublish(t, "", false, false); err == nil || err.Error() != "publish requires --file <path>" {
			t.Fatalf("without --file: %v", err)
		}
	})

	t.Run("both modes", func(t *testing.T) {
		path := writePublishFile(t, "profiles:\n  base:\n    env:\n      K: v\n")
		if _, err := runPublish(t, path, true, true); err == nil || err.Error() != "--set and --clear are mutually exclusive" {
			t.Fatalf("with --set and --clear: %v", err)
		}
	})

	t.Run("missing file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "absent.yaml")
		if _, err := runPublish(t, path, false, false); err == nil {
			t.Fatal("a missing file must fail")
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("the missing file was created: %v", err)
		}
	})

	t.Run("not an enver config", func(t *testing.T) {
		path := writePublishFile(t, "name: ci\non: [push]\n")
		for _, mode := range []struct {
			name  string
			set   bool
			clear bool
		}{
			{"show", false, false},
			{"set", true, false},
			{"clear", false, true},
		} {
			t.Run(mode.name, func(t *testing.T) {
				_, err := runPublish(t, path, mode.set, mode.clear)
				if err == nil || !strings.Contains(err.Error(), "not an enver config") {
					t.Fatalf("%s on a foreign file = %v", mode.name, err)
				}
			})
		}
	})
}
