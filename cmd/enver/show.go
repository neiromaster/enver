package main

import (
	"fmt"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/render"
	"github.com/spf13/cobra"
)

func (en *cli) newShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "show [profiles...]",
		Short:             "Preview a profile's resolved environment (masked)",
		Args:              cobra.ArbitraryArgs,
		ValidArgsFunction: en.completeProfile,
		RunE: func(cmd *cobra.Command, args []string) error {
			ws := en.wsOf(cmd)
			switch en.showFormat {
			case "text", "json":
			default:
				return apperr.New(apperr.Usage, fmt.Sprintf("unsupported show format %q (use text or json)", en.showFormat))
			}
			if en.showKeysOnly && en.showFormat == "json" {
				return apperr.New(apperr.Usage, "--keys-only cannot be combined with --format json")
			}
			opts := ws.Opts
			// Remote ciphertext is the one value a key holder may legitimately not
			// read either way: both formats report it per key, and JSON keeps it out
			// of env entirely. No key at all is a refusal in both: a marked value
			// that cannot be read is not a profile to show, in text or for a machine.
			opts.TolerateRemoteWrongKey = true
			if en.showFormat == "json" {
				opts.TrustAsk = nil // machine output never asks
			}
			p, r, err := app.ResolveProfiles(opts, args)
			if err != nil {
				return err
			}
			// The key filter narrows the listing before anything prints, so an
			// unknown key is refused with nothing on stdout, and the plaintext
			// warning below counts the keys the listing actually shows.
			listing, err := render.Select(render.EnvListing{
				Profile:       p,
				Chain:         r.Chain,
				Env:           r.Env,
				Sources:       r.Sources,
				Unsets:        r.Unsets,
				Marked:        r.Marked,
				Encrypted:     r.Encrypted,
				Undecryptable: r.Undecryptable,
				Requires:      r.Requires,
			}, en.showOnly)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if en.showFormat == "json" {
				return render.EnvJSON(out, listing, render.EnvOptions{File: ws.File != "", Unmasked: en.showNoMask})
			}
			if err := render.Env(out, listing, render.EnvOptions{File: ws.File != "", Unmasked: en.showNoMask, Color: en.colorEnabled(out), KeysOnly: en.showKeysOnly}); err != nil {
				return err
			}
			if !en.showKeysOnly {
				if hint := encryptHint(listing.Marked, listing.Encrypted, listing.Sources, keyAvailable(ws), en.hintSession()); hint.Text != "" {
					en.showHint(hint)
				}
			}
			return nil
		},
	}
}

// showHint prints the warning about the marked values that were shown. It is
// a warning, not a refusal: no name of the program in front of it, and its
// next step is spelled the way every next step is.
func (en *cli) showHint(warning config.Warning) {
	render.Warning(en.errorOut, warning.Text, en.hintSession(), &warning.Hint)
}

func (en *cli) newExportCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "export [profiles...]",
		Short:             "Print `export K=V` for a profile (unmasked, for eval)",
		Args:              cobra.ArbitraryArgs,
		ValidArgsFunction: en.completeProfile,
		RunE: func(cmd *cobra.Command, args []string) error {
			ws := en.wsOf(cmd)
			opts := ws.Opts
			opts.TrustAsk = nil // output meant for eval never asks
			_, r, err := app.ResolveProfiles(opts, args)
			if err != nil {
				return err
			}
			switch en.exportFormat {
			case "bash", "fish", "powershell":
			default:
				return apperr.New(apperr.Usage, fmt.Sprintf("unsupported export format %q (use bash, fish, or powershell)", en.exportFormat))
			}
			if err := app.CheckRequires(r, opts); err != nil {
				return err
			}
			return render.Export(cmd.OutOrStdout(), r.Env, en.exportFormat)
		},
	}
}

func (en *cli) initShow() {
	en.showCmd.Flags().BoolVar(&en.showNoMask, "no-mask", false, "show full secret values")
	en.showCmd.Flags().StringVar(&en.showFormat, "format", "text", "output format: text or json")
	en.showCmd.Flags().StringArrayVarP(&en.showOnly, "only", "k", nil, "show only this key (repeatable)")
	en.showCmd.Flags().BoolVar(&en.showKeysOnly, "keys-only", false, "print only the key names")
	en.exportCmd.Flags().StringVar(&en.exportFormat, "format", "bash", "output format: bash, fish, or powershell")
	_ = en.showCmd.RegisterFlagCompletionFunc("format", func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		return []string{"text", "json"}, cobra.ShellCompDirectiveNoFileComp
	})
	_ = en.exportCmd.RegisterFlagCompletionFunc("format", func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		return []string{"bash", "fish", "powershell"}, cobra.ShellCompDirectiveNoFileComp
	})
}
