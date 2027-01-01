package config

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/envname"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/resolve"
	"github.com/neiromaster/enver/internal/yamldoc"
	"gopkg.in/yaml.v3"
)

// Seal renders the view as one self-contained config: the default when set,
// then every profile in name order as one copy that stands for all its copies
// — the parents in the order the copies give them, and each key's first
// mention from the top layer down, a value or an unset — so loading the
// document alone resolves every profile exactly as the view did. No remote, no
// publish mark, and no other top-level key survives. header lines open the
// document as a comment block. The same view and header always give the same
// bytes.
func Seal(view StackView, header []string) ([]byte, error) {
	root := &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode}}}
	body := root.Content[0]
	expected := Config{Default: view.Default(), Profiles: map[string]Profile{}}
	if d := view.Default(); d != "" {
		yamldoc.SetScalar(body, "default", d)
	}
	if names := view.ProfileNames(); len(names) > 0 {
		profiles := yamldoc.EnsureMapping(body, "profiles")
		for _, name := range names {
			p, err := sealedProfile(view, name)
			if err != nil {
				return nil, err
			}
			expected.Profiles[name] = p
			expected.Sealed = expected.Sealed || len(p.Restrictions) > 0
			if err := appendProfile(profiles, name, p); err != nil {
				return nil, err
			}
		}
	}
	if expected.Sealed {
		body.Content = append([]*yaml.Node{{Kind: yaml.ScalarNode, Tag: "!!str", Value: "sealed"}, {Kind: yaml.ScalarNode, Tag: "!!int", Value: "1"}}, body.Content...)
	}
	out, err := yaml.Marshal(root)
	if err != nil {
		return nil, err
	}

	var block strings.Builder
	for _, line := range header {
		// A header line is one comment line, and a source URL may carry a line break because a standalone load does not validate remotes.
		line = strings.ReplaceAll(strings.ReplaceAll(line, "\n", " "), "\r", " ")
		block.WriteString("# ")
		block.WriteString(line)
		block.WriteByte('\n')
	}
	out = append([]byte(block.String()), out...)
	doc, err := model.DecodeFile(out, "sealed output")
	if err != nil {
		return nil, err
	}
	if !reflect.DeepEqual(expected.Model(), doc) {
		return nil, fmt.Errorf("sealed output changed profile data")
	}
	snapshot := StackView{Stack: resolve.Stack{{Kind: resolve.File, Doc: doc}}}
	for _, name := range snapshot.ProfileNames() {
		if _, err := snapshot.Resolve([]string{name}); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// sealedProfile is name's one copy for a sealed document. A profile the view
// cannot resolve is refused: the sealed file would only carry the breakage.
// Check visible references now but defer substitution until composition.
func sealedProfile(view StackView, name string) (Profile, error) {
	r, err := view.Resolve([]string{name})
	if err != nil {
		return Profile{}, fmt.Errorf("sealing profile %q: %w", name, err)
	}
	if err := view.CheckRemoteKeys(r); err != nil {
		return Profile{}, fmt.Errorf("sealing profile %q: %w", name, err)
	}
	_, err = ExpandResolved(r, nil)
	if err != nil {
		return Profile{}, fmt.Errorf("sealing profile %q: %w", name, err)
	}
	p := profileFromModel(view.Stack.Flatten(model.ProfileName(name)))
	for k := range p.Env {
		if crypto.CheckReadable(p.Env[k]) != nil {
			return Profile{}, fmt.Errorf("sealing profile %q: unreadable ciphertext for %s", name, k)
		}
		src, _ := envname.Get(r.Sources, k)
		if source, remote := RemoteName(src.Layer); remote {
			if p.Restrictions == nil {
				p.Restrictions = map[string]model.Restriction{}
			}
			p.Restrictions[k] = model.ApprovedRestriction(source, k)
		}
	}
	if err := checkProfileEnvNames(name, p); err != nil {
		return Profile{}, err
	}
	return p, nil
}
