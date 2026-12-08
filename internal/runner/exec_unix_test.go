//go:build unix

package runner

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/apperr"
)

func writeProbe(t *testing.T, path string, mode fs.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), mode); err != nil {
		t.Fatal(err)
	}
}

func TestLookPathIn(t *testing.T) {
	dir1 := t.TempDir()
	dir2 := t.TempDir()
	exe1 := filepath.Join(dir1, "probe-cmd")
	exe2 := filepath.Join(dir2, "probe-cmd")
	writeProbe(t, exe1, 0o755)
	writeProbe(t, exe2, 0o755)
	noexec := filepath.Join(dir1, "noexec-cmd")
	writeProbe(t, noexec, 0o644)
	if err := os.Mkdir(filepath.Join(dir1, "dir-cmd"), 0o755); err != nil {
		t.Fatal(err)
	}

	sep := string(os.PathListSeparator)
	cases := []struct {
		name    string
		file    string
		path    string
		want    string
		wantErr error
	}{
		{"absolute dir", "probe-cmd", dir1, exe1, nil},
		{"first entry wins", "probe-cmd", dir2 + sep + dir1, exe2, nil},
		{"non-executable skipped", "noexec-cmd", dir1, "", exec.ErrNotFound},
		{"directory skipped", "dir-cmd", dir1, "", exec.ErrNotFound},
		{"missing everywhere", "ghost-cmd", dir1, "", exec.ErrNotFound},
		{"empty path list finds nothing", "probe-cmd", "", "", exec.ErrNotFound},
		{"separator name resolves directly", exe1, dir2, exe1, nil},
		{"separator name missing reports the stat error", filepath.Join(dir1, "missing-cmd"), dir1, "", fs.ErrNotExist},
		{"separator name without x-bit reports EACCES", noexec, dir1, "", fs.ErrPermission},
	}
	for _, c := range cases {
		got, err := lookPathIn(c.file, c.path)
		if c.wantErr != nil {
			if !errors.Is(err, c.wantErr) {
				t.Fatalf("%s: err = %v, want %v", c.name, err, c.wantErr)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got != c.want {
			t.Fatalf("%s = %q, want %q", c.name, got, c.want)
		}
	}

	t.Run("relative resolution yields ErrDot", func(t *testing.T) {
		t.Chdir(dir1)
		for _, path := range []string{".", sep} {
			got, err := lookPathIn("probe-cmd", path)
			if !errors.Is(err, exec.ErrDot) {
				t.Fatalf("path %q: err = %v, want ErrDot", path, err)
			}
			if got != "probe-cmd" {
				t.Fatalf("path %q = %q, want the relative probe-cmd", path, got)
			}
		}
	})
}

// TestRunLookupErrorSurfacesVerbatim: a lookup failure that is not absence
// comes back with its real words. Nothing is written: a failure the launcher
// can return is returned, and the shell prints it.
func TestRunLookupErrorSurfacesVerbatim(t *testing.T) {
	noexec := filepath.Join(t.TempDir(), "nope")
	writeProbe(t, noexec, 0o644)

	var out bytes.Buffer
	_, err := Run([]string{noexec}, MergedEnv(nil, nil), nil, "p", &out)

	if err == nil {
		t.Fatal("a file without the execute bit must not start")
	}
	if strings.Contains(err.Error(), "command not found") {
		t.Fatalf("a lookup failure that is not absence must not be mislabeled, err: %q", err)
	}
	if !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("the real lookup error must surface verbatim, err: %q", err)
	}
	if apperr.CodeOf(err) != 127 {
		t.Fatalf("exit class = %d, want 127", apperr.CodeOf(err))
	}
	if written := out.String(); written != "" {
		t.Fatalf("a failure that is returned must not be written too: %q", written)
	}
}

// TestRunNotFoundIsReturnedToTheCaller: a command that is not there comes
// back as an error the shell prints — one line that names the command, no
// prefix of its own, and exit 127.
func TestRunNotFoundIsReturnedToTheCaller(t *testing.T) {
	var out bytes.Buffer
	_, err := Run([]string{"enver-definitely-not-a-real-command-xyz"}, MergedEnv(nil, nil), nil, "p", &out)
	if err == nil {
		t.Fatal("a command that is not there must not start")
	}
	if got, want := err.Error(), "command not found: enver-definitely-not-a-real-command-xyz"; got != want {
		t.Fatalf("err = %q, want %q", got, want)
	}
	if apperr.CodeOf(err) != 127 {
		t.Fatalf("exit class = %d, want 127", apperr.CodeOf(err))
	}
	if written := out.String(); written != "" {
		t.Fatalf("nothing is written for a failure that is returned: %q", written)
	}
}

// TestRunFailedStartIsWrittenToTheCaller: a start that fails after the point
// of no return cannot come back as an error — the process is still alive and
// past the point of returning — so it is written to the caller's writer as
// the bare reason, with no prefix: the prefix belongs to the writer. The
// probe is a script whose interpreter does not exist: the lookup finds it,
// the exec does not.
func TestRunFailedStartIsWrittenToTheCaller(t *testing.T) {
	// A coverage build waits for the child instead of replacing the process.
	t.Setenv("GOCOVERDIR", "")
	dir := t.TempDir()
	probe := filepath.Join(dir, "bad-shebang")
	if err := os.WriteFile(probe, []byte("#!/no/such/interpreter-xyz\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	_, err := Run([]string{probe}, MergedEnv(nil, nil), nil, "p", &out)
	if err != nil {
		t.Fatalf("a failed start is written, not returned: %v", err)
	}
	written := out.String()
	if !strings.HasSuffix(written, "\n") || strings.Count(written, "\n") != 1 {
		t.Fatalf("a failed start wrote %q, want one line", written)
	}
	if strings.HasPrefix(written, "enver x") {
		t.Fatalf("the launcher must not add a prefix of its own: %q", written)
	}
}

// TestWaitChildSignalExitMapsTo128PlusSignal pins the wait-path exit contract:
// a signal-killed child reports 128+signal like a shell would, not
// ExitCode()'s -1 — which os.Exit renders as 255 with no hint of the signal.
func TestWaitChildSignalExitMapsTo128PlusSignal(t *testing.T) {
	code := waitChild(io.Discard, "/bin/sh", []string{"sh", "-c", "kill -TERM $$"}, nil)
	if code != 128+15 {
		t.Fatalf("exit = %d, want 128+15 (SIGTERM)", code)
	}
}
