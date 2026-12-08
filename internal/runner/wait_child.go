package runner

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
)

// waitChild spawns the child and waits for it. Windows uses it always, having
// no execve; unix uses it for coverage builds, where execve would replace the
// process and lose the exit-time counter flush. The child inherits stdio; its
// exit code is returned — a signaled child maps to 128+signal. Args keeps the
// typed name as argv[0], matching the unix execve path.
func waitChild(execErr io.Writer, path string, cmdArgs []string, env []string) int {
	cmd := &exec.Cmd{Path: path, Args: cmdArgs, Env: env, Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}
	if runErr := cmd.Run(); runErr != nil {
		if ee, ok := errors.AsType[*exec.ExitError](runErr); ok {
			return exitCodeOf(ee)
		}
		// There is nowhere left to report a failed write to.
		_, _ = fmt.Fprintln(execErr, runErr)
		return 1
	}
	return 0
}
