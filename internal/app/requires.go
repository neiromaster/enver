package app

import (
	"fmt"
	"os"
	"strings"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/envname"
)

// CheckRequires refuses a resolved composition whose requires: names variables
// neither the resolved env nor the process environment supplies: the process
// environment closes a requirement silently, as the launched command would see
// it. A requirement expected to be a secret that the config stores in plaintext
// without the secret mark is a warning; the run goes on.
func CheckRequires(r config.Resolved, opts Options) error {
	missing := r.UnmetRequires(func(k string) bool {
		_, ok := os.LookupEnv(k)
		return ok
	})
	if len(missing) > 0 {
		return unmetRequiresError(missing)
	}
	var warnings []config.Warning
	for _, req := range r.Requires {
		if !req.Secret || !envname.Has(r.Env, req.Name) || envname.Has(r.Encrypted, req.Name) {
			continue
		}
		if marked, _ := envname.Get(r.Marked, req.Name); marked {
			continue
		}
		warnings = append(warnings, config.Warning{
			Text: fmt.Sprintf("profile %q requires %s as a secret; it is stored in plaintext", req.Profile, req.Name),
		})
	}
	if len(warnings) > 0 && opts.Warn != nil {
		opts.Warn(warnings)
	}
	return nil
}

// unmetRequiresError states the missing variables grouped by the profile that
// requires them, in declaration order, with the two commands that set them as
// the next step.
func unmetRequiresError(missing []config.Requirement) error {
	var profiles []string
	names := map[string][]string{}
	for _, req := range missing {
		if _, seen := names[req.Profile]; !seen {
			profiles = append(profiles, req.Profile)
		}
		names[req.Profile] = append(names[req.Profile], req.Name)
	}
	parts := make([]string, len(profiles))
	for i, profile := range profiles {
		parts[i] = fmt.Sprintf("profile %q requires %s", profile, strings.Join(names[profile], ", "))
	}
	first := profiles[0]
	hint := fmt.Sprintf("enver edit %s, or enver import <file> %s", first, first)
	return apperr.New(apperr.Config, strings.Join(parts, "; ")).WithHint(apperr.Hint{Text: hint})
}
