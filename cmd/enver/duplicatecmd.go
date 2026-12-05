package main

import (
	"fmt"

	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/ui"
	"github.com/spf13/cobra"
)

func (en *cli) newDuplicateCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "duplicate <src> [new]",
		Short:             "Copy a profile (with its extends, env, and comments)",
		Args:              cobra.MaximumNArgs(2),
		SilenceUsage:      true,
		SilenceErrors:     true,
		ValidArgsFunction: en.completeProfileInTarget,
		RunE: func(cmd *cobra.Command, args []string) error {
			ws := en.wsOf(cmd)
			src := ""
			if len(args) > 0 {
				src = args[0]
			}
			if src == "" {
				if err := en.requireInteractive("profile name"); err != nil {
					return err
				}
				offered, err := userProfiles(ws)
				if err != nil {
					return err
				}
				picked, err := pickProfile(offered, "Profile to duplicate", "")
				if err != nil || picked == "" {
					return nil
				}
				src = picked
			}
			newName := ""
			if len(args) > 1 {
				newName = args[1]
				if err := validateProfileName(newName); err != nil {
					return err
				}
			} else {
				if err := en.requireInteractive("new name"); err != nil {
					return err
				}
				n, ok := promptProfileName("New profile name", ui.Input)
				if !ok {
					return nil
				}
				newName = n
			}
			// The copy goes into the file the source lives in.
			ws, path, targetCfg, err := en.loadTargetFor(ws, src)
			if err != nil {
				return err
			}
			if _, ok := targetCfg.Profiles[newName]; ok {
				return fmt.Errorf("profile %q already exists", newName)
			}
			prof, _, ok, err := config.ReadProfile(path, src)
			if err != nil {
				return err
			}
			if !ok {
				return notFoundInTarget(ws, src, path, "duplicate")
			}
			if err := config.UpsertProfile(path, newName, prof, false, true); err != nil {
				return err
			}
			fmt.Printf("\n✓ duplicated %q → %q in %s\n", src, newName, displayPath(path))
			return nil
		},
	}
}
