package main

import (
	"fmt"
	"strings"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/remote/fetch"
	"github.com/neiromaster/enver/internal/workspace"
	"github.com/spf13/cobra"
)

// newRemoteCmd builds the remote command group: the one place remotes are
// registered, listed, refreshed, compared, pinned and removed. pull is an
// alias of remote update.
func (en *cli) newRemoteCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "remote",
		Short: "Register, list, update, compare, pin and remove remote configs",
		Long: `Manage the remote configs enver loads as the lowest layer, so profiles can
extend names another machine publishes; nothing is fetched while a profile is
read.

  enver remote add <source> [--as <name>]   register a source and fetch it now
  enver remote list [--refresh]             list records and their freshness
  enver remote update [name…]               fetch records again (pull is an alias)
  enver remote diff <name>                  show the plan without applying it
  enver remote rm <name>                    remove the record and its content
  enver remote pin <name> [ref]             pin the record to a commit or ref

A remote's profiles appear under its record name as a prefix, unless
--no-prefix stores them under their bare upstream names. A record defaults to
the global config; --local writes the project's .enver.yaml, so the record
travels with the repository, and under --file the record is written to that
file.`,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	en.remoteAddCmd = en.newRemoteAddCmd()
	en.remoteListCmd = en.newRemoteListCmd()
	en.remoteUpdateCmd = en.newRemoteUpdateCmd()
	en.remoteDiffCmd = en.newRemoteDiffCmd()
	en.remoteRmCmd = en.newRemoteRmCmd()
	en.remotePinCmd = en.newRemotePinCmd()
	cmd.AddCommand(en.remoteAddCmd, en.remoteListCmd, en.remoteUpdateCmd, en.remoteDiffCmd, en.remoteRmCmd, en.remotePinCmd)
	return cmd
}

// newRemoteAddCmd registers a source and fetches it under the record name: the
// source's own name when the user named none (github: takes its repository,
// gist: gist-<id>), --as otherwise. The trust screen is always printed; a new
// host or a key that can change what runs is confirmed first, and outside a
// terminal those need --yes.
func (en *cli) newRemoteAddCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "add <source> [--as <name>]",
		Short: "Register a remote config and fetch it",
		Long: `Register a source under a record name and fetch it now. The record is
written to the global config by default; --local writes the project's
.enver.yaml, and under --file the record is written to that file. A name the
target already declares is re-registered: a changed source or pull mode that
would take over user patch profiles under its prefix is confirmed first,
--force accepting it without a question.

A source is github:owner/repo[@ref], optionally with a path inside the repo,
gist:owner/id[/file][@revision] (a gist has no branches or tags, so a revision
is the full 40-character sha), an https URL, or file:<path> — a local file read
from disk with no network, stored by its absolute path. Without --as a github
source takes its repository name and a gist gist-<id>; https and file sources
need --as. A github source without a ref is pinned to the repository's latest
semver tag, or to the commit behind HEAD when it has none; @HEAD follows the
branch. An https source without a ref stays unpinned. A fetch refuses to
connect to loopback, link-local, CGNAT and private addresses; --allow-private
allows them.

After the plan is applied the command prints what the remote connects, the
profiles it brings, the hosts it newly contacts, the keys that can change what
runs and the variables it needs from you. Confirmation is asked only for a new
host or a dangerous key: in a terminal with a question, outside it refused
unless --yes. --dry-run prints the plan and writes nothing.`,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 {
				if len(args) == 0 && en.remoteAs != "" {
					register := &apperr.Command{Verb: "remote add", Args: []string{"<source>", "--as", "<name>"}}
					return apperr.New(apperr.Usage, "--as names the record for a source").WithHint(apperr.Hint{Run: register})
				}
				return apperr.New(apperr.Usage, "remote add takes one source")
			}
			ws := en.wsOf(cmd)
			opts, err := en.pullOptions(ws, false)
			if err != nil {
				return err
			}
			opts.NoPrefix = en.remoteNoPrefix
			opts.Force = en.pullForce
			opts.AllowPrivate = en.pullAllowPrivate
			opts.DryRun = en.remoteDryRun
			name, err := app.AddName(args[0], en.remoteAs, opts.View.Records())
			if err != nil {
				return err
			}
			guard := &app.AddGuard{Yes: en.remoteYes}
			if en.interactive() && !en.remoteYes && !en.remoteDryRun {
				guard.Ask = en.uiConfirm
			}
			opts.Guard = guard
			summary, err := app.Pull(args[0], name, opts)
			if err != nil {
				return err
			}
			if summary == "" {
				return aborted(cmd.OutOrStdout())
			}
			_, err = fmt.Fprint(cmd.OutOrStdout(), summary)
			return err
		},
	}
}

// newRemoteListCmd lists the registry. A plain listing never touches the
// network; --refresh compares each record with its source.
func (en *cli) newRemoteListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list [--refresh]",
		Short: "List registered remotes and their freshness",
		Long: `List every record the merged view declares, with its source, the pin it
carries, and the freshness of its stored content. The listing reads saved
state only and never fetches.

--refresh asks each source whether something newer exists — the tag list for a
tag-pinned github record, the default branch's commit for an unpinned one or one
pinned to a commit — and marks the record update available. A pin and the
freshness it names are independent: a record on HEAD can be up to date.`,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			ws := en.wsOf(cmd)
			if ws.Local || ws.Global {
				return apperr.New(apperr.Usage, "remote list reads the merged view; -g/--local select the layer a registration writes")
			}
			if len(args) > 0 {
				return apperr.New(apperr.Usage, "remote list takes no arguments")
			}
			view, err := app.LoadStack(ws.Opts)
			if err != nil {
				return err
			}
			rows := app.RemoteStatuses(view)
			if en.remoteRefresh {
				rows = app.RefreshRemoteStatuses(rows, en.remoteLookups())
			}
			return en.printRemoteStatuses(ws, cmd.OutOrStdout(), rows)
		},
	}
}

// remoteLookups builds the refresh seams: tests inject them, otherwise the
// default fetcher asked the way --allow-private allows.
func (en *cli) remoteLookups() app.RemoteLookups {
	tags, head := en.pullTags, en.pullHeadCommit
	if tags == nil || head == nil {
		f := fetch.DefaultFetcher()
		f.AllowPrivate = en.pullAllowPrivate
		if tags == nil {
			tags = f.Tags
		}
		if head == nil {
			head = f.HeadCommit
		}
	}
	return app.RemoteLookups{Tags: tags, HeadCommit: head}
}

// newRemoteUpdateCmd re-fetches records: every record when none is named.
func (en *cli) newRemoteUpdateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "update [name…]",
		Short: "Fetch registered remotes again",
		Long: `Fetch the named records again, or every registered record when none is
named. The record is not rewritten: an update refreshes content, while the
source and the pull mode stay whatever the config declares. A record whose
stored content the sidecar says came from another source is a takeover when
patch profiles sit under its prefix and is confirmed first; --force accepts it
without asking. --dry-run prints the plan and writes nothing.

The pull command is an alias of remote update.`,
		Args:              cobra.ArbitraryArgs,
		SilenceUsage:      true,
		SilenceErrors:     true,
		ValidArgsFunction: en.completePull,
		RunE: func(cmd *cobra.Command, args []string) error {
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

// newRemoteDiffCmd shows the plan updating one record would apply.
func (en *cli) newRemoteDiffCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "diff <name>",
		Short: "Show the plan for a registered remote without applying it",
		Long: `Build the plan an update of the named record would apply and print it:
which sources would be fetched, kept or swept, the profiles each fetch brings
and the hosts first contacted. Nothing is written.`,
		SilenceUsage:      true,
		SilenceErrors:     true,
		ValidArgsFunction: en.completePull,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 {
				return apperr.New(apperr.Usage, "remote diff takes one remote name")
			}
			ws := en.wsOf(cmd)
			opts, err := en.pullOptions(ws, false)
			if err != nil {
				return err
			}
			opts.AllowPrivate = en.pullAllowPrivate
			summary, err := app.Diff(args[0], opts)
			if err != nil {
				return err
			}
			_, err = fmt.Fprint(cmd.OutOrStdout(), summary)
			return err
		},
	}
}

// newRemoteRmCmd removes a record declaration and, when no layer still
// declares it, its stored content.
func (en *cli) newRemoteRmCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "rm <name>",
		Short: "Remove a remote record and its stored content",
		Long: `Remove one declaration of the named record. Without a layer flag the
closest declaration goes — the local one when it exists — and -g/--local target
an explicit layer instead. Stored content is deleted only when no visible layer
still declares the record; a surviving declaration and its source are named.
User-layer profiles under the prefix lose the keys they inherited.`,
		SilenceUsage:      true,
		SilenceErrors:     true,
		ValidArgsFunction: en.completePull,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 {
				return apperr.New(apperr.Usage, "remote rm takes one remote name")
			}
			ws := en.wsOf(cmd)
			opts, err := en.pullOptions(ws, true)
			if err != nil {
				return err
			}
			opts.LayerPinned = ws.Local || ws.Global
			opts.OtherHidden = ws.NoLocal
			summary, err := app.PullRemove(args[0], opts)
			if err != nil {
				return err
			}
			_, err = fmt.Fprint(cmd.OutOrStdout(), summary)
			return err
		},
	}
}

// newRemotePinCmd pins a record to a ref, or to the downloaded commit when no
// ref is named.
func (en *cli) newRemotePinCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "pin <name> [ref]",
		Short: "Pin a remote record to a commit or ref",
		Long: `Change the ref a registered record is pinned to. Without a ref the record
is pinned to the commit its sidecar records as downloaded, and the sidecar is
read as that pinned source so the next update finds nothing to fetch. With a
ref the record points at it and the next update fetches it.

The layer selection is the same as for remote rm: the closest declaration by
default, or the explicit layer with -g/--local.`,
		SilenceUsage:      true,
		SilenceErrors:     true,
		ValidArgsFunction: en.completePull,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) < 1 || len(args) > 2 {
				return apperr.New(apperr.Usage, "remote pin takes a remote name and an optional ref")
			}
			ws := en.wsOf(cmd)
			opts, err := en.pullOptions(ws, true)
			if err != nil {
				return err
			}
			opts.LayerPinned = ws.Local || ws.Global
			opts.OtherHidden = ws.NoLocal
			ref := ""
			if len(args) == 2 {
				ref = args[1]
			}
			summary, err := app.Pin(args[0], ref, opts)
			if err != nil {
				return err
			}
			_, err = fmt.Fprint(cmd.OutOrStdout(), summary)
			return err
		},
	}
}

// validateRemoteNames refuses an argument that cannot be a record name at
// all: a slash path still reaches the app, which explains that nested records
// are fetched with the record that declares them.
func validateRemoteNames(args []string) error {
	for _, arg := range args {
		if !config.ValidRecordName(arg) && !strings.Contains(arg, "/") {
			return apperr.New(apperr.Usage, fmt.Sprintf("%q is not a registered remote name", arg))
		}
	}
	return nil
}

// runRemoteUpdate is the update path remote update and the pull alias share:
// render what the run reported, show the empty-registry hint when there is no
// record at all, or say the run was aborted when a confirmation was declined.
func (en *cli) runRemoteUpdate(cmd *cobra.Command, ws *workspace.Workspace, opts app.PullOptions, args []string) error {
	summary, err := app.PullUpdateMany(args, opts)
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
}

func (en *cli) initRemotecmd() {
	en.remoteAddCmd.Flags().StringVar(&en.remoteAs, "as", "", "record name for the source being registered")
	en.remoteAddCmd.Flags().BoolVar(&en.remoteNoPrefix, "no-prefix", false, "store the remote's profiles under their bare upstream names")
	en.remoteAddCmd.Flags().BoolVar(&en.remoteYes, "yes", false, "accept a new host or a key that can change what runs without asking")
	en.remoteAddCmd.Flags().BoolVar(&en.remoteDryRun, "dry-run", false, "print the plan without writing anything")
	en.remoteAddCmd.Flags().BoolVar(&en.pullForce, "force", false, "accept a takeover of existing profiles without confirming")
	en.remoteAddCmd.Flags().BoolVar(&en.pullAllowPrivate, "allow-private", false, "allow connections to loopback, link-local, private and CGNAT addresses")
	en.remoteListCmd.Flags().BoolVar(&en.remoteRefresh, "refresh", false, "compare each record with its source and mark updates available")
	en.remoteListCmd.Flags().BoolVar(&en.pullAllowPrivate, "allow-private", false, "allow refresh connections to loopback, link-local, private and CGNAT addresses")
	en.remoteUpdateCmd.Flags().BoolVar(&en.pullForce, "force", false, "accept a takeover of existing profiles without confirming")
	en.remoteUpdateCmd.Flags().BoolVar(&en.remoteUpdateDryRun, "dry-run", false, "print the plan without writing anything")
	en.remoteUpdateCmd.Flags().BoolVar(&en.pullAllowPrivate, "allow-private", false, "allow connections to loopback, link-local, private and CGNAT addresses")
	en.remoteDiffCmd.Flags().BoolVar(&en.pullAllowPrivate, "allow-private", false, "allow connections to loopback, link-local, private and CGNAT addresses")
}
