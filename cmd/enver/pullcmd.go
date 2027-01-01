package main

import (
	"maps"
	"slices"
	"strings"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/store"
	"github.com/neiromaster/enver/internal/ui"
	"github.com/neiromaster/enver/internal/workspace"
	"github.com/spf13/cobra"
)

// newPullCmd is the pull alias of remote update: same flags, same output. The
// flags of the old modes stay declared but hidden so a run that still spells
// them is told the command that replaced it rather than only that the flag is
// unknown.
func (en *cli) newPullCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "pull [<name>…]",
		Short: "Update registered remotes (alias of remote update)",
		Long: `Update the named records, or every registered record when none is named.
pull is an alias of remote update. Top-level GitHub branches and HEAD are
fetched on each update. Verified tags and commit pins can be kept, as can
unchanged, verified children even if their upstream branch moved. A failed
named ref lookup does not fall back to HEAD.

Registration moved to enver remote add, the listing to enver remote list and
removal to enver remote rm. A fetch refuses to connect to loopback, link-local,
CGNAT and private addresses; --allow-private allows them. --force accepts a
takeover of patch profiles without asking, and --dry-run prints the plan and
writes nothing.`,
		Args:              cobra.ArbitraryArgs,
		SilenceUsage:      true,
		SilenceErrors:     true,
		ValidArgsFunction: en.completePull,
		RunE: func(cmd *cobra.Command, args []string) error {
			if en.pullList {
				return apperr.New(apperr.Usage, "pull is an alias of remote update; list records with enver remote list")
			}
			if en.pullRm {
				return apperr.New(apperr.Usage, "pull is an alias of remote update; remove a record with enver remote rm")
			}
			if err := validateRemoteNames(args); err != nil {
				return err
			}
			ws := en.wsOf(cmd)
			opts, err := en.pullOptions(ws, false)
			if err != nil {
				return err
			}
			opts.Force = en.pullForce
			opts.AllowPrivate = en.pullAllowPrivate
			opts.DryRun = en.remoteUpdateDryRun
			return en.runRemoteUpdate(cmd, ws, opts, args)
		},
	}
}

// pullOptions assembles the run: the view the gate judges against, the
// two user layers with the write target first, and the injected seams. Under
// --file the file is the whole config, so it is the target, there is no other
// layer, and the messages name the file. includeHidden reads the other layer
// even under --no-local: a removal or a pin must see every declaration, since
// deleting content a hidden layer still declares would blank its profiles.
func (en *cli) pullOptions(ws *workspace.Workspace, includeHidden bool) (app.PullOptions, error) {
	view, err := app.LoadStack(ws.Opts)
	if err != nil {
		return app.PullOptions{}, err
	}
	target, other := store.GlobalPath(ws.ConfigPath), store.LocalPath()
	label := ""
	if ws.Local {
		target, other = other, target
	}
	if ws.File != "" {
		target, other = ws.File, ""
		label = "file " + ws.File
	}
	opts := app.PullOptions{
		TargetIsGlobal:   !ws.Local && ws.File == "",
		TargetLabel:      label,
		Force:            en.pullForce,
		AllowPrivate:     en.pullAllowPrivate,
		View:             view,
		Fetch:            en.pullFetch,
		ResolveGitHubRef: en.pullResolveRef,
		GistHead:         en.pullGistHead,
		Tags:             en.pullTags,
		HeadCommit:       en.pullHeadCommit,
		Confirm:          ui.Confirm,
		Command:          commandOf(ws),
		TargetPath:       target,
		OtherPath:        other,
	}
	if opts.Target, opts.TargetVersion, err = config.ReadTargetAt(opts.TargetPath, false, config.Version{}); err != nil {
		return app.PullOptions{}, err
	}
	if opts.OtherPath != "" && (!ws.NoLocal || includeHidden) {
		if opts.Other, opts.OtherVersion, err = config.ReadTargetAt(opts.OtherPath, false, config.Version{}); err != nil {
			return app.PullOptions{}, err
		}
	}
	return opts, nil
}

// completePull offers the record names the active view registers: the user
// files by default, the one file under --file. It loads the view directly
// rather than through app.LoadStack so no load-time warning can leak into a
// shell's completion output.
func (en *cli) completePull(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveDefault
	}
	if err := en.attachWorkspace(cmd); err != nil {
		return nil, cobra.ShellCompDirectiveError
	}
	file, _ := cmd.Flags().GetString("file")
	cfgPath, _ := cmd.Flags().GetString("config")
	noLocal, _ := cmd.Flags().GetBool("no-local")
	view, err := config.LoadStack(cfgPath, !noLocal, file)
	if err != nil {
		return nil, cobra.ShellCompDirectiveError
	}
	var out []string
	for _, name := range slices.Sorted(maps.Keys(view.Records())) {
		if strings.HasPrefix(name, toComplete) {
			out = append(out, name)
		}
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}

func (en *cli) initPullcmd() {
	en.pullCmd.Flags().BoolVar(&en.pullForce, "force", false, "accept a takeover of existing profiles without confirming")
	en.pullCmd.Flags().BoolVar(&en.remoteUpdateDryRun, "dry-run", false, "print the plan without writing anything")
	en.pullCmd.Flags().BoolVar(&en.pullAllowPrivate, "allow-private", false, "allow connections to loopback, link-local, private and CGNAT addresses")
	en.pullCmd.Flags().BoolVar(&en.pullList, "list", false, "removed: list records with enver remote list")
	_ = en.pullCmd.Flags().MarkHidden("list")
	en.pullCmd.Flags().BoolVar(&en.pullRm, "rm", false, "removed: remove a record with enver remote rm")
	_ = en.pullCmd.Flags().MarkHidden("rm")
}
