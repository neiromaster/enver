package config

import (
	"fmt"
	"slices"
	"strings"

	"github.com/neiromaster/enver/internal/envname"
	"github.com/neiromaster/enver/internal/yamldoc"
	"gopkg.in/yaml.v3"
)

// Seal renders cfg as one self-contained config: default when set, then every
// profile in name order with its merged extends, the unset list its own
// tombstones spell, and its own env without the fenced keys — so loading the
// document alone resolves every profile exactly as the view did. No remote, no
// publish mark, and no other top-level key survives. header lines open the
// document as a comment block. cfg is never mutated, and the same cfg and
// header always give the same bytes.
func Seal(cfg Config, header []string) ([]byte, error) {
	root := &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode}}}
	body := root.Content[0]
	if cfg.Default != "" {
		yamldoc.SetScalar(body, "default", cfg.Default)
	}
	if names := cfg.ProfileNames(); len(names) > 0 {
		profiles := yamldoc.EnsureMapping(body, "profiles")
		for _, name := range names {
			p, err := sealedProfile(cfg, name)
			if err != nil {
				return nil, err
			}
			keyMarks := make(map[string]bool, len(p.Env))
			for k := range p.Env {
				keyMarks[k], _ = envname.Get(p.Marked, k)
			}
			prof := &yaml.Node{Kind: yaml.MappingNode}
			writeProfileRelations(prof, p)
			writeProfileEnv(prof, p, keyMarks)
			profiles.Content = append(profiles.Content,
				&yaml.Node{Kind: yaml.ScalarNode, Value: name, Tag: "!!str"},
				prof,
			)
		}
	}
	out, err := yaml.Marshal(root)
	if err != nil {
		return nil, err
	}
	if len(header) == 0 {
		return out, nil
	}
	var block strings.Builder
	for _, line := range header {
		// A header line is one comment line, and a source URL may carry a line break because a standalone load does not validate remotes.
		line = strings.ReplaceAll(strings.ReplaceAll(line, "\n", " "), "\r", " ")
		block.WriteString("# ")
		block.WriteString(line)
		block.WriteByte('\n')
	}
	return append([]byte(block.String()), out...), nil
}

// sealedProfile is name's copy for a sealed document: the merged extends, the
// unset list its own tombstones spell, and the own env without the fenced keys.
// A fenced key takes its comment and mark with it, since the one layer a sealed
// file holds cannot carry both an entry and its fence — which is exactly what
// the merged copy of a profile is after a file patch fences a remote-defined key.
func sealedProfile(cfg Config, name string) (Profile, error) {
	p := cfg.Profiles[name]
	r, err := cfg.ResolveProfile(name)
	if err != nil {
		return Profile{}, fmt.Errorf("sealing profile %q: %w", name, err)
	}
	p.Carried = nil
	p.Unset = sealedUnset(r.Unsets, name)
	if len(p.Unset) > 0 {
		p.Env = unfenced(p.Env, p.Unset)
		p.Comments = unfenced(p.Comments, p.Unset)
		p.Marked = unfenced(p.Marked, p.Unset)
	}
	if err := checkProfileEnvNames(name, p); err != nil {
		return Profile{}, err
	}
	return p, nil
}

// sealedUnset lists the keys a sealed copy of name must fence: the profile's
// declared fences plus the carried fences that bite, minus the ones an own
// entry resurrects — exactly the keys whose tombstone the view attributes to
// name itself. Sorted.
func sealedUnset(unsets map[string]Source, name string) Unsets {
	var out Unsets
	for k, s := range unsets {
		if s.Profile == name {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// unfenced copies m without every key fence names; an emptied copy is nil.
func unfenced[V any](m map[string]V, fence []string) map[string]V {
	out := make(map[string]V, len(m))
	for k, v := range m {
		if !envname.MatchesAny(fence, k) {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
