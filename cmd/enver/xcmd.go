package main

import (
	"github.com/neiromaster/enver/internal/app"
	"github.com/spf13/cobra"
)

var xCmd = &cobra.Command{
	Use:               "x [profiles...] -- <command> [args...]",
	Short:             "Run a command with a profile's environment injected",
	Args:              cobra.ArbitraryArgs,
	SilenceUsage:      true,
	SilenceErrors:     true,
	ValidArgsFunction: completeProfile,
	RunE: func(cmd *cobra.Command, args []string) error {
		ws := wsOf(cmd)
		opts := ws.Opts
		opts.Name = "enver x"
		return app.Run(args, cmd.ArgsLenAtDash(), opts)
	},
}
