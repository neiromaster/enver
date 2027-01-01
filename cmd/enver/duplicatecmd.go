package main

import (
	"errors"
	"fmt"

	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/model/change"
	"github.com/neiromaster/enver/internal/ui"
	"github.com/spf13/cobra"
)

func (en *cli) newDuplicateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "duplicate <src> [new]",
		Short: "Copy a profile's own settings and inheritance",
		Long: `Copy a profile's description, extends, requires, unset, env and env comments.
Inherited settings stay in the parents. The default profile does not change.`,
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
			// The copy goes into the file the source lives in. The rule asks
			// the new name before the source: a taken name is refused as taken
			// whatever the source is, and an absent source gets the hint at
			// the other layer.
			ws, path, targetCfg, err := en.loadTargetFor(ws, src)
			if err != nil {
				return err
			}
			_, err = change.Duplicate(targetCfg.Model(), model.ProfileName(src), model.ProfileName(newName))
			var missing *change.Missing
			if errors.As(err, &missing) && missing.Name == model.ProfileName(src) {
				return notFoundInTarget(ws, src, path, "duplicate")
			}
			if err != nil {
				return err
			}
			prof, _, ok, err := config.ReadTargetProfile(path, src, ws.File != "")
			if err != nil {
				return err
			}
			if !ok {
				return notFoundInTarget(ws, src, path, "duplicate")
			}
			if err := config.CreateProfile(path, newName, prof); err != nil {
				return err
			}
			fmt.Printf("\n✓ duplicated %q → %q in %s\n", src, newName, displayPath(path))
			return nil
		},
	}
}
