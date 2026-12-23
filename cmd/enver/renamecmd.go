package main

import (
	"fmt"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/model/change"
	"github.com/neiromaster/enver/internal/ui"
	"github.com/spf13/cobra"
)

func (en *cli) newRenameCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "rename [old] [new]",
		Short:             "Rename a profile and rewrite extends/default references",
		Args:              cobra.MaximumNArgs(2),
		SilenceUsage:      true,
		SilenceErrors:     true,
		ValidArgsFunction: en.completeProfileInTarget,
		RunE: func(cmd *cobra.Command, args []string) error {
			ws := en.wsOf(cmd)
			oldName := ""
			if len(args) > 0 {
				oldName = args[0]
			}
			if oldName == "" {
				if err := en.requireInteractive("profile name"); err != nil {
					return err
				}
				offered, err := userProfiles(ws)
				if err != nil {
					return err
				}
				picked, err := pickProfile(offered, "Profile to rename", "")
				if err != nil || picked == "" {
					return nil
				}
				oldName = picked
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
				n, ok := promptProfileName("New name", ui.Input)
				if !ok {
					return nil
				}
				newName = n
			}
			ws, path, targetCfg, err := en.loadTargetFor(ws, oldName)
			if err != nil {
				return err
			}
			if err := requireTargetProfile(ws, targetCfg, path, oldName, "rename"); err != nil {
				return err
			}
			// The file is rewritten without the other layers, so a profile
			// extended from another layer would dangle its children: the rule
			// is told every profile of the stack that extends this one.
			view, err := app.LoadStack(ws.Opts)
			if err != nil {
				return err
			}
			renamed, err := change.Rename(targetCfg.Model(), model.ProfileName(oldName), model.ProfileName(newName), view.ExtendedBy(oldName))
			if err != nil {
				return refused(err, "rename")
			}
			if renamed.Empty() {
				fmt.Printf("%q is already named that; nothing to rename\n", newName)
				return nil
			}
			if err := config.RenameProfile(path, oldName, newName); err != nil {
				return err
			}
			fmt.Printf("\n✓ renamed %q → %q in %s\n", oldName, newName, displayPath(path))
			return nil
		},
	}
}
