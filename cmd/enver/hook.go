package main

import (
	"fmt"
	"os"
	"slices"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/render"
	"github.com/spf13/cobra"
)

func (en *cli) newHookCmd() *cobra.Command {
	return &cobra.Command{
		Use:       "hook <shell>",
		Short:     "Print the shell hook function for bash, zsh, fish, or pwsh",
		Args:      cobra.ExactArgs(1),
		ValidArgs: render.HookShells,
		RunE: func(cmd *cobra.Command, args []string) error {
			shell := args[0]
			if !slices.Contains(render.HookShells, shell) {
				return apperr.New(apperr.Usage, fmt.Sprintf("unsupported shell %q: want bash, zsh, fish, or pwsh", shell))
			}
			exe, err := en.execPath()
			if err != nil {
				return err
			}
			return render.Hook(cmd.OutOrStdout(), exe, shell)
		},
	}
}

func (en *cli) newCurrentCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "current",
		Short: "Print the active profile label, or none",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			label := os.Getenv("ENVER_PROFILE")
			if label == "" {
				label = "none"
			}
			render.Fprintln(cmd.OutOrStdout(), label)
			return nil
		},
	}
}
