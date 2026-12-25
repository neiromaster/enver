package main

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/app/profiles"
	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/model/change"
	"github.com/neiromaster/enver/internal/ui"
	"github.com/neiromaster/enver/internal/workspace"
	"github.com/spf13/cobra"
)

// completeImport drives shell completion for `enver import`: the first positional
// argument is a .env file path (default file completion), the second is a profile
// name (profile completion). This inverts completeProfile, which assumes arg 0 is
// a profile and is wrong for import.
func (en *cli) completeImport(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) == 0 {
		return nil, cobra.ShellCompDirectiveDefault
	}
	return en.targetProfiles(cmd, toComplete), cobra.ShellCompDirectiveNoFileComp
}

func (en *cli) newImportCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "import <file> [profile]",
		Short:             "Import a .env file into a profile",
		Args:              cobra.RangeArgs(1, 2),
		SilenceUsage:      true,
		SilenceErrors:     true,
		ValidArgsFunction: en.completeImport,
		RunE: func(cmd *cobra.Command, args []string) error {
			ws := en.wsOf(cmd)
			file := args[0]
			name := ""
			if len(args) > 1 {
				name = args[1]
			}
			var r io.Reader
			if file == "-" {
				r = os.Stdin
			} else {
				f, err := os.Open(file)
				if err != nil {
					// The file the user named to import is theirs: one that
					// cannot be opened is a problem in their files.
					return apperr.Wrap(err, apperr.Config, err.Error())
				}
				defer func() { _ = f.Close() }()
				r = f
			}
			if name == "" {
				if err := en.requireInteractive("profile name"); err != nil {
					return err
				}
				n, ok := promptProfileName("Profile name", ui.Input)
				if !ok {
					return nil
				}
				name = n
			} else if err := validateProfileName(name); err != nil {
				return err
			}
			// Resolution spans every layer, so the full view answers the extends
			// judgments and supplies the stack the write's marks come from.
			view, err := app.LoadStack(ws.Opts)
			if err != nil {
				return err
			}
			// The remote under the name — the full view on a bootstrap, the view
			// under the copy once the target holds one — names the base the patch
			// overrides; a global patch needs the global file to see the record, on
			// a bootstrap.
			ws, path, targetCfg, err := en.loadTargetFor(ws, name)
			if err != nil {
				return err
			}
			st := stageFor(ws, view)
			if en.importExtends != "" {
				parents := app.SplitExtends(en.importExtends)
				for _, p := range parents {
					if !view.Has(p) {
						return fmt.Errorf("extends profile %q does not exist", p)
					}
				}
				if err := extendsCycleError(st, name, parents); err != nil {
					return err
				}
			}
			_, declared := targetCfg.Profiles[name]
			bootstrap := !declared
			patchRemote, err := patchRemoteFor(ws, underViewFor(st, name, bootstrap), targetCfg, name, bootstrap)
			if err != nil {
				return err
			}
			summary, err := app.ImportEnv(r, path, name, en.importExtends, app.ImportOptions{
				FileLabel:  displayPath(path),
				Replace:    en.importReplace,
				Force:      en.importForce,
				Confirm:    ui.Confirm,
				Command:    commandOf(ws),
				Resolve:    func(profile string) (config.Resolved, error) { return effectiveResolve(ws, profile) },
				View:       st.view,
				Target:     st.target,
				RemoteBase: patchRemote,
				Plan: func(changes []change.Change) ([]string, error) {
					res, err := profiles.Plan(ws, name, profiles.Options{}, changes...)
					return res.Unfenced, err
				},
			})
			if err != nil {
				return err
			}
			if summary != "" {
				_, err := fmt.Fprint(cmd.OutOrStdout(), summary)
				return err
			}
			return aborted(cmd.OutOrStdout())
		},
	}
}

func (en *cli) initImportcmd() {
	en.importCmd.Flags().BoolVar(&en.importReplace, "replace", false, "wipe the profile's own env and unset list before importing")
	en.importCmd.Flags().BoolVar(&en.importForce, "force", false, "skip the --replace removal confirmation")
	en.importCmd.Flags().StringVar(&en.importExtends, "extends", "", "set or override the profile's extends (comma-separated for multiple)")
	_ = en.importCmd.RegisterFlagCompletionFunc("extends", en.completeImportExtends)
}

// completeImportExtends completes the --extends flag: the trailing
// comma-segment against the merged view the flag is itself validated on,
// keeping typed parents as the prefix and not re-offering them.
func (en *cli) completeImportExtends(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if err := en.attachWorkspace(cmd); err != nil {
		return nil, cobra.ShellCompDirectiveError
	}
	prefix := ""
	if i := strings.LastIndex(toComplete, ","); i >= 0 {
		prefix = toComplete[:i+1]
		toComplete = toComplete[i+1:]
	}
	picked := app.SplitExtends(prefix)
	cfgPath, _ := cmd.Flags().GetString("config")
	noLocal, _ := cmd.Flags().GetBool("no-local")
	file, _ := cmd.Flags().GetString("file")
	var out []string
	for _, n := range app.MatchingProfiles(app.Options{ConfigPath: cfgPath, NoLocal: noLocal, FilePath: file}, toComplete) {
		if !slices.Contains(picked, n) {
			out = append(out, prefix+n)
		}
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}

// effectiveResolve resolves a profile from the view the read commands use,
// after import has written its target file — fence reporting must judge the
// profile as show, export, and x will see it.
func effectiveResolve(ws *workspace.Workspace, profile string) (config.Resolved, error) {
	view, err := app.LoadStack(ws.Opts)
	if err != nil {
		return config.Resolved{}, err
	}
	return view.Resolve([]string{profile})
}
