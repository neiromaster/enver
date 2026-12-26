package config

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/neiromaster/enver/internal/envname"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/remote/source"
	"github.com/neiromaster/enver/internal/store"
	"github.com/neiromaster/enver/internal/yamldoc"
	"gopkg.in/yaml.v3"
)

// loadOrInitRoot reads the YAML document at path into a node tree, synthesising an
// empty mapping document when the file is missing or empty. It is the shared
// entry point for every node-tree access.
func loadOrInitRoot(path string) (*yaml.Node, error) {
	data, err := os.ReadFile(path)
	switch {
	case os.IsNotExist(err):
		return yamldoc.New().Root(), nil
	case err != nil:
		return nil, err
	}
	doc, err := yamldoc.Parse(path, data)
	if err != nil {
		return nil, err
	}
	return doc.Root(), nil
}

// saveRoot renders root and writes it to path through the common writer.
func saveRoot(path string, root *yaml.Node) error {
	out, err := yaml.Marshal(root)
	if err != nil {
		return err
	}
	return writeConfigFile(path, out, store.Config)
}

// WriteProfile replaces a profile's own env wholesale (keys absent from p.Env are
// deleted), sets extends when non-empty or clears it when empty, writes unset
// with the same wholesale rule (an empty Unsets clears the field), and sets or
// clears the top-level default. Each key's mark comes from p.Marked when that
// map is non-nil, and otherwise from the entry the file already holds (see
// writeMark). p.Comments[k] (non-empty) renders above that entry; a key with no
// comment is written with no comment. Creates the file (and parent dirs) if
// absent.
func WriteProfile(path, name string, p Profile, setDefault, clearDefault bool) error {
	if err := checkProfileEnvNames(name, p); err != nil {
		return err
	}
	root, err := loadOrInitRoot(path)
	if err != nil {
		return err
	}
	body := root.Content[0]

	prof := yamldoc.EnsureMapping(yamldoc.EnsureMapping(body, "profiles"), name)
	marks := newMarkResolver(root, name, p.Marked)
	writeProfileRelations(prof, p)

	keyMarks := make(map[string]bool, len(p.Env))
	if len(p.Env) > 0 {
		env := yamldoc.EnsureMapping(prof, "env")
		// Every mark is resolved against the entries still in place and the
		// chain as this write now declares it, so the relations go in first
		// and the env is replaced only after: clearing it earlier would erase
		// the only record of them.
		for k := range p.Env {
			keyMarks[k] = marks.writeMark(k, env)
		}
	}
	writeProfileEnv(prof, p, keyMarks)

	if setDefault {
		yamldoc.SetScalar(body, "default", name)
	}
	if clearDefault {
		yamldoc.RemoveKey(body, "default")
	}

	return saveRoot(path, root)
}

func writeProfileRelations(prof *yaml.Node, p Profile) {
	writeExtendsNode(prof, p.Extends)
	writeUnsetNode(prof, p.Unset)
}

func writeProfileEnv(prof *yaml.Node, p Profile, keyMarks map[string]bool) {
	switch {
	case len(p.Env) == 0:
		yamldoc.RemoveKey(prof, "env")
	default:
		env := yamldoc.EnsureMapping(prof, "env")
		keys := make([]string, 0, len(p.Env))
		for k := range p.Env {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		env.Content = nil
		for _, k := range keys {
			keyNode := &yaml.Node{Kind: yaml.ScalarNode, Value: envname.JoinMarked(k, keyMarks[k]), Tag: "!!str"}
			valNode := &yaml.Node{Kind: yaml.ScalarNode, Value: p.Env[k], Tag: "!!str"}
			if c := p.Comments[k]; c != "" {
				keyNode.HeadComment = c
			}
			env.Content = append(env.Content, keyNode, valNode)
		}
	}
}

// WriteDocument writes an edited config document to path: data must pass the
// decode a load gives a user file, and the write goes through the common
// writer, so a local file is written only while trusted and its new bytes
// are recorded as trusted once they land.
func WriteDocument(path string, data []byte) error {
	if _, err := model.Decode(data, path); err != nil {
		return err
	}
	return writeConfigFile(path, data, store.Config)
}

// WriteRemotes replaces the config file's remotes: section wholesale: records
// absent from remotes are removed, the rest are written in sorted name order,
// and every other section, comment, and key of the file is left as it stands. An
// empty map removes the section. The write goes through a temp file and a
// rename, so a pull that dies mid-write leaves the previous section.
//
// Every record is validated first, since the section is what a later pull acts
// on: a name a pull could never use, two names differing only in case (they name
// one file on a case-insensitive filesystem), a name reserved on Windows, or a
// source the resolver cannot read would otherwise land in the config and only
// fail on the next pull.
func WriteRemotes(path string, remotes map[string]RemoteRecord) error {
	if err := ValidateRemotes(remotes); err != nil {
		return err
	}
	root, err := loadOrInitRoot(path)
	if err != nil {
		return err
	}
	body := root.Content[0]
	if len(remotes) == 0 {
		yamldoc.RemoveKey(body, "remotes")
	} else {
		section := yamldoc.EnsureMapping(body, "remotes")
		section.Content = nil
		for _, name := range slices.Sorted(maps.Keys(remotes)) {
			section.Content = append(section.Content, remoteEntry(name, remotes[name])...)
		}
	}
	return saveRoot(path, root)
}

// ValidateRemotes rejects a record set the pull and load paths could not use,
// with every message naming the record it refuses. It is the write-side twin of
// the load checks, run before anything is written so a bad set leaves the config
// untouched.
func ValidateRemotes(remotes map[string]RemoteRecord) error {
	seen := make(map[string]string, len(remotes))
	for _, name := range slices.Sorted(maps.Keys(remotes)) {
		if !ValidRecordName(name) {
			return fmt.Errorf("remote name %q is not a valid record name (want [A-Za-z0-9][A-Za-z0-9_-]*)", name)
		}
		if reservedDeviceName(name) {
			return fmt.Errorf("remote name %q is a reserved Windows device name; a remote name becomes a file name", name)
		}
		folded := strings.ToLower(name)
		if other, ok := seen[folded]; ok {
			return fmt.Errorf("remote names %q and %q differ only in case; a remote name becomes a file name, and the filesystem may not tell them apart", other, name)
		}
		seen[folded] = name
		rec := remotes[name]
		if rec.URL == "" {
			return fmt.Errorf("remote %q: url is required", name)
		}
		if _, _, err := source.ResolveRecord(rec.URL, rec.Ref); err != nil {
			return fmt.Errorf("remote %q: %w", name, err)
		}
	}
	return nil
}

// reservedDeviceName reports a name Windows reserves for a device whatever
// directory it sits in, so a content file of that name cannot be created. The
// record-name rule forbids a dot, so the extension forms cannot occur.
func reservedDeviceName(name string) bool {
	switch strings.ToLower(name) {
	case "con", "prn", "aux", "nul":
		return true
	}
	for _, prefix := range []string{"com", "lpt"} {
		rest, ok := strings.CutPrefix(strings.ToLower(name), prefix)
		if ok && len(rest) == 1 && rest[0] >= '1' && rest[0] <= '9' {
			return true
		}
	}
	return false
}

// remoteEntry builds the key and mapping nodes for one record.
func remoteEntry(name string, rec RemoteRecord) []*yaml.Node {
	entry := &yaml.Node{Kind: yaml.MappingNode}
	entry.Content = append(entry.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Value: "url", Tag: "!!str"},
		&yaml.Node{Kind: yaml.ScalarNode, Value: rec.URL, Tag: "!!str"},
	)
	if rec.Ref != "" {
		entry.Content = append(entry.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Value: "ref", Tag: "!!str"},
			&yaml.Node{Kind: yaml.ScalarNode, Value: rec.Ref, Tag: "!!str"},
		)
	}
	if rec.NoPrefix {
		entry.Content = append(entry.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Value: "no_prefix", Tag: "!!str"},
			&yaml.Node{Kind: yaml.ScalarNode, Value: "true", Tag: "!!bool"},
		)
	}
	if len(rec.AllowKeys) > 0 {
		list := &yaml.Node{Kind: yaml.SequenceNode, Style: yaml.FlowStyle}
		for _, k := range rec.AllowKeys {
			list.Content = append(list.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: k, Tag: "!!str"})
		}
		entry.Content = append(entry.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Value: "allow_keys", Tag: "!!str"},
			list,
		)
	}
	return []*yaml.Node{
		{Kind: yaml.ScalarNode, Value: name, Tag: "!!str"},
		entry,
	}
}

// DeleteProfile removes the named profile from the file. Missing file or profile
// is a no-op (no error). If the removed profile was the file's default, the
// default key is cleared too — a dangling default is never valid, and a config
// without a default is a legitimate state.
func DeleteProfile(path, name string) error {
	root, err := loadOrInitRoot(path)
	if err != nil {
		return err
	}
	body := root.Content[0]
	pm := yamldoc.ProfilesMapping(body)
	if pm == nil {
		return nil
	}
	yamldoc.RemoveKey(pm, name)
	if dv := yamldoc.FindIndex(body, "default"); dv >= 0 && body.Content[dv].Value == name {
		yamldoc.RemoveKey(body, "default")
	}
	return saveRoot(path, root)
}
