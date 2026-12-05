package main

import (
	"github.com/neiromaster/enver/internal/app"
	"github.com/spf13/cobra"
)

func (en *cli) newXCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "x [profiles...] -- <command> [args...]",
		Short:             "Run a command with a profile's environment injected",
		Args:              cobra.ArbitraryArgs,
		SilenceUsage:      true,
		SilenceErrors:     true,
		ValidArgsFunction: en.completeProfile,
		RunE: func(cmd *cobra.Command, args []string) error {
			ws := en.wsOf(cmd)
			opts := ws.Opts
			opts.Name = "enver x"
			return app.Run(args, cmd.ArgsLenAtDash(), opts)
		},
	}
}
