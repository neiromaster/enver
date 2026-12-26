package main

import (
	"fmt"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/app/profiles"
	"github.com/neiromaster/enver/internal/render"
	"github.com/neiromaster/enver/internal/tui"
	"github.com/spf13/cobra"
)

// editRefused is what the editor says when something the user asked for
// could not be done — a save it refused, a choice it rejected: the reason on
// one line, set off the screen the editor has just left by an empty line
// before it and one after. No name of the program stands in front of it and
// there is no next step: the user is still in the editor, a key away from
// the menu, and the reason is all there is to say. The editor stays open.
func (en *cli) editRefused(err error) {
	render.Fprintln(en.errorOut, "")
	render.Fprintln(en.errorOut, err.Error())
	render.Fprintln(en.errorOut, "")
}

func (en *cli) newEditCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "edit [profile]",
		Short:             "Interactively edit a profile",
		Args:              cobra.MaximumNArgs(1),
		SilenceUsage:      true,
		SilenceErrors:     true,
		ValidArgsFunction: en.completeProfileInTargetOrRemote,
		RunE:              en.doEdit,
	}
}

func (en *cli) doEdit(cmd *cobra.Command, args []string) error {
	ws := en.wsOf(cmd)
	if err := en.interactiveOnly("edit"); err != nil {
		return err
	}
	view, err := app.LoadStack(ws.Opts)
	if err != nil {
		return err
	}
	name := ""
	if len(args) > 0 {
		name = args[0]
	}
	if name == "" {
		offered, err := userProfiles(ws)
		if err != nil {
			return err
		}
		picked, err := pickProfile(offered, "Profile to edit", "")
		if err != nil || picked == "" {
			return nil
		}
		name = picked
	}
	ws, _, targetCfg, err := en.loadTargetFor(ws, name)
	if err != nil {
		return err
	}
	st := stageFor(ws, view)
	pick, err := pickerFor(ws, view)
	if err != nil {
		return err
	}
	opened, err := profiles.Open(ws, name, profiles.Options{})
	if err != nil {
		return err
	}
	// A name only remote content provides is not a miss: the remote's content is
	// the base of the patch the session writes, so the menu opens on it exactly
	// as add's collector does. Every other miss — a name the other user layer
	// owns, or one nothing declares — stays notFoundInTarget's answer. Once the
	// copy exists the view under it shows the remote, and the session opens
	// on that base again without the bootstrap's refusal — patchRemoteFor owns
	// that refusal, so the block checks RemoteName only to tell a plain miss
	// from a patch.
	bootstrap := opened.Created
	base := underViewFor(st, name, bootstrap)
	patchRemote, err := patchRemoteFor(ws, base, targetCfg, name, bootstrap)
	if err != nil {
		return err
	}
	if bootstrap && patchRemote == "" {
		return notFoundInTarget(ws, name, opened.Path, "edit")
	}
	res, err := tui.Edit(tui.Session{
		WS:      ws,
		View:    view,
		Opened:  opened,
		Extends: profileOptions(pick, name),
		Remote:  patchRemote,
		Refuse:  en.editRefused,
		// Deleting a profile is the editor's question of the stack, not the
		// command's: a local child can depend on a global parent, which the
		// document of the file being written cannot see.
		Removable: func() error { return guardRemovable(view, name, "remove") },
	})
	if err != nil {
		return err
	}
	if res.Removed {
		fmt.Printf("\n✓ removed profile %q from %s\n", name, displayPath(opened.Path))
		return nil
	}
	fmt.Printf("\n✓ updated profile %q in %s\n", name, displayPath(opened.Path))
	if patchRemote != "" {
		fmt.Printf("→ patches remote %q: its content stays the base, these keys override it\n", patchRemote)
	}
	if res.EncryptNow {
		if err := tui.EncryptMarked(ws, opened.Path, name); err != nil {
			return fmt.Errorf("profile %q saved, but encrypting its secret candidates failed: %w", name, err)
		}
	}
	return nil
}
