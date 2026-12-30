package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/render"
	"github.com/neiromaster/enver/internal/runner"
	"github.com/neiromaster/enver/internal/store"
	"github.com/spf13/cobra"
)

func (en *cli) newShimCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "shim <profile> <cmd> --as <name>",
		Short: "Create a script that runs a command through enver x with a profile",
		Long: `Write a small script named <name> that runs <cmd> with the environment of
<profile>: running the script is the same as running enver x <profile> -- <cmd>
with the arguments given to it.

The script lands in ~/.local/bin unless --dir names another directory; the
directory has to be on PATH for the name to be found on its own. It holds the
absolute path of this enver binary, so it keeps working from any directory.
On Windows the script is a batch file named <name>.cmd.

An existing file requires --force. Even with --force, a symbolic link is
refused. Both installation and launch refuse a command that resolves to the
shim itself. Use the real command's absolute path or a different --as name.`,
		Example: `  enver shim glm claude --as claude-glm
  enver shim work kubectl --as kubectl-work --dir ~/bin`,
		Args:          cobra.ExactArgs(2),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return en.runShim(cmd, cmd.OutOrStdout(), args[0], args[1])
		},
	}
}

func (en *cli) initShimcmd() {
	en.shimCmd.Flags().StringVar(&en.shimAs, "as", "", "file name of the script")
	en.shimCmd.Flags().StringVar(&en.shimDir, "dir", "", "directory to write the script to (default ~/.local/bin)")
	en.shimCmd.Flags().BoolVar(&en.shimForce, "force", false, "overwrite an existing file")
}

// runShim writes the script for profile and cmdName to the target directory
// and reports where it went. A file already at the target is refused without
// --force; a directory that is not one of PATH's entries gets a note, since
// then the name is not found on its own.
func (en *cli) runShim(cmd *cobra.Command, w io.Writer, profile, cmdName string) error {
	if err := checkShimName(en.shimAs); err != nil {
		return err
	}
	dir, err := en.shimDirPath()
	if err != nil {
		return err
	}
	windows := runtime.GOOS == "windows"
	target := shimTargetPath(dir, en.shimAs, windows)
	existing, err := os.Lstat(target)
	if err == nil {
		if !en.shimForce {
			return en.shimExists(cmd, target, profile, cmdName)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	exe, err := en.execPath()
	if err != nil {
		return err
	}
	if existing != nil {
		binary, err := os.Stat(exe)
		if err != nil {
			return err
		}
		if os.SameFile(existing, binary) {
			return errors.New("refusing to overwrite the enver executable; use a different shim name")
		}
	}
	if err := store.EnsureDir(dir); err != nil {
		return err
	}
	if err := runner.CheckShimTarget(target, cmdName); err != nil {
		return err
	}
	script := render.ShimScript(exe, profile, cmdName, windows)
	if err := store.Write(target, []byte(script), store.Shim); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "✓ created %s\n", displayPath(target)); err != nil {
		return err
	}
	if !dirOnPath(dir) {
		en.renderNotice(displayPath(dir) + " is not on PATH; add it to PATH so the shim is found by name")
	}
	return nil
}

// shimExists is the refusal of a target that is already a file: the hint is
// the same command with --force, and with --dir when the run named one.
func (en *cli) shimExists(cmd *cobra.Command, target, profile, cmdName string) error {
	args := []string{render.Word(profile), render.Word(cmdName), "--as", render.Word(en.shimAs)}
	if cmd.Flags().Changed("dir") {
		args = append(args, "--dir", render.Word(en.shimDir))
	}
	args = append(args, "--force")
	return apperr.New(apperr.General, fmt.Sprintf("%s already exists; not overwriting it", displayPath(target))).
		WithHint(apperr.Hint{Run: &apperr.Command{Verb: "shim", Args: args}})
}

// shimDirPath is the directory the script goes to: --dir, else ~/.local/bin.
func (en *cli) shimDirPath() (string, error) {
	if en.shimDir != "" {
		return filepath.Clean(en.shimDir), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "bin"), nil
}

// checkShimName validates the --as name: the script's file name inside the
// target directory, so it must be given and must not name a path.
func checkShimName(name string) error {
	if name == "" {
		return apperr.New(apperr.Usage, "--as <name> is required")
	}
	if name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return apperr.New(apperr.Usage, fmt.Sprintf("invalid --as name %q: must be a file name, not a path", name))
	}
	return nil
}

// shimTargetPath is the file a shim is written to: dir/name, and on Windows
// dir/name.cmd unless the name already ends in .cmd.
func shimTargetPath(dir, name string, windows bool) string {
	if windows && !strings.EqualFold(filepath.Ext(name), ".cmd") {
		name += ".cmd"
	}
	return filepath.Join(dir, name)
}

// dirOnPath reports whether dir is one of PATH's entries; a trailing
// separator on an entry or on dir does not count. On Windows the compare
// ignores case, since the file system does.
func dirOnPath(dir string) bool {
	want := filepath.Clean(dir)
	for _, entry := range filepath.SplitList(os.Getenv("PATH")) {
		if entry == "" {
			continue
		}
		have := filepath.Clean(entry)
		if have == want || (runtime.GOOS == "windows" && strings.EqualFold(have, want)) {
			return true
		}
	}
	return false
}
