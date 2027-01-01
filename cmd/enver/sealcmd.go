package main

import (
	"fmt"

	"github.com/neiromaster/enver/internal/app"
	"github.com/spf13/cobra"
)

func (en *cli) newSealCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "seal",
		Short: "Write a self-contained config for CI to read offline",
		Long: `Write one config file and the content pulled for it as a single
self-contained config, so CI reads it offline with no store beside it.
Profiles keep their descriptions, extends and requires, including secret marks.

  enver seal --file team.yaml -o sealed.yaml
  enver seal --file team.yaml -o sealed.yaml --force   overwrite

The sealed file is an ordinary config: it can be read, edited, and validated
with --file, and it needs no remotes or pulled content. Its provenance
collapses to one layer, and ciphertext a remote encrypted for its author
becomes a hard error instead of a per-key note, so patch such keys with
plaintext before sealing. Values are copied as they stand; no key is needed.
A record with no pulled content is refused — run enver pull --file first.
--force overwrites the target and discards hand edits in it. validate --strict
on the sealed file is the gate before committing it; it never decrypts, so
prove the ciphertext with one read command: enver show --file sealed.yaml
<profile>.`,
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			ws := en.wsOf(cmd)
			line, err := app.Seal(ws.Opts, en.sealOut, en.sealForce)
			if err != nil {
				return err
			}
			_, err = fmt.Fprint(cmd.OutOrStdout(), line)
			return err
		},
	}
}

func (en *cli) initSealcmd() {
	en.sealCmd.Flags().StringVarP(&en.sealOut, "out", "o", "", "file to write the sealed config to")
	en.sealCmd.Flags().BoolVar(&en.sealForce, "force", false, "overwrite the target, discarding its hand edits")
}
