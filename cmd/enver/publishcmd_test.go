package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/neiromaster/enver/internal/config"
	"github.com/spf13/cobra"
)

// runPublish invokes the command the way a caller would: --file in the global
// flags, the mode flags as the caller set them, and stdout captured.
func (en *cli) runPublish(t *testing.T, file string, set, clear bool) (string, error) {
	t.Helper()
	en.resetFile(t, file)
	prevSet, prevClear := en.publishSet, en.publishClear
	en.publishSet, en.publishClear = set, clear
	t.Cleanup(func() { en.publishSet, en.publishClear = prevSet, prevClear })
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	err := en.publishCmd.RunE(cmd, nil)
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
	en := newCLI()
	marked := writePublishFile(t, "publish: true\nprofiles:\n  base:\n    env:\n      K: v\n")
	if out, err := en.runPublish(t, marked, false, false); err != nil || out != "publish: true\n" {
		t.Fatalf("show on a marked file = %q, %v", out, err)
	}
	unmarked := writePublishFile(t, "profiles:\n  base:\n    env:\n      K: v\n")
	if out, err := en.runPublish(t, unmarked, false, false); err != nil || out != "publish: false\n" {
		t.Fatalf("show on an unmarked file = %q, %v", out, err)
	}
}

func TestPublishSetWritesMarkAndValidatesSoftly(t *testing.T) {
	en := newCLI()
	t.Run("clean", func(t *testing.T) {
		path := writePublishFile(t, "profiles:\n  base:\n    env:\n      K: v\n")
		out, err := en.runPublish(t, path, true, false)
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
		path := writePublishFile(t, "profiles: {}\n")
		out, err := en.runPublish(t, path, true, false)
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

// TestPublishSetSeesAWarningByItsPlaceInTheLine: a clean file whose path
// holds the word "warning:" followed by a space, as a directory of that name
// does, is not a file with warnings. The line that says what to do about
// warnings is printed for a warning of the file alone: the path opens every
// line of the report, so the word is looked for behind it and not anywhere.
//
// Windows refuses a colon in the name of a directory, so there the word
// cannot be put in a path. The other words of a report line come from the
// file, and a colon in the name of a profile, of a record or of an extends
// target is an error, which ends the command before the line about warnings.
func TestPublishSetSeesAWarningByItsPlaceInTheLine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no directory can hold a colon in its name there, so no path carries the word")
	}
	en := newCLI()
	dir := filepath.Join(t.TempDir(), "warning: dir")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "team.yaml")
	if err := os.WriteFile(path, []byte("profiles:\n  base:\n    env:\n      K: v\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := en.runPublish(t, path, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "✓ valid for publication") || !strings.Contains(out, "✓ publish mark set") {
		t.Fatalf("stdout misses the verdict or the success line:\n%s", out)
	}
	if strings.Contains(out, "fix the warnings") {
		t.Fatalf("a clean file must not carry the line about warnings, whatever its path is:\n%s", out)
	}
}

func TestPublishSetRefusesErrorsAndLeavesFileUnchanged(t *testing.T) {
	en := newCLI()
	content := "profiles:\n  \"a/b\":\n    env:\n      K: v\n"
	path := writePublishFile(t, content)
	out, err := en.runPublish(t, path, true, false)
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
	en := newCLI()
	path := writePublishFile(t, "publish: true\nprofiles:\n  base:\n    env:\n      K: v\n")
	out, err := en.runPublish(t, path, false, true)
	if err != nil || !strings.Contains(out, "✓ publish mark cleared") {
		t.Fatalf("clear on a marked file = %q, %v", out, err)
	}
	if marked, err := config.PublishState(path); err != nil || marked {
		t.Fatalf("the mark survived --clear: marked = %v, %v", marked, err)
	}

	unmarked := writePublishFile(t, "profiles:\n  base:\n    env:\n      K: v\n")
	out, err = en.runPublish(t, unmarked, false, true)
	if err != nil || !strings.Contains(out, "✓ publish mark cleared") {
		t.Fatalf("clear on an unmarked file = %q, %v", out, err)
	}
	if marked, err := config.PublishState(unmarked); err != nil || marked {
		t.Fatalf("clear on an unmarked file marked it: marked = %v, %v", marked, err)
	}
}

func TestPublishClearLeavesAnUnmarkedFileUntouched(t *testing.T) {
	en := newCLI()
	// The content is already in the renderer's own shape, so clearing an absent
	// mark renders identical bytes and must not rewrite the file: the bytes and
	// the modtime both prove no write happened.
	const content = "profiles:\n    base:\n        env:\n            K: v\n"
	path := writePublishFile(t, content)
	past := time.Unix(1700000000, 0)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}
	out, err := en.runPublish(t, path, false, true)
	if err != nil || !strings.Contains(out, "✓ publish mark cleared") {
		t.Fatalf("clear on an unmarked file = %q, %v", out, err)
	}
	got, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(got) != content {
		t.Fatalf("clear rewrote an unmarked file:\n%s", got)
	}
	fi, statErr := os.Stat(path)
	if statErr != nil {
		t.Fatal(statErr)
	}
	if !fi.ModTime().Equal(past) {
		t.Fatalf("clear touched the modtime: got %v, want %v", fi.ModTime(), past)
	}
}

func TestPublishRefusesMergeKeyMark(t *testing.T) {
	en := newCLI()
	const content = "shared: &s\n  publish: true\n<<: *s\n"
	path := writePublishFile(t, content)
	for _, mode := range []struct {
		name  string
		set   bool
		clear bool
	}{
		{"set", true, false},
		{"clear", false, true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			_, err := en.runPublish(t, path, mode.set, mode.clear)
			if err == nil || !strings.Contains(err.Error(), "merge key") {
				t.Fatalf("--%s on a merge-supplied mark = %v, want an error naming the merge key", mode.name, err)
			}
			got, readErr := os.ReadFile(path)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if string(got) != content {
				t.Fatalf("--%s rewrote the file:\n%s", mode.name, got)
			}
		})
	}
}

func TestPublishRefusesEditsItCannotRenderSafely(t *testing.T) {
	en := newCLI()
	for _, c := range []struct {
		name    string
		content string
		wantErr string
		set     bool
		clear   bool
	}{
		{
			name:    "second document",
			content: "publish: true\nprofiles:\n  a:\n    env:\n      K: v\n---\n# second document\nprofiles:\n  b:\n    env:\n      K: w\n",
			wantErr: "more than one YAML document",
			set:     true,
		},
		{
			name:    "anchor other keys alias on set",
			content: "publish: &flag false\nalias: *flag\nprofiles:\n  a:\n    env:\n      K: v\n",
			wantErr: "&flag",
			set:     true,
		},
		{
			name:    "anchor other keys alias on clear",
			content: "publish: &flag true\nalias: *flag\nprofiles:\n  a:\n    env:\n      K: v\n",
			wantErr: "&flag",
			clear:   true,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := writePublishFile(t, c.content)
			_, err := en.runPublish(t, path, c.set, c.clear)
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("publish = %v, want an error naming %s", err, c.wantErr)
			}
			got, readErr := os.ReadFile(path)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if string(got) != c.content {
				t.Fatalf("the refused edit rewrote the file:\n%s", got)
			}
		})
	}
}

func TestPublishRefusesBadInvocations(t *testing.T) {
	en := newCLI()
	t.Run("no file", func(t *testing.T) {
		if _, err := en.runPublish(t, "", false, false); err == nil || err.Error() != "publish requires --file <path>" {
			t.Fatalf("without --file: %v", err)
		}
	})

	t.Run("both modes", func(t *testing.T) {
		path := writePublishFile(t, "profiles:\n  base:\n    env:\n      K: v\n")
		if _, err := en.runPublish(t, path, true, true); err == nil || err.Error() != "--set and --clear are mutually exclusive" {
			t.Fatalf("with --set and --clear: %v", err)
		}
	})

	t.Run("missing file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "absent.yaml")
		if _, err := en.runPublish(t, path, false, false); err == nil {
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
				_, err := en.runPublish(t, path, mode.set, mode.clear)
				if err == nil || !strings.Contains(err.Error(), "not an enver config") {
					t.Fatalf("%s on a foreign file = %v", mode.name, err)
				}
			})
		}
	})
}
