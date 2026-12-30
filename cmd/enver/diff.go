package main

import (
	"fmt"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/render"
	"github.com/spf13/cobra"
)

func (en *cli) newDiffCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "diff <a> <b>",
		Short:             "Show what differs between two resolved profiles (masked)",
		Args:              cobra.ExactArgs(2),
		ValidArgsFunction: en.completeProfile,
		RunE: func(cmd *cobra.Command, args []string) error {
			ws := en.wsOf(cmd)
			switch en.diffFormat {
			case "text", "json":
			default:
				return apperr.New(apperr.Usage, fmt.Sprintf("unsupported diff format %q (use text or json)", en.diffFormat))
			}
			opts := ws.Opts
			// Remote ciphertext is the one value a key holder may legitimately not
			// read: the diff reports it in place of the value, as show does, and
			// JSON never asks.
			opts.TolerateRemoteWrongKey = true
			if en.diffFormat == "json" {
				opts.TrustAsk = nil
			}
			a, err := diffListing(opts, args[0])
			if err != nil {
				return err
			}
			b, err := diffListing(opts, args[1])
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if en.diffFormat == "json" {
				return render.DiffJSON(out, a, b, render.EnvOptions{Unmasked: en.diffNoMask})
			}
			return render.Diff(out, a, b, render.EnvOptions{Unmasked: en.diffNoMask, Color: en.colorEnabled(out)})
		},
	}
}

// diffListing resolves one side of a diff: the same listing show renders,
// with its own chain, provenance and secret marks.
func diffListing(opts app.Options, profile string) (render.EnvListing, error) {
	p, r, err := app.ResolveProfiles(opts, []string{profile})
	if err != nil {
		return render.EnvListing{}, err
	}
	return render.EnvListing{
		Profile:       p,
		Chain:         r.Chain,
		Env:           r.Env,
		Sources:       r.Sources,
		Unsets:        r.Unsets,
		Marked:        r.Marked,
		Encrypted:     r.Encrypted,
		Derived:       r.Derived,
		Undecryptable: r.Undecryptable,
	}, nil
}

func (en *cli) initDiff() {
	en.diffCmd.Flags().StringVar(&en.diffFormat, "format", "text", "output format: text or json")
	en.diffCmd.Flags().BoolVar(&en.diffNoMask, "no-mask", false, "show full secret values")
	_ = en.diffCmd.RegisterFlagCompletionFunc("format", func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		return []string{"text", "json"}, cobra.ShellCompDirectiveNoFileComp
	})
}
