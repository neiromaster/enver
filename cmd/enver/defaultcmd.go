package main

import (
	"fmt"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/model/change"
	"github.com/neiromaster/enver/internal/workspace"
	"github.com/spf13/cobra"
)

func (en *cli) newDefaultCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "default [profile]",
		Short:             "Set or show the default profile",
		Args:              cobra.MaximumNArgs(1),
		SilenceUsage:      true,
		SilenceErrors:     true,
		ValidArgsFunction: en.completeProfileInTarget,
		RunE: func(cmd *cobra.Command, args []string) error {
			ws := en.wsOf(cmd)
			if en.defaultClear && len(args) > 0 {
				return apperr.New(apperr.Usage, fmt.Sprintf("--clear takes no profile, got %q", args[0]))
			}
			if en.defaultClear {
				ws, err := en.defaultTarget(ws)
				if err != nil {
					return err
				}
				path := ws.WriteTarget()
				targetCfg, err := config.LoadTarget(path, ws.File != "")
				if err != nil {
					return err
				}
				cleared, err := change.ClearDefault(targetCfg.Model())
				if err != nil {
					return err
				}
				if cleared.Empty() {
					// Reads print the merged default, so a default the other layer
					// holds is the one the user saw; the clear cannot reach it from
					// here, and the note names the command that can.
					if view, err := app.LoadStack(ws.Opts); err == nil && view.Default() != "" {
						if ws.Global {
							fmt.Printf("(the default profile %q is set in the local .enver.yaml, not in the global config — run `%s` without --global)\n", view.Default(), hint(ws, "default", "--clear"))
							return nil
						}
						fmt.Printf("(the default profile %q is set in the global config, not in this file — run `%s`)\n", view.Default(), hint(ws, "default", "--clear", "-g"))
						return nil
					}
					fmt.Println("(no default set in this file)")
					return nil
				}
				if err := config.ClearDefault(path); err != nil {
					return err
				}
				fmt.Printf("✓ cleared default profile in %s\n", displayPath(path))
				return nil
			}
			view, err := app.LoadStack(ws.Opts)
			if err != nil {
				return err
			}
			if len(args) == 0 {
				if len(view.ProfileNames()) == 0 && len(view.Records()) == 0 {
					return app.NoProfilesError()
				}
				if view.Default() == "" {
					return apperr.New(apperr.Config, "no default profile set").WithHint(apperr.Hint{Run: &apperr.Command{Verb: "default", Args: []string{"<profile>"}}})
				}
				fmt.Println(view.Default())
				return nil
			}
			name := args[0]
			if err := validateProfileName(name); err != nil {
				return err
			}
			ws, path, targetCfg, err := en.loadTargetFor(ws, name)
			if err != nil {
				return err
			}
			if err := requireTargetProfile(ws, targetCfg, path, name, "default"); err != nil {
				return err
			}
			if _, err := change.SetDefault(targetCfg.Model(), model.ProfileName(name)); err != nil {
				return err
			}
			if err := config.SetDefault(path, name); err != nil {
				return err
			}
			fmt.Printf("✓ default profile set to %q in %s\n", name, displayPath(path))
			return nil
		},
	}
}

// defaultTarget is the file a --clear rewrites: the pinned layer, else the one
// user layer that sets a default (asking, or refusing, when both do). With no
// default anywhere the user config is the target and the clear reports
// nothing to clear.
func (en *cli) defaultTarget(ws *workspace.Workspace) (*workspace.Workspace, error) {
	if ws.File != "" || ws.Global || ws.Local {
		return ws, nil
	}
	global, err := config.LoadFile(ws.GlobalPath())
	if err != nil {
		return nil, err
	}
	local := config.Config{}
	if !ws.NoLocal {
		if local, err = config.LoadFile(ws.LocalPath()); err != nil {
			return nil, err
		}
	}
	pinned := *ws
	switch {
	case global.Default != "" && local.Default != "":
		if !en.interactive() {
			return nil, apperr.New(apperr.Usage, fmt.Sprintf("both %s and %s set a default; pass --local or --global", displayPath(ws.GlobalPath()), displayPath(ws.LocalPath())))
		}
		i, err := en.chooseLayer("default", []string{ws.GlobalPath(), ws.LocalPath()})
		if err != nil {
			return nil, err
		}
		pinned.Global, pinned.Local = i == 0, i != 0
	case local.Default != "":
		pinned.Local = true
	default:
		pinned.Global = true
	}
	return &pinned, nil
}

func (en *cli) initDefaultcmd() {
	en.defaultCmd.Flags().BoolVar(&en.defaultClear, "clear", false, "clear the default profile")
}
