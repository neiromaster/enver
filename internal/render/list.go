package render

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/config"
)

// List writes the text listing of view: one row per profile in name order,
// the default marked with a star, and the extends chain and variable counts
// beside it.
func List(w io.Writer, view config.StackView) error {
	names := view.ProfileNames()
	if len(names) == 0 {
		// A listing is not a refusal, so the sentence stands without the
		// word hint.
		Fprintln(w, "(no profiles defined)")
		Fprintln(w, "")
		Fprintln(w, app.FirstRunStep().Text)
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
	_, err := fmt.Fprintln(w, "\n* = default")
	return err
}

// listJSON is the machine-readable shape of the JSON listing of profiles.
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

// ListJSON writes the machine-readable listing of view. A profile whose
// extends chain cannot resolve fails the listing: a consumer needs to know the
// profile is broken, not read a silently degraded count.
func ListJSON(w io.Writer, view config.StackView) error {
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
