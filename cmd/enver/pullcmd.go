package main

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/remote"
	"github.com/neiromaster/enver/internal/store"
	"github.com/neiromaster/enver/internal/ui"
	"github.com/neiromaster/enver/internal/workspace"
	"github.com/spf13/cobra"
)

func (en *cli) newPullCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "pull [<source>|<name>]",
		Short: "Fetch a remote config and register it",
		Long: `Fetch a remote config, validate it, and store it where every read command
loads it as the lowest layer.

  enver pull <source> --as <name>       register a source and fetch it now
  enver pull <name>                     re-fetch one registered remote
  enver pull                            re-fetch every registered remote
  enver pull --list                     list registered remotes and their last pull
  enver pull --rm <name>                remove the record (and its content)

A source is github:owner/repo[@ref], optionally with a path inside the repo,
gist:owner/id[/file][@revision] (a gist has no branches or tags, so a revision
is the full 40-character sha), an https URL, or file:<path> — a local file read
from disk with no network, stored by its absolute path. A github source without
a ref is pinned to the repository's latest semver tag, or to the commit behind
HEAD when it has none; @HEAD follows the branch. An https source without a ref
stays unpinned. A pull refuses to connect to loopback, link-local, CGNAT and
private addresses; --allow-private allows them. Registration writes the global
config; --local writes the project's .enver.yaml instead, so the record travels
with the repository. Under --file registration writes that file. A remote's
profiles appear under its record name as a prefix, unless --no-prefix stores
them under their bare upstream names.

Nothing is resolved from the network when a profile is read: run enver pull
again to refresh. Removing a record deletes its content only when no visible
layer still declares it, and -g/--local target an explicit layer instead of the
closest declaration.`,
		Args:              cobra.MaximumNArgs(1),
		SilenceUsage:      true,
		SilenceErrors:     true,
		ValidArgsFunction: en.completePull,
		RunE: func(cmd *cobra.Command, args []string) error {
			ws := en.wsOf(cmd)
			// Flags that cannot go together are a mistake in the invocation.
			if en.pullLocal && ws.File != "" {
				return apperr.New(apperr.Usage, "--local and --file conflict; --file is the whole config")
			}
			if en.pullLocal && ws.Global {
				return apperr.New(apperr.Usage, "--local and --global conflict; pick the layer the record belongs to")
			}
			if en.pullList {
				return en.runPullList(cmd, args)
			}
			if en.pullRm {
				// --rm takes a name of its own and none of the flags a
				// registration uses: each mix is a mistake in the invocation.
				for _, conflict := range []struct {
					mixed bool
					msg   string
				}{
					{len(args) == 0, "--rm requires a remote name"},
					{en.pullAs != "", "--as names a record being registered; --rm removes a record that already exists"},
					{en.pullNoPrefix, "--no-prefix sets how a registration stores its profiles; --rm removes a record instead"},
					{en.pullForce, "--force accepts a takeover without confirming; --rm removes the record without a prompt"},
					{en.pullAllowPrivate, "--allow-private allows a pull to connect to private addresses; --rm removes a record without fetching"},
				} {
					if conflict.mixed {
						return apperr.New(apperr.Usage, conflict.msg)
					}
				}
				opts, err := en.pullOptions(ws)
				if err != nil {
					return err
				}
				opts.LayerPinned = en.pullLocal || ws.Global
				opts.OtherHidden = ws.NoLocal
				summary, err := app.PullRemove(args[0], opts)
				if err != nil {
					return err
				}
				_, err = fmt.Fprint(cmd.OutOrStdout(), summary)
				return err
			}
			opts, err := en.pullOptions(ws)
			if err != nil {
				return err
			}
			summary, err := en.dispatchPull(ws, opts, args)
			if err != nil {
				_, _ = fmt.Fprint(cmd.OutOrStdout(), summary)
				return err
			}
			if summary == "" {
				if len(opts.View.Records()) == 0 {
					return en.printRemoteStatuses(ws, cmd.OutOrStdout(), nil)
				}
				return aborted(cmd.OutOrStdout())
			}
			_, err = fmt.Fprint(cmd.OutOrStdout(), summary)
			return err
		},
	}
}

// runPull dispatches on the argument: nothing pulls every registered remote, a
// record name re-fetches that one, and anything else is a source to register
// under --as.
func (en *cli) dispatchPull(ws *workspace.Workspace, opts app.PullOptions, args []string) (string, error) {
	// Each refusal here is an argument or a flag that does not fit the others:
	// a mistake in the invocation.
	usage := func(format string, args ...any) error {
		return apperr.New(apperr.Usage, fmt.Sprintf(format, args...))
	}
	if len(args) == 0 {
		if en.pullAs != "" {
			register := &apperr.Command{Verb: "pull", Args: []string{"<source>", "--as", "<name>"}}
			return "", apperr.New(apperr.Usage, "--as names the record for a source").WithHint(apperr.Hint{Run: register})
		}
		return app.PullAll(opts)
	}
	raw := args[0]
	if !config.ValidRecordName(raw) {
		if _, _, err := remote.SplitRef(raw); err != nil {
			return "", apperr.Wrap(err, apperr.Usage, fmt.Sprintf("%q is neither a source enver can fetch nor a registered remote name: %v", raw, err))
		}
		if en.pullAs == "" {
			return "", usage("registering a source needs --as <name>, the record name its profiles are prefixed with")
		}
		return app.Pull(raw, en.pullAs, opts)
	}
	if en.pullAs != "" {
		return "", usage("--as applies only when registering a source; %q is a recorded remote name", raw)
	}
	return app.PullUpdate(raw, opts)
}

// pullOptions assembles the run: the view the gate judges against, the
// two user layers with the write target first, and the injected seams. Under
// --file the file is the whole config, so it is the target, there is no other
// layer, and the messages name the file.
func (en *cli) pullOptions(ws *workspace.Workspace) (app.PullOptions, error) {
	view, err := app.LoadStack(ws.Opts)
	if err != nil {
		return app.PullOptions{}, err
	}
	target, other := store.GlobalPath(ws.ConfigPath), store.LocalPath()
	label := ""
	if en.pullLocal {
		target, other = other, target
	}
	if ws.File != "" {
		target, other = ws.File, ""
		label = "file " + ws.File
	}
	opts := app.PullOptions{
		TargetIsGlobal: !en.pullLocal && ws.File == "",
		TargetLabel:    label,
		NoPrefix:       en.pullNoPrefix,
		Force:          en.pullForce,
		AllowPrivate:   en.pullAllowPrivate,
		View:           view,
		Fetch:          en.pullFetch,
		GistHead:       en.pullGistHead,
		Tags:           en.pullTags,
		HeadCommit:     en.pullHeadCommit,
		Confirm:        ui.Confirm,
		Command:        commandOf(ws),
		TargetPath:     target,
		OtherPath:      other,
	}
	if opts.Target, err = config.LoadFile(opts.TargetPath); err != nil {
		return app.PullOptions{}, err
	}
	// Under --no-local the local layer is not part of the view a registration or
	// a re-fetch judges, so it is not read and cannot block one. A removal is
	// different: deleting content a local record still declares would blank every
	// profile under its prefix, so --rm always sees both layers. Under --file
	// OtherPath is empty: there is no other layer to read.
	if opts.OtherPath != "" && (!ws.NoLocal || en.pullRm) {
		if opts.Other, err = config.LoadFile(opts.OtherPath); err != nil {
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
	en.pullCmd.Flags().StringVar(&en.pullAs, "as", "", "record name for a source being registered")
	en.pullCmd.Flags().BoolVar(&en.pullLocal, "local", false, "write the record to ./.enver.yaml instead of the global config")
	en.pullCmd.Flags().BoolVar(&en.pullNoPrefix, "no-prefix", false, "store the remote's profiles under their bare upstream names")
	en.pullCmd.Flags().BoolVar(&en.pullRm, "rm", false, "remove the record (and its content when no layer still declares it)")
	en.pullCmd.Flags().BoolVar(&en.pullForce, "force", false, "accept a takeover of existing profiles without confirming")
	en.pullCmd.Flags().BoolVar(&en.pullList, "list", false, "list registered remotes and their last-pulled commit and time")
	en.pullCmd.Flags().BoolVar(&en.pullAllowPrivate, "allow-private", false, "allow connections to loopback, link-local, private and CGNAT addresses")
}
