package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/store"
	"github.com/spf13/cobra"
)

func (en *cli) newCompletionInstallCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "install",
		Short: "Install the completion script for your shell",
		Long: `Write the completion script where your shell loads it from, for the current
user. The shell is taken from $SHELL (PowerShell on Windows) unless --shell
names it. Running it again refreshes the script and changes nothing else.

  bash        ${XDG_DATA_HOME:-~/.local/share}/bash-completion/completions/enver
  zsh         the first writable directory on $fpath, else ~/.zfunc/_enver
  fish        ${XDG_CONFIG_HOME:-~/.config}/fish/completions/enver.fish
  powershell  a script under the data directory, dot-sourced from $PROFILE`,
		Example: `  enver completion install
  enver completion install --shell fish
  enver completion install --print-path`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			shell := en.completionShell
			if shell == "" {
				var err error
				if shell, err = detectShell(); err != nil {
					return err
				}
			}
			return en.installCompletion(cmd.OutOrStdout(), cmd.Root(), shell, en.completionPrintPath)
		},
	}
}

func (en *cli) initCompletioninstall() {
	en.completionInstallCmd.Flags().StringVar(&en.completionShell, "shell", "", "bash, zsh, fish, or powershell (default: from $SHELL)")
	en.completionInstallCmd.Flags().BoolVar(&en.completionPrintPath, "print-path", false, "print where the script would go, without writing it")
	_ = en.completionInstallCmd.RegisterFlagCompletionFunc("shell", cobra.FixedCompletions([]string{"bash", "zsh", "fish", "powershell"}, cobra.ShellCompDirectiveNoFileComp))
}

// detectShell names the user's shell from $SHELL; Windows has no $SHELL
// convention and gets PowerShell.
func detectShell() (string, error) {
	if runtime.GOOS == "windows" {
		return "powershell", nil
	}
	switch name := filepath.Base(os.Getenv("SHELL")); name {
	case "bash", "zsh", "fish":
		return name, nil
	case "pwsh":
		return "powershell", nil
	}
	return "", apperr.New(apperr.Usage, "cannot tell your shell from $SHELL; pass --shell bash, zsh, fish, or powershell")
}

func (en *cli) defaultZshFpath() func() ([]string, error) {
	return func() ([]string, error) {
		out, err := exec.Command("zsh", "-c", `print -l $fpath`).Output()
		if err != nil {
			return nil, err
		}
		return strings.Fields(string(out)), nil
	}
}

func (en *cli) defaultPowerShellProfile() func() (string, error) {
	return func() (string, error) {
		for _, engine := range []string{"pwsh", "powershell"} {
			out, err := exec.Command(engine, "-NoProfile", "-Command", "$PROFILE").Output()
			if err == nil && strings.TrimSpace(string(out)) != "" {
				return strings.TrimSpace(string(out)), nil
			}
		}
		return "", errors.New("cannot find PowerShell to ask for $PROFILE")
	}
}

func (en *cli) defaultDirWritable() func(dir string) bool {
	return func(dir string) bool {
		fi, err := os.Stat(dir)
		if err != nil || !fi.IsDir() {
			return false
		}
		f, err := os.CreateTemp(dir, ".enver-probe-*")
		if err != nil {
			return false
		}
		_ = f.Close()
		_ = os.Remove(f.Name())
		return true
	}
}

// completionMarker tags the $PROFILE line enver adds; installMarker is the one
// install.ps1 adds, which already does the same job.
const (
	completionMarker = "# enver completions (added by enver completion install)"
	installMarker    = "# enver completions (added by install.ps1)"
)

// completionPath is where completion install writes the script for shell
// under home: the path, and a note for the user when the script must be
// wired up by hand (zsh's ~/.zfunc fallback).
func (en *cli) completionPath(shell, home string) (path, note string, err error) {
	switch shell {
	case "bash":
		return filepath.Join(dataHome(home), "bash-completion", "completions", "enver"), "", nil
	case "fish":
		return filepath.Join(configHome(home), "fish", "completions", "enver.fish"), "", nil
	case "zsh":
		path, note = en.zshTarget(home)
		return path, note, nil
	case "powershell":
		return filepath.Join(dataHome(home), "enver", "completions", "enver.ps1"), "", nil
	}
	return "", "", apperr.New(apperr.Usage, fmt.Sprintf("unsupported shell %q (use bash, zsh, fish, or powershell)", shell))
}

func (en *cli) installCompletion(w io.Writer, root *cobra.Command, shell string, printOnly bool) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	path, hint, err := en.completionPath(shell, home)
	if err != nil {
		return err
	}
	if printOnly {
		_, err := fmt.Fprintln(w, path)
		return err
	}
	var script bytes.Buffer
	switch shell {
	case "bash":
		err = root.GenBashCompletionV2(&script, true)
	case "zsh":
		err = root.GenZshCompletion(&script)
	case "fish":
		err = root.GenFishCompletion(&script, true)
	case "powershell":
		err = root.GenPowerShellCompletionWithDesc(&script)
	}
	if err != nil {
		return err
	}
	if err := store.WriteIfChanged(path, script.Bytes(), store.Config); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "✓ %s completion installed at %s\n", shell, path); err != nil {
		return err
	}
	if shell == "powershell" {
		profile, err := en.powerShellProfile()
		if err != nil {
			return err
		}
		added, err := wireProfile(profile, path)
		if err != nil {
			return err
		}
		if added {
			hint = fmt.Sprintf("added a line to %s that loads it", profile)
		}
	}
	if hint != "" {
		if _, err := fmt.Fprintln(w, "  "+hint); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintln(w, "  open a new shell to use it")
	return err
}

// zshTarget picks the first writable $fpath directory, so the script loads
// with no further setup; otherwise ~/.zfunc, which the user adds to $fpath.
func (en *cli) zshTarget(home string) (path, hint string) {
	if dirs, err := en.zshFpath(); err == nil {
		for _, d := range dirs {
			if en.dirWritable(d) {
				return filepath.Join(d, "_enver"), ""
			}
		}
	}
	return filepath.Join(home, ".zfunc", "_enver"),
		"~/.zfunc is not on $fpath yet; add to ~/.zshrc, before compinit: fpath=(~/.zfunc $fpath)"
}

// wireProfile appends the line that dot-sources script to the PowerShell
// profile, once. It reports whether it added the line.
func wireProfile(profile, script string) (bool, error) {
	data, err := os.ReadFile(profile)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if bytes.HasPrefix(data, []byte{0xff, 0xfe}) || bytes.HasPrefix(data, []byte{0xfe, 0xff}) {
		return false, fmt.Errorf("%s is UTF-16; add this line to it yourself: . %q", profile, script)
	}
	if bytes.Contains(data, []byte(completionMarker)) || bytes.Contains(data, []byte(installMarker)) {
		return false, nil
	}
	quoted := strings.NewReplacer("`", "``", `"`, "`\"", "$", "`$").Replace(script)
	var b bytes.Buffer
	b.Write(data)
	if len(data) > 0 && !bytes.HasSuffix(data, []byte("\n")) {
		b.WriteString("\n")
	}
	b.WriteString(completionMarker + "\n")
	fmt.Fprintf(&b, "if (Test-Path \"%s\") { . \"%s\" }\n", quoted, quoted)
	return true, store.Write(profile, b.Bytes(), store.Config)
}

func dataHome(home string) string {
	if d := os.Getenv("XDG_DATA_HOME"); filepath.IsAbs(d) {
		return d
	}
	if runtime.GOOS == "windows" {
		if d := os.Getenv("LOCALAPPDATA"); d != "" {
			return d
		}
	}
	return filepath.Join(home, ".local", "share")
}

func configHome(home string) string {
	if d := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(d) {
		return d
	}
	return filepath.Join(home, ".config")
}
