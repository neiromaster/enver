package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/dotenv"
	"github.com/neiromaster/enver/internal/store"
	"github.com/neiromaster/enver/internal/ui"
	"github.com/neiromaster/enver/internal/workspace"
	"github.com/spf13/cobra"
)

// confirmFunc mirrors ui.Confirm so the overwrite prompt can be stubbed in tests.
type confirmFunc func(string, bool) (bool, error)

func (en *cli) newDotenvCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "dotenv [profiles...]",
		Short:             "Export a profile to a .env file (with comments)",
		Args:              cobra.ArbitraryArgs,
		SilenceUsage:      true,
		SilenceErrors:     true,
		ValidArgsFunction: en.completeProfile,
		RunE: func(cmd *cobra.Command, args []string) error {
			ws := en.wsOf(cmd)
			return runDotenv(ws, cmd.OutOrStdout(), args, en.dotenvOut, en.dotenvNoHeader, en.dotenvForce, ui.Confirm)
		},
	}
}

func (en *cli) initDotenvcmd() {
	en.dotenvCmd.Flags().StringVarP(&en.dotenvOut, "out", "o", "", "write to <file> instead of stdout")
	en.dotenvCmd.Flags().BoolVar(&en.dotenvNoHeader, "no-header", false, "omit the generated-by header")
	en.dotenvCmd.Flags().BoolVar(&en.dotenvForce, "force", false, "overwrite --out target without prompting")
}

// runDotenv resolves the profile composition, formats it as a .env document,
// and writes the result to stdout (outPath == "") or to outPath. confirm is
// consulted only when outPath exists and force is false. A comment-resolution
// error is non-fatal: the file is still produced, with fewer or no comments.
func runDotenv(ws *workspace.Workspace, stdout io.Writer, profiles []string, outPath string, noHeader, force bool, confirm confirmFunc) error {
	resolveOpts := ws.Opts
	resolveOpts.TrustAsk = nil  // file output for machines never asks
	resolveOpts.NoExpand = true // dotenv emits raw templates, not expanded values
	label, r, err := app.ResolveProfiles(resolveOpts, profiles)
	if err != nil {
		return err
	}
	if err := app.CheckRequires(r, resolveOpts); err != nil {
		return err
	}

	attribution := make(map[string]string, len(r.Unsets))
	for k, s := range r.Unsets {
		attribution[k] = s.Profile
	}
	out := dotenv.Format(r.Env, r.Comments, attribution, dotenv.Options{Header: !noHeader, Profile: label, Chain: r.Chain})

	if outPath == "" {
		_, err = stdout.Write(out)
		return err
	}
	return writeDotenvFile(stdout, outPath, out, force, confirm, len(r.Env), len(r.Unsets))
}

// writeDotenvFile writes content to path with mode 0600 (it holds decrypted
// secrets). If path already exists and force is false, the caller is prompted via
// confirm; a declined prompt prints "aborted" and returns nil, while a failed
// prompt (e.g. non-interactive shell) errors with a --force hint. On success, a
// one-line plaintext confirmation is written to stdout, counting the live vars
// plus the unset rows the document carries.
func writeDotenvFile(stdout io.Writer, path string, content []byte, force bool, confirm confirmFunc, n, nUnset int) error {
	if !force {
		if _, err := os.Stat(path); err == nil {
			ok, cerr := confirm(fmt.Sprintf("Overwrite %s?", path), false)
			if cerr != nil {
				return fmt.Errorf("output file %q exists; pass --force to overwrite", path)
			}
			if !ok {
				return aborted(stdout)
			}
		}
	}
	// The export holds decrypted values: secret, so never readable by others.
	if err := store.Write(path, content, store.Secret); err != nil {
		return err
	}
	count := fmt.Sprintf("%d vars", n)
	if nUnset > 0 {
		count += fmt.Sprintf(", %d unset", nUnset)
	}
	if _, err := fmt.Fprintf(stdout, "✓ wrote %s (%s) — secrets stored in plaintext.\n", filepath.Base(path), count); err != nil {
		return err
	}
	return nil
}
