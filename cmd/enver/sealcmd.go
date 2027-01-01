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

Use --file to read, edit, or validate the snapshot without the source config
or its pulled content. Values are copied without expanding expressions; they
are evaluated after profiles are composed; no key is needed to seal.

If restricted remote values remain, the snapshot uses sealed: 1 and lists
their keys under restricted in each profile. Those values still follow remote
trust rules. If no restricted values remain, seal writes an ordinary config.

  enver edit --file sealed.yaml build
  enver add --file sealed.yaml ci-build

Neither command needs another seal. Supply the key separately to read
ciphertext. Unlike a live remote, a snapshot read fails if ciphertext cannot
be decrypted. Patch unreadable remote values in the source before sealing.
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
