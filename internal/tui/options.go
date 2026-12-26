package tui

import (
	"slices"

	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/ui"
)

// seedOptions returns the picker options with one row appended for every seed
// value the picker does not offer — a parent living in the other layer, or one
// that no longer exists — so the chain keeps it visible and confirming never
// silently drops it.
func seedOptions(seed config.Extends, opts []ui.Option) []ui.Option {
	offered := make(map[string]bool, len(opts))
	for _, o := range opts {
		offered[o.Value] = true
	}
	out := slices.Clone(opts)
	for _, v := range seed {
		if offered[v] {
			continue
		}
		offered[v] = true
		out = append(out, ui.Option{Value: v, Label: v + " (external)", Dim: true})
	}
	return out
}
