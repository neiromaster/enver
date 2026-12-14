package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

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
	names := view.ProfileNames()
	if len(names) == 0 {
		// A listing is not a refusal, so the sentence stands without the
		// word hint.
		render.Fprintln(w, "(no profiles defined)")
		render.Fprintln(w, "")
		render.Fprintln(w, app.FirstRunStep().Text)
		return nil
	}
	type listRow struct {
		marker, name, extends, vars string
	}
	rows := make([]listRow, 0, len(names))
	profWidth, extWidth := len("PROFILE"), len("EXTENDS")
	def := view.Default()
	for _, n := range names {
		parents := view.Parents(n)
		marker := " "
		if n == def {
			marker = "*"
		}
		extends := strings.Join(parents, ", ")
		if extends == "" {
			extends = "-"
		}
		own := view.OwnVars(n)
		varsCell := fmt.Sprintf("%d", own)
		if len(parents) > 0 {
			// Text degrades honestly: an unresolvable chain shows a marker
			// instead of blending in with parentless profiles. The JSON path
			// stays strict and errors instead.
			if r, err := view.Resolve([]string{n}); err == nil {
				varsCell = fmt.Sprintf("%d (→%d)", own, len(r.Env))
			} else {
				varsCell = fmt.Sprintf("%d (→?)", own)
			}
		}
		rows = append(rows, listRow{marker, n, extends, varsCell})
		profWidth = max(profWidth, len(n))
		extWidth = max(extWidth, len(extends))
	}

	format := fmt.Sprintf("%%-4s %%-%ds %%-%ds %%s\n", profWidth, extWidth)
	if _, err := fmt.Fprintf(w, format, "", "PROFILE", "EXTENDS", "VARS"); err != nil {
		return err
	}
	for _, r := range rows {
		if _, err := fmt.Fprintf(w, format, r.marker, r.name, r.extends, r.vars); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintln(w, "\n* = default")
	return err
}

// listJSON is the machine-readable shape of `enver list --format json`.
type listJSON struct {
	Profiles []listJSONEntry `json:"profiles"`
}

type listJSONEntry struct {
	Name     string   `json:"name"`
	Default  bool     `json:"default"`
	Extends  []string `json:"extends,omitempty"`
	Vars     int      `json:"vars"`
	Resolved int      `json:"resolved"`
}

func doListJSON(ws *workspace.Workspace, w io.Writer) error {
	opts := ws.Opts
	opts.TrustAsk = nil // machine output never asks
	view, err := app.LoadStack(opts)
	if err != nil {
		return err
	}
	names := view.ProfileNames()
	def := view.Default()
	out := listJSON{Profiles: make([]listJSONEntry, 0, len(names))}
	for _, n := range names {
		r, err := view.Resolve([]string{n})
		if err != nil {
			return err
		}
		out.Profiles = append(out.Profiles, listJSONEntry{
			Name:     n,
			Default:  n == def,
			Extends:  view.Parents(n),
			Vars:     view.OwnVars(n),
			Resolved: len(r.Env),
		})
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}
