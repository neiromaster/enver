package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/render"
	"github.com/neiromaster/enver/internal/store"
	"github.com/neiromaster/enver/internal/workspace"
	"github.com/spf13/cobra"
)

func (en *cli) newPublishCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "publish",
		Short: "Create a file to publish, and set, clear, or show its publish mark",
		Long: `Manage the top-level publish: true mark of one named file, and start a
new publishable file.

  enver publish init                         create a starter enver.yaml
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
keys alias, cannot be rewritten in place and is refused.

publish init writes a new enver.yaml — or the file --file names — with the
mark, an example profile carrying a description and a required secret, and
the README snippet with a badge and the install command. It refuses to
overwrite a file that exists.`,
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
	cmd.AddCommand(en.newPublishInitCmd())
	return cmd
}

func (en *cli) initPublishcmd() {
	en.publishCmd.Flags().BoolVar(&en.publishSet, "set", false, "add or correct the publish: true mark")
	en.publishCmd.Flags().BoolVar(&en.publishClear, "clear", false, "remove the publish mark")
}

// publishInitFile is the file publish init writes when --file names none.
const publishInitFile = "enver.yaml"

// publishInitContent is the starter file: marked for publication, with one
// example profile whose requirements and description show the shape an author
// fills in. It passes validate --strict as written.
const publishInitContent = `# A config file meant to be published: consumers add it with
#   enver remote add github:OWNER/REPO
# and supply the variables listed under requires.
publish: true

profiles:
  example:
    description: Example profile; replace it with your own
    requires: [~EXAMPLE_API_KEY]
    env:
      EXAMPLE_BASE_URL: https://api.example.com
`

// publishInitReadme is the README section an author pastes into the config
// repository: a badge, the install command, and the command that adds the
// repository as a remote.
const publishInitReadme = `[![enver config](https://img.shields.io/badge/enver-config-blue)](https://github.com/neiromaster/enver)

` + "```sh" + `
curl -fsSL https://raw.githubusercontent.com/neiromaster/enver/main/scripts/install.sh | bash
enver remote add github:OWNER/REPO
` + "```" + `

On Windows (PowerShell):

` + "```powershell" + `
irm https://raw.githubusercontent.com/neiromaster/enver/main/scripts/install.ps1 | iex
enver remote add github:OWNER/REPO
` + "```"

// newPublishInitCmd writes the starter file. The target is --file when given
// and enver.yaml in the current directory otherwise; a path that already
// exists is refused rather than overwritten, so a second run cannot lose the
// author's edits.
func (en *cli) newPublishInitCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "Create a starter config file marked for publication",
		Long: `Write a new enver.yaml — or the file --file names — marked publish: true,
with one example profile carrying a description and a required secret. The
command also prints the README section to paste into the config repository:
a badge, the install command, and the command that adds the repository as a
remote — replace OWNER/REPO with the repository's owner and name.

An existing file is never overwritten: init refuses with exit code 1 and
leaves the file as it is.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ws := en.wsOf(cmd)
			path := ws.File
			if path == "" {
				path = publishInitFile
			}
			return runPublishInit(ws, cmd.OutOrStdout(), path)
		},
	}
}

// runPublishInit creates the starter file at path unless something is already
// there, then prints the README section and the next steps: the strict check
// and the local rehearsal, the file added as a file: source from where the
// run started.
func runPublishInit(ws *workspace.Workspace, w io.Writer, path string) error {
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("%s already exists; not overwriting it", path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := store.Write(path, []byte(publishInitContent), store.Config); err != nil {
		return err
	}
	sess := render.Session{Chdir: ws.Chdir}
	check := render.Command(&apperr.Command{Verb: "validate", Args: []string{"--strict", render.Word(path)}}, sess)
	rehearse := render.Command(&apperr.Command{Verb: "remote add", Args: []string{render.Word(fileSource(path)), "--as", "test"}}, sess)
	_, err := fmt.Fprintf(w, "✓ created %s\n\nREADME snippet — replace OWNER/REPO with your repository:\n\n%s\n\nnext:\n  %s\n  %s\n",
		path, publishInitReadme, check, rehearse)
	return err
}

// fileSource spells path as a file: source. A bare relative name is anchored
// to the current directory so the source reads as a path, not a scheme word.
func fileSource(path string) string {
	if filepath.IsAbs(path) || strings.HasPrefix(path, ".") || strings.HasPrefix(path, string(filepath.Separator)) {
		return "file:" + path
	}
	return "file:./" + path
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
	for _, line := range verdict.lines {
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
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
	if verdict.warned {
		_, err := fmt.Fprintf(w, "fix the warnings, then run: %s\n", hint(ws, "validate"))
		return err
	}
	return nil
}
