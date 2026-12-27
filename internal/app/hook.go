package app

import (
	"strings"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
)

// ResolveHookUse is the read side of the shell hook's use action: load the
// layer stack, fall back to the default profile for an empty list, resolve
// the composition. A missing default is refused with the one command that
// sets it, worded for a shell function that evaluates the output.
func ResolveHookUse(opts Options, profiles []string) (string, config.Resolved, error) {
	view, err := LoadStack(opts)
	if err != nil {
		return "", config.Resolved{}, err
	}
	if len(view.ProfileNames()) == 0 && len(view.Records()) == 0 {
		return "", config.Resolved{}, NoProfilesError()
	}
	if len(profiles) == 0 {
		def := view.Default()
		if def == "" {
			return "", config.Resolved{}, apperr.New(apperr.Config, "no default profile").WithHint(apperr.Hint{Run: &apperr.Command{Verb: "default", Args: []string{"<profile>"}}})
		}
		profiles = []string{def}
	}
	r, err := ResolveView(view, profiles, opts)
	return strings.Join(profiles, "+"), r, err
}
