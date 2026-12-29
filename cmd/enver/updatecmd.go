package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/neiromaster/enver/internal/update"
	"github.com/neiromaster/enver/internal/version"
	"github.com/spf13/cobra"
)

func (en *cli) newUpdateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "update",
		Short: "Update enver to the latest release",
		Long: `Update enver to the latest release.

For npm, Homebrew and go install, enver runs the owning package manager.
Otherwise it shows a manual download link and verification instructions
without changing the installed binary.

  enver update            update or show manual steps
  enver update --check    only report whether an update is available

Exit codes: 0 up to date or updated, 1 update available but not applied,
2 error.`,
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			check, _ := cmd.Flags().GetBool("check")
			return en.runUpdate(check)
		},
	}
}

func (en *cli) initUpdatecmd() {
	en.updateCmd.Flags().Bool("check", false, "report whether an update is available and exit, without applying it")
}

// Resolve symlinks before detecting which package manager owns the binary.
func (en *cli) defaultExecPath() func() (string, error) {
	return func() (string, error) {
		exe, err := os.Executable()
		if err != nil {
			return "", err
		}
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			return resolved, nil
		}
		return exe, nil
	}
}

// delegate runs the owning package manager's update with stdio connected.
// Overridable in tests.
func (en *cli) defaultDelegate() func(name string, args []string) error {
	return func(name string, args []string) error {
		cmd := exec.Command(name, args...)
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("%s update failed: %w", name, err)
		}
		return nil
	}
}

// runUpdate applies the update, or reports it under --check. The returned
// codedError carries the exit code out of main (0 nil, 1 available, 2 error).
func (en *cli) runUpdate(check bool) error {
	exe, err := en.execPath()
	if err != nil {
		return exitErr(fmt.Errorf("locate the enver binary: %w", err), 2)
	}
	c := en.newUpdateClient()
	latest, err := c.LatestVersion()
	if err != nil {
		return exitErr(fmt.Errorf("check for the latest release: %w", err), 2)
	}
	current := version.Resolved()
	if !update.IsKnownVersion(current) {
		return exitErr(fmt.Errorf("cannot update: version %q is not a release (built from source?); install from a release tag or archive first", current), 2)
	}
	if update.LatestOrEqual(current, latest) {
		fmt.Printf("enver %s is up to date\n", current)
		return nil
	}
	if !check {
		sys := en.updateSystem()
		if name, args, ok := sys.Command(sys.ResolveMethod(exe), exe); ok {
			if err := en.delegate(name, args); err != nil {
				return exitErr(err, 2)
			}
			return nil
		}
	}
	fmt.Printf("an update is available: %s -> %s\n", current, latest)
	if !check {
		fmt.Printf("Download the archive from https://github.com/%s/releases/tag/%s\n", update.Repo, latest)
		fmt.Println("Verify it before replacing the binary manually:")
		fmt.Printf("  gh attestation verify %s -R %s --source-ref refs/tags/%s --signer-workflow %s/.github/workflows/release.yml\n",
			update.ArtifactName(latest), update.Repo, latest, update.Repo)
	}
	return &codedError{err: fmt.Errorf("update available"), code: 1, silent: true}
}
