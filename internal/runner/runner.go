// Package runner executes the target command with a resolved environment.
package runner

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/neiromaster/enver/internal/envname"
	"golang.org/x/term"
)

// MergedEnv overlays profileEnv on osEnv and returns a sorted "K=V" slice
// suitable for exec.Cmd.Env. The profile overlay is case-aware on Windows: a
// profile's Path replaces the shell's PATH rather than shadowing it as a
// second key. Unset keys are simply absent from profileEnv — the resolved env
// never carries them — so a shell-exported value passes through untouched.
func MergedEnv(osEnv, profileEnv map[string]string) []string {
	curMap := make(map[string]string, len(osEnv)+len(profileEnv))
	for k, v := range osEnv {
		curMap[k] = v
	}
	for k, v := range profileEnv {
		envname.Set(curMap, k, v)
	}
	keys := make([]string, 0, len(curMap))
	for k := range curMap {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	res := make([]string, 0, len(keys))
	for _, k := range keys {
		res = append(res, k+"="+curMap[k])
	}
	return res
}

// NotFound reports a command the child's PATH does not hold. The shell
// prints it; the exit class is the one a shell gives a missing command.
type NotFound struct{ Command string }

func (e *NotFound) Error() string { return "command not found: " + e.Command }
func (e *NotFound) ExitCode() int { return 127 }

// LookupError reports a lookup that failed for a reason other than absence —
// a file without the execute bit, a stat error. It keeps the real words:
// "command not found" would misdiagnose it.
type LookupError struct{ Err error }

func (e *LookupError) Error() string { return e.Err.Error() }
func (e *LookupError) Unwrap() error { return e.Err }
func (e *LookupError) ExitCode() int { return 127 }

// Run execs cmdArgs with the given environment, wiring stdio through.
// cmdArgs[0] is looked up by the PATH lookup carries, or by env's when lookup
// is nil: the child always gets env, but who chose its PATH decides whether
// that PATH may also pick the program. profile is shown in the terminal title
// until the child sends its own.
//
// The launcher prints nothing of its own. A failure it can return, it
// returns as an error for the shell to print. A failed exec cannot be
// returned — the process is alive and past the point of returning — so that
// one is written to execErr, the writer the caller hands in, as the bare
// reason: the prefix and the sanitizing belong to the writer.
func Run(cmdArgs, env, lookup []string, profile string, execErr io.Writer) (int, error) {
	return Shim("").Run(cmdArgs, env, lookup, profile, execErr)
}

// Shim identifies the invoking script independently of the child environment.
type Shim string

// Run checks the actual lookup result before handing it to exec.
func (shim Shim) Run(cmdArgs, env, lookup []string, profile string, execErr io.Writer) (int, error) {
	if lookup == nil {
		lookup = env
	}
	path, err := lookPathEnv(cmdArgs[0], lookup)
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, exec.ErrDot) {
			return 127, &NotFound{Command: cmdArgs[0]}
		}
		return 127, &LookupError{Err: err}
	}
	if shim != "" {
		self, e1 := os.Stat(string(shim))
		program, e2 := os.Stat(path)
		if e1 != nil || e2 != nil {
			return 127, &LookupError{Err: errors.New("cannot verify shim identity")}
		}
		if os.SameFile(self, program) {
			return 127, &LookupError{Err: errShimSelf}
		}
	}
	if term.IsTerminal(int(os.Stdout.Fd())) {
		_, _ = os.Stdout.WriteString(launchTitleOSC(cmdArgs[0], profile))
	}
	return execChild(execErr, path, cmdArgs, env), nil
}

// mergedPath returns the PATH carried by the merged child env, "" when absent.
func mergedPath(env []string) string {
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && envname.Equal(k, "PATH") {
			return v
		}
	}
	return ""
}

// launchTitleOSC primes the terminal title before exec. When the command is
// claude, a first OSC 0 locks VS Code's agent mode (matched by
// /claude\s*code/i); other commands must not trip it. The second shows the
// profile name until the child overwrites it with its own titles.
func launchTitleOSC(argv0, profile string) string {
	title := "\x1b]0;" + profile + "\x07"
	base := filepath.Base(argv0)
	if strings.EqualFold(strings.TrimSuffix(base, filepath.Ext(base)), "claude") {
		return "\x1b]0;claude code\x07" + title
	}
	return title
}
