package app

import (
	"fmt"

	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/resolve"
)

// Upgraded is how many enc:v3 values one config file had rewritten.
type Upgraded struct {
	Path  string
	Count int
}

// Upgrade rewrites the enc:v3 values of every user config the view loads —
// the global config and a trusted ./.enver.yaml, or the --file file — as
// enc:v4, in profile only when it is non-empty. The key, salt, and KDF
// parameters stay, so passphrase recovery keeps working. Remote content is
// left alone: it is not the user's to rewrite. A named profile no user config
// defines is an error.
func Upgrade(opts Options, profile string) ([]Upgraded, error) {
	quiet := opts
	quiet.Warn = nil
	view, err := LoadStack(quiet)
	if err != nil {
		return nil, err
	}
	var layers []resolve.Layer
	for _, l := range view.Stack {
		if l.Kind == resolve.Remote || l.Path == "" {
			continue
		}
		if profile != "" {
			if _, ok := l.Doc.Profiles[model.ProfileName(profile)]; !ok {
				continue
			}
		}
		layers = append(layers, l)
	}
	if profile != "" && len(layers) == 0 {
		return nil, fmt.Errorf("profile %q not found in your configs", profile)
	}
	if !hasLegacy(layers, profile) {
		return nil, nil
	}
	key, _, err := ResolveKeyOrPrompt(opts, func() ([]byte, crypto.Argon2Params, crypto.Sample, error) {
		var scan crypto.SaltScan
		for _, l := range layers {
			for _, p := range l.Doc.Profiles {
				for k, e := range p.Env.All() {
					if err := scan.Add(k, e.Value); err != nil {
						return nil, crypto.Argon2Params{}, crypto.Sample{}, err
					}
				}
			}
		}
		salt, params, sample := scan.Result()
		return salt, params, sample, nil
	})
	if err != nil {
		return nil, err
	}
	var out []Upgraded
	for _, l := range layers {
		n, err := config.UpgradeFile(l.Path, key, profile)
		if err != nil {
			return out, err
		}
		if n > 0 {
			out = append(out, Upgraded{Path: l.Path, Count: n})
		}
	}
	return out, nil
}

// hasLegacy reports whether any of layers holds an enc:v3 value in profile
// (in any profile when it is empty), so an upgrade with nothing to do never
// asks for a key.
func hasLegacy(layers []resolve.Layer, profile string) bool {
	for _, l := range layers {
		for name, p := range l.Doc.Profiles {
			if profile != "" && string(name) != profile {
				continue
			}
			for _, e := range p.Env.All() {
				if crypto.IsLegacy(e.Value) {
					return true
				}
			}
		}
	}
	return false
}
