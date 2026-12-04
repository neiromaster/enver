package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/neiromaster/enver/internal/config"
	"github.com/spf13/cobra"
)

var (
	publishSet   bool
	publishClear bool
)

var publishCmd = &cobra.Command{
	Use:   "publish",
	Short: "Set, clear, or show the publish mark of a named config file",
	Long: `Manage the top-level publish: true mark of one named file.

  enver publish --file team.yaml             show whether the file is marked
  enver publish --file team.yaml --set       add or correct the mark
  enver publish --file team.yaml --clear     remove the mark

Only a file named with --file is a publishable unit: the global and local
configs are not. The file must already exist and be an enver config — one
that carries an enver section or the mark itself.

--set validates the file as it would be with the mark applied, by the rules a
consumer's pull applies and by the same health checks enver validate runs.
Errors leave the file untouched; warnings do not block the write, and the
command prints the enver validate --file <file> line to re-check after they are
fixed. --clear does not validate. Comments, key order, and unrelated sections
stay as they are; only the top-level publish key is added, corrected, or
removed. A mark supplied through a top-level merge key, or by an anchor other
keys alias, cannot be rewritten in place and is refused, as is a file holding
more than one YAML document: rewriting it would drop every document after the
first.`,
	Args:          cobra.NoArgs,
	SilenceUsage:  true,
	SilenceErrors: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		if publishSet && publishClear {
			return fmt.Errorf("--set and --clear are mutually exclusive")
		}
		if globalFlags.file == "" {
			return fmt.Errorf("publish requires --file <path>")
		}
		path := globalFlags.file
		switch {
		case publishClear:
			return runPublishClear(cmd.OutOrStdout(), path)
		case publishSet:
			return runPublishSet(cmd.OutOrStdout(), path)
		}
		return runPublishShow(cmd.OutOrStdout(), path)
	},
}

func init() {
	publishCmd.Flags().BoolVar(&publishSet, "set", false, "add or correct the publish: true mark")
	publishCmd.Flags().BoolVar(&publishClear, "clear", false, "remove the publish mark")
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
	if err := config.WriteFileIfChanged(path, candidate, 0o600); err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, "✓ publish mark cleared")
	return err
}

// runPublishSet marks the file after a soft check of the candidate bytes: the
// file is written only when the check reports no error, and warnings are
// followed by the validate line that re-checks them once they are fixed.
func runPublishSet(w io.Writer, path string) error {
	if _, err := config.PublishState(path); err != nil {
		return err
	}
	candidate, err := config.PublishCandidate(path, true)
	if err != nil {
		return err
	}
	verdict := checkFileVerdict(path, candidate, false)
	warned := false
	for _, line := range verdict.lines {
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
		warned = warned || strings.Contains(line, "warning:")
	}
	if verdict.failed {
		return fmt.Errorf("the file was left unchanged; make sure it is intact and is a valid enver config")
	}
	if err := config.WriteFileAtomic(path, candidate, 0o600); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(w, "✓ publish mark set"); err != nil {
		return err
	}
	if warned {
		_, err := fmt.Fprintf(w, "fix the warnings, then run: %s\n", config.HintCommand("validate"))
		return err
	}
	return nil
}
