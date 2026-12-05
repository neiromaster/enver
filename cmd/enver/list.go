package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/envname"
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
				return fmt.Errorf("unsupported list format %q (use text or json)", en.listFormat)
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
	cfg, err := app.Load(ws.Opts)
	if err != nil {
		return err
	}
	names := cfg.ProfileNames()
	if len(names) == 0 {
		_, err := fmt.Fprintf(w, "(no profiles defined)\n\nCreate one with `%s` or `%s`\n", hint(ws, "add"), hint(ws, "import", "<file>", "<profile>"))
		return err
	}
	type listRow struct {
		marker, name, extends, vars string
	}
	rows := make([]listRow, 0, len(names))
	profWidth, extWidth := len("PROFILE"), len("EXTENDS")
	for _, n := range names {
		p := cfg.Profiles[n]
		marker := " "
		if n == cfg.Default {
			marker = "*"
		}
		extends := strings.Join(p.Extends, ", ")
		if extends == "" {
			extends = "-"
		}
		own := ownVars(p)
		varsCell := fmt.Sprintf("%d", own)
		if len(p.Extends) > 0 {
			// Text degrades honestly: an unresolvable chain shows a marker
			// instead of blending in with parentless profiles. The JSON path
			// stays strict and errors instead.
			if r, err := cfg.ResolveProfile(n); err == nil {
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

// ownVars counts the env keys the profile itself contributes after its own
// unset fence: a key the profile unsets never reaches the resolved env, and
// len(p.Env) would overstate the profile. An inherited unset does not fence a
// closer redefinition, so only the profile's own list matters. Matching goes
// through envname.MatchesAny for the same case rules resolution applies.
func ownVars(p config.Profile) int {
	n := 0
	for k := range p.Env {
		if !envname.MatchesAny(p.Unset, k) {
			n++
		}
	}
	return n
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
	cfg, err := app.Load(ws.Opts)
	if err != nil {
		return err
	}
	names := cfg.ProfileNames()
	out := listJSON{Profiles: make([]listJSONEntry, 0, len(names))}
	for _, n := range names {
		p := cfg.Profiles[n]
		r, err := cfg.ResolveProfile(n)
		if err != nil {
			return err
		}
		out.Profiles = append(out.Profiles, listJSONEntry{
			Name:     n,
			Default:  n == cfg.Default,
			Extends:  p.Extends,
			Vars:     ownVars(p),
			Resolved: len(r.Env),
		})
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}
