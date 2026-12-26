package main

import (
	"fmt"
	"io"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/render"
	"github.com/neiromaster/enver/internal/workspace"
	"github.com/spf13/cobra"
)

func (en *cli) newListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List profiles",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ws := en.wsOf(cmd)
			switch en.listFormat {
			case "text":
				return doList(ws, cmd.OutOrStdout())
			case "json":
				return doListJSON(ws, cmd.OutOrStdout())
			default:
				return apperr.New(apperr.Usage, fmt.Sprintf("unsupported list format %q (use text or json)", en.listFormat))
			}
		},
	}
}

func (en *cli) initList() {
	en.listCmd.Flags().StringVar(&en.listFormat, "format", "text", "output format: text or json")
	_ = en.listCmd.RegisterFlagCompletionFunc("format", func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		return []string{"text", "json"}, cobra.ShellCompDirectiveNoFileComp
	})
}

func doList(ws *workspace.Workspace, w io.Writer) error {
	view, err := app.LoadStack(ws.Opts)
	if err != nil {
		return err
	}
	return render.List(w, view)
}

func doListJSON(ws *workspace.Workspace, w io.Writer) error {
	opts := ws.Opts
	opts.TrustAsk = nil // machine output never asks
	view, err := app.LoadStack(opts)
	if err != nil {
		return err
	}
	return render.ListJSON(w, view)
}
