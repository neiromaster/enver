package main

import (
	"fmt"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/ui"
	"github.com/spf13/cobra"
)

func (en *cli) newRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "remove [profile]",
		Short:             "Delete a profile",
		Args:              cobra.MaximumNArgs(1),
		SilenceUsage:      true,
		SilenceErrors:     true,
		ValidArgsFunction: en.completeProfileInTarget,
		RunE: func(cmd *cobra.Command, args []string) error {
			ws := en.wsOf(cmd)
			name := ""
			if len(args) > 0 {
				name = args[0]
			}
			if name == "" {
				if err := en.requireInteractive("profile name"); err != nil {
					return err
				}
				offered, err := userProfiles(ws)
				if err != nil {
					return err
				}
				picked, err := pickProfile(offered, "Profile to remove", "")
				if err != nil || picked == "" {
					return nil
				}
				name = picked
			}
			ws, path, targetCfg, err := en.loadTargetFor(ws, name)
			if err != nil {
				return err
			}
			if err := requireTargetProfile(ws, targetCfg, path, name, "remove"); err != nil {
				return err
			}
			view, err := app.LoadStack(ws.Opts)
			if err != nil {
				return err
			}
			if err := guardRemovable(view, name, "remove"); err != nil {
				return err
			}
			if !en.removeYes {
				if !en.interactive() {
					return apperr.New(apperr.Usage, "non-interactive; pass --yes to confirm removal")
				}
				ans, err := ui.Confirm(fmt.Sprintf("Delete profile %q?", name), false)
				if err != nil || !ans {
					return aborted(cmd.OutOrStdout())
				}
			}
			clearedDefault := targetCfg.Default == name
			if err := config.DeleteProfile(path, name); err != nil {
				return err
			}
			if clearedDefault {
				fmt.Printf("\n✓ removed profile %q from %s (default cleared)\n", name, displayPath(path))
			} else {
				fmt.Printf("\n✓ removed profile %q from %s\n", name, displayPath(path))
			}
			return nil
		},
	}
}

// guardRemovable blocks deletion when other profiles extend name (full view —
// a local child can depend on a global parent). Deleting the file's default is
// allowed: DeleteProfile clears the default key along with the profile. Callers
// pre-check existence so DeleteProfile's missing-file no-op cannot mask a wrong
// scope. verb names the refused action ("remove", "rename") in the error.
func guardRemovable(view config.StackView, name, verb string) error {
	if extendedBy := view.ExtendedBy(name); len(extendedBy) > 0 {
		return fmt.Errorf("refusing to %s %q: extended by %v; repoint or remove those first", verb, name, extendedBy)
	}
	return nil
}

func (en *cli) initRemovecmd() {
	en.removeCmd.Flags().BoolVarP(&en.removeYes, "yes", "y", false, "skip confirmation")
}
