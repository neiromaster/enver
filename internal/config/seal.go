package config

import (
	"fmt"
	"strings"

	"github.com/neiromaster/enver/internal/envname"
	"github.com/neiromaster/enver/internal/model"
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

// sealedProfile is name's one copy for a sealed document. A profile the view
// cannot resolve is refused: the sealed file would only carry the breakage.
func sealedProfile(view StackView, name string) (Profile, error) {
	if _, err := view.Resolve([]string{name}); err != nil {
		return Profile{}, fmt.Errorf("sealing profile %q: %w", name, err)
	}
	p := profileFromModel(view.Stack.Flatten(model.ProfileName(name)))
	if err := checkProfileEnvNames(name, p); err != nil {
		return Profile{}, err
	}
	return p, nil
}
