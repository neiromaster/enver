package main

import (
	"fmt"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/ui"
	"github.com/spf13/cobra"
)

var removeYes bool

var removeCmd = &cobra.Command{
	Use:               "remove [profile]",
	Short:             "Delete a profile",
	Args:              cobra.MaximumNArgs(1),
	SilenceUsage:      true,
	SilenceErrors:     true,
	ValidArgsFunction: completeProfileInTarget,
	RunE: func(cmd *cobra.Command, args []string) error {
		ws := wsOf(cmd)
		name := ""
		if len(args) > 0 {
			name = args[0]
		}
		if name == "" {
			if err := requireInteractive("profile name"); err != nil {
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
		ws, path, targetCfg, err := loadTargetFor(ws, name)
		if err != nil {
			return err
		}
		if err := requireTargetProfile(ws, targetCfg, path, name, "remove"); err != nil {
			return err
		}
		merged, err := app.Load(ws.Opts)
		if err != nil {
			return err
		}
		if err := guardRemovable(merged, name, "remove"); err != nil {
			return err
		}
		if !removeYes {
			if !interactive() {
				return fmt.Errorf("non-interactive; pass --yes to confirm removal")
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

// guardRemovable blocks deletion when other profiles extend name (merged view —
// a local child can depend on a global parent). Deleting the file's default is
// allowed: DeleteProfile clears the default key along with the profile. Callers
// pre-check existence so DeleteProfile's missing-file no-op cannot mask a wrong
// scope. verb names the refused action ("remove", "rename") in the error.
func guardRemovable(merged config.Config, name, verb string) error {
	if extendedBy := merged.ExtendedBy(name); len(extendedBy) > 0 {
		return fmt.Errorf("refusing to %s %q: extended by %v; repoint or remove those first", verb, name, extendedBy)
	}
	return nil
}

func init() {
	removeCmd.Flags().BoolVarP(&removeYes, "yes", "y", false, "skip confirmation")
}
