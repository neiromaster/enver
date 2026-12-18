package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/store"
	"github.com/neiromaster/enver/internal/workspace"
	"github.com/spf13/cobra"
)

func (en *cli) newPublishCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "publish",
		Short: "Set, clear, or show the publish mark of a named config file",
		Long: `Manage the top-level publish: true mark of one named file.

  enver publish --file team.yaml             show whether the file is marked
  enver publish --file team.yaml --set       add or correct the mark
  enver publish --file team.yaml --clear     remove the mark

Only a file named with --file is a publishable unit: the global and local
configs are not. An existing file must be an enver config — one that carries
an enver section or the mark itself; --set on a file that does not exist
creates it with the mark and an empty profiles section.

--set validates the file as it would be with the mark applied, by the rules a
consumer's pull applies and by the same health checks enver validate runs.
Errors leave the file untouched; warnings do not block the write, and the
command prints the enver validate --file <file> line to re-check after they are
fixed. --clear does not validate. Comments, key order, and unrelated sections
stay as they are; only the top-level publish key is added, corrected, or
removed. A mark supplied through a top-level merge key, or by an anchor other
keys alias, cannot be rewritten in place and is refused.`,
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			ws := en.wsOf(cmd)
			if en.publishSet && en.publishClear {
				return apperr.New(apperr.Usage, "--set and --clear are mutually exclusive")
			}
			if ws.File == "" {
				return apperr.New(apperr.Usage, "publish requires --file <path>")
			}
			path := ws.File
			if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
				return en.runPublishMissing(cmd.OutOrStdout(), path)
			}
			switch {
			case en.publishClear:
				return runPublishClear(cmd.OutOrStdout(), path)
			case en.publishSet:
				return runPublishSet(ws, cmd.OutOrStdout(), path)
			}
			return runPublishShow(cmd.OutOrStdout(), path)
		},
	}
}

func (en *cli) initPublishcmd() {
	en.publishCmd.Flags().BoolVar(&en.publishSet, "set", false, "add or correct the publish: true mark")
	en.publishCmd.Flags().BoolVar(&en.publishClear, "clear", false, "remove the publish mark")
}

// newPublishFile is what --set writes when the file does not exist yet: the
// mark and an empty profiles section to fill in.
const newPublishFile = "publish: true\nprofiles: {}\n"

// runPublishMissing handles a file that does not exist: --set creates it
// marked, --clear has nothing to do, and showing the mark is an error.
func (en *cli) runPublishMissing(w io.Writer, path string) error {
	switch {
	case en.publishClear:
		_, err := fmt.Fprintf(w, "%s does not exist; nothing to clear\n", path)
		return err
	case en.publishSet:
		if err := store.Write(path, []byte(newPublishFile), store.Config); err != nil {
			return err
		}
		_, err := fmt.Fprintf(w, "✓ created %s with the publish mark; add profiles or remotes to it\n", path)
		return err
	}
	return apperr.New(apperr.Config, fmt.Sprintf("config file %s does not exist", path))
}

// runPublishShow prints the file's mark. PublishState classifies the file, so a
// foreign file is refused here as it is in both writers.
func runPublishShow(w io.Writer, path string) error {
	marked, err := config.PublishState(path)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "publish: %t\n", marked)
	return err
}

// runPublishClear removes the mark. The state call comes first for its
// classification: PublishCandidate would render a foreign file happily.
func runPublishClear(w io.Writer, path string) error {
	if _, err := config.PublishState(path); err != nil {
		return err
	}
	candidate, err := config.PublishCandidate(path, false)
	if err != nil {
		return err
	}
	if err := store.WriteIfChanged(path, candidate, store.Config); err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, "✓ publish mark cleared")
	return err
}

// runPublishSet marks the file after a soft check of the candidate bytes: the
// file is written only when the check reports no error, and warnings are
// followed by the validate line that re-checks them once they are fixed.
func runPublishSet(ws *workspace.Workspace, w io.Writer, path string) error {
	if _, err := config.PublishState(path); err != nil {
		return err
	}
	candidate, err := config.PublishCandidate(path, true)
	if err != nil {
		return err
	}
	verdict := checkFileVerdict(path, candidate, false, sessionOf(ws))
	warned := false
	for _, line := range verdict.lines {
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
		// A step of a warning is not a warning of its own.
		warned = warned || (strings.Contains(line, "warning:") && !strings.HasPrefix(line, "  hint: "))
	}
	if verdict.failed {
		return fmt.Errorf("the file was left unchanged; make sure it is intact and is a valid enver config")
	}
	if err := store.Write(path, candidate, store.Config); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(w, "✓ publish mark set"); err != nil {
		return err
	}
	if warned {
		_, err := fmt.Fprintf(w, "fix the warnings, then run: %s\n", hint(ws, "validate"))
		return err
	}
	return nil
}
