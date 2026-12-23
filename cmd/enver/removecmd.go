package main

import (
	"errors"
	"fmt"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/model/change"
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
			edits, err := change.DeleteProfile(targetCfg.Model(), model.ProfileName(name), view.ExtendedBy(name))
			if err != nil {
				return refused(err, "remove")
			}
			// The rule clears the default when it named the profile removed.
			clearedDefault := targetCfg.Default != "" && edits.Document.Default == ""
			if !en.removeYes {
				if !en.interactive() {
					return apperr.New(apperr.Usage, "non-interactive; pass --yes to confirm removal")
				}
				ans, err := ui.Confirm(fmt.Sprintf("Delete profile %q?", name), false)
				if err != nil || !ans {
					return aborted(cmd.OutOrStdout())
				}
			}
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

// refused turns what a rule over a document refused into the message of the
// command that asked: a profile another one extends is not removed or renamed
// until those profiles point elsewhere. Any other refusal stands as it is.
// verb names the refused action ("remove", "rename").
func refused(err error, verb string) error {
	var extended *change.Extended
	if errors.As(err, &extended) {
		return fmt.Errorf("refusing to %s %q: extended by %v; repoint or remove those first", verb, extended.Name, extended.By)
	}
	return err
}

// guardRemovable blocks deletion when other profiles extend name (full view —
// a local child can depend on a global parent). It is the question of the
// editor, which holds the view of the stack and not the document of the file
// it will write. Deleting the file's default is allowed: the removal clears the
// default key along with the profile. verb names the refused action in the error.
func guardRemovable(view config.StackView, name, verb string) error {
	if extendedBy := view.ExtendedBy(name); len(extendedBy) > 0 {
		return fmt.Errorf("refusing to %s %q: extended by %v; repoint or remove those first", verb, name, extendedBy)
	}
	return nil
}

func (en *cli) initRemovecmd() {
	en.removeCmd.Flags().BoolVarP(&en.removeYes, "yes", "y", false, "skip confirmation")
}
