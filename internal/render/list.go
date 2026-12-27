package render

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/config"
)

// maxExtendsWidth is the widest EXTENDS cell; a longer list of parents keeps
// the whole parents that fit and ends with an ellipsis.
const maxExtendsWidth = 40

// List writes the text listing of view: one row per profile in name order,
// the default marked with a star, with its extends list, the layers its copies
// come from, its own and total variable counts and its description.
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
	rows := make([][]string, 0, len(names))
	widths := []int{len("PROFILE"), len("EXTENDS"), len("LAYER"), len("OWN"), len("TOTAL")}
	def := view.Default()
	for _, n := range names {
		parents := view.Parents(n)
		marker := " "
		if n == def {
			marker = "*"
		}
		own := view.OwnVars(n)
		total := fmt.Sprintf("%d", own)
		if len(parents) > 0 {
			// Text degrades honestly: an unresolvable chain shows a marker
			// instead of blending in with parentless profiles. The JSON path
			// stays strict and errors instead.
			if r, err := view.Resolve([]string{n}); err == nil {
				total = fmt.Sprintf("%d", len(r.Env))
			} else {
				total = "?"
			}
		}
		cells := []string{
			Text(n),
			extendsCell(parents),
			Text(strings.Join(view.Layers(n), ", ")),
			fmt.Sprintf("%d", own),
			total,
		}
		for i := range widths {
			widths[i] = max(widths[i], len(cells[i]))
		}
		rows = append(rows, append([]string{marker}, append(cells, Text(view.Description(n)))...))
	}

	line := func(cells []string) string {
		var b strings.Builder
		fmt.Fprintf(&b, "%-3s  ", cells[0])
		for i := 0; i < len(widths); i++ {
			fmt.Fprintf(&b, "%-*s  ", widths[i], cells[i+1])
		}
		b.WriteString(cells[len(widths)+1])
		return strings.TrimRight(b.String(), " ")
	}
	if _, err := fmt.Fprintln(w, line(append([]string{""}, "PROFILE", "EXTENDS", "LAYER", "OWN", "TOTAL", "DESCRIPTION"))); err != nil {
		return err
	}
	for _, r := range rows {
		if _, err := fmt.Fprintln(w, line(r)); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintln(w, "\n* = default")
	return err
}

// extendsCell renders the parents of a profile for the EXTENDS column: "-"
// when there are none, the whole list when it fits, and otherwise as many
// whole parents as fit followed by an ellipsis — or a hard cut when the first
// parent alone is too long.
func extendsCell(parents []string) string {
	if len(parents) == 0 {
		return "-"
	}
	clean := make([]string, len(parents))
	for i, p := range parents {
		clean[i] = Text(p)
	}
	joined := strings.Join(clean, ", ")
	if len([]rune(joined)) <= maxExtendsWidth {
		return joined
	}
	for kept := len(clean) - 1; kept > 0; kept-- {
		if s := strings.Join(clean[:kept], ", ") + ", …"; len([]rune(s)) <= maxExtendsWidth {
			return s
		}
	}
	return cutRunes(clean[0], maxExtendsWidth)
}

// cutRunes shortens s to at most width runes, ending with an ellipsis.
func cutRunes(s string, width int) string {
	r := []rune(s)
	if len(r) <= width {
		return s
	}
	return string(r[:width-1]) + "…"
}

// listJSON is the machine-readable shape of the JSON listing of profiles.
type listJSON struct {
	Profiles []listJSONEntry `json:"profiles"`
}

type listJSONEntry struct {
	Name        string   `json:"name"`
	Default     bool     `json:"default"`
	Extends     []string `json:"extends,omitempty"`
	Layers      []string `json:"layers"`
	Description string   `json:"description,omitempty"`
	Vars        int      `json:"vars"`
	Resolved    int      `json:"resolved"`
	Requires    []string `json:"requires,omitempty"`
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
			Name:        n,
			Default:     n == def,
			Extends:     view.Parents(n),
			Layers:      view.Layers(n),
			Description: view.Description(n),
			Vars:        view.OwnVars(n),
			Resolved:    len(r.Env),
			Requires:    RequirementNames(r.Requires),
		})
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}
