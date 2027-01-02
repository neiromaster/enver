package config

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/neiromaster/enver/internal/envname"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/remote/gate"
	"github.com/neiromaster/enver/internal/store"
	"github.com/neiromaster/enver/internal/yamldoc"
	"gopkg.in/yaml.v3"
)

// loadOrInitRoot reads the YAML document at path into a node tree, synthesising an
// empty mapping document when the file is missing or empty. It is the shared
// entry point for every node-tree access.
func loadOrInitRoot(path string) (*yaml.Node, error) {
	root, _, err := readRoot(path, Version{})
	return root, err
}

func readRoot(path string, expected Version) (*yaml.Node, Config, error) {
	var data []byte
	var err error
	if expected.target != "" {
		data, _, err = expected.read(path)
	} else {
		data, err = os.ReadFile(path)
		if os.IsNotExist(err) {
			return yamldoc.New().Root(), Config{}, nil
		}
	}
	if err != nil {
		return nil, Config{}, err
	}
	doc, err := yamldoc.Parse(path, data)
	if err != nil {
		return nil, Config{}, err
	}
	if !model.HasSnapshotFields(doc.Root()) {
		return doc.Root(), Config{}, nil
	}
	snapshot, err := model.DecodeFile(data, path)
	if err != nil {
		return nil, Config{}, err
	}
	return doc.Root(), FromModel(snapshot), nil
}

func profileRoot(path, name string, p *Profile, merge bool) (*yaml.Node, error) {
	return profileRootAt(path, name, p, merge, Version{})
}

func profileRootAt(path, name string, p *Profile, merge bool, expected Version) (*yaml.Node, error) {
	root, snapshot, err := readRoot(path, expected)
	if err != nil {
		return nil, err
	}
	prior := snapshot.Profiles[name].Restrictions
	if merge {
		for k, r := range p.Restrictions {
			if old, ok := envname.Get(prior, k); !ok || old != r {
				return nil, fmt.Errorf("cannot merge restriction for %s", k)
			}
		}
	}
	for k, r := range prior {
		if !envname.Has(p.Env, k) {
			continue
		}
		if current, ok := envname.Get(p.Restrictions, k); ok && current != r {
			return nil, fmt.Errorf("cannot replace restriction for %s", k)
		}
		if merge {
			if DangerousKey(k) {
				if _, exact := p.Env[k]; !exact {
					return nil, fmt.Errorf("cannot rename restricted key %s", k)
				}
			}
			continue
		}
		if p.Restrictions == nil {
			p.Restrictions = map[string]model.Restriction{}
		}
		envname.Set(p.Restrictions, k, r)
	}
	return root, nil
}

// saveRoot renders root and writes it to path through the common writer.
func saveRoot(path string, root *yaml.Node) error {
	return saveRootAt(path, root, Version{})
}

func saveRootAt(path string, root *yaml.Node, expected Version) error {
	out, err := marshalRoot(path, root)
	if err != nil {
		return err
	}
	return writeConfigFileAt(path, out, store.Config, expected)
}

func marshalRoot(path string, root *yaml.Node) ([]byte, error) {
	out, err := yaml.Marshal(root)
	if err != nil {
		return nil, err
	}
	if model.HasSnapshotFields(root) {
		if _, err := model.DecodeFile(out, path); err != nil {
			return nil, err
		}
	}
	return out, nil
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
	return WriteProfileAt(path, name, p, setDefault, clearDefault, Version{})
}

func WriteProfileAt(path, name string, p Profile, setDefault, clearDefault bool, expected Version) error {
	return (ProfileUpdate{Profile: &p, SetDefault: setDefault, ClearDefault: clearDefault}).WriteAt(path, name, expected)
}

// ProfileUpdate applies both edits to one document. A nil Profile leaves the profile nodes intact.
type ProfileUpdate struct {
	Profile                  *Profile
	SetDefault, ClearDefault bool
	Replace                  Replace
}

func (u ProfileUpdate) WriteAt(path, name string, expected Version) error {
	var root *yaml.Node
	var err error
	if u.Profile == nil {
		root, _, err = readRoot(path, expected)
	} else {
		p := *u.Profile
		if err := checkProfileEnvNames(name, p); err != nil {
			return err
		}
		root, err = profileRootAt(path, name, &p, false, expected)
		if err == nil {
			err = replaceProfile(root, name, p)
		}
	}
	if err != nil {
		return err
	}
	var wantDefault *string
	if u.SetDefault || u.ClearDefault {
		body := root.Content[0]
		if i := yamldoc.FindIndex(body, "default"); i >= 0 {
			if aliasedElsewhere(root, body.Content[i]) || (u.ClearDefault && aliasedElsewhere(root, body.Content[i-1])) {
				return fmt.Errorf("cannot change default: another YAML entry references its anchor")
			}
		}
		if u.ClearDefault {
			yamldoc.RemoveKey(body, "default")
			wantDefault = new(string)
		} else {
			yamldoc.SetScalar(body, "default", name)
			wantDefault = &name
		}
	}
	return saveProfileRootAt(path, root, expected, u.Replace, wantDefault)
}

func replaceProfile(root *yaml.Node, name string, p Profile) error {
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
	return writeProfileEnv(prof, p, keyMarks)
}

// A profile edit can also change other profiles through YAML anchors.
func saveProfileRoot(path string, root *yaml.Node) error {
	return saveProfileRootAt(path, root, Version{}, nil, nil)
}

func saveProfileRootAt(path string, root *yaml.Node, expected Version, replace Replace, wantDefault *string) error {
	out, err := yaml.Marshal(root)
	if err != nil {
		return err
	}
	return writeCandidate(path, out, expected, replace, wantDefault)
}

// CreateProfile writes a new declaration without merging inherited fields or changing the default.
func CreateProfile(path, name string, p Profile) error {
	if err := checkProfileEnvNames(name, p); err != nil {
		return err
	}
	root, err := loadOrInitRoot(path)
	if err != nil {
		return err
	}
	profiles := yamldoc.EnsureMapping(root.Content[0], "profiles")
	if yamldoc.HasProfile(profiles, name) {
		return fmt.Errorf("profile %q already exists", name)
	}
	if err := appendProfile(profiles, name, p); err != nil {
		return err
	}
	return saveProfileRoot(path, root)
}

func appendProfile(profiles *yaml.Node, name string, p Profile) error {
	prof := &yaml.Node{Kind: yaml.MappingNode}
	if p.Description != "" {
		yamldoc.SetScalar(prof, "description", p.Description)
	}
	writeProfileRelations(prof, p)
	requires := make([]string, len(p.Requires))
	for i, req := range p.Requires {
		requires[i] = envname.JoinMarked(req.Name, req.Secret)
	}
	yamldoc.SetNameList(prof, "requires", requires)
	keyMarks := make(map[string]bool, len(p.Env))
	for k := range p.Env {
		keyMarks[k], _ = envname.Get(p.Marked, k)
	}
	if err := writeProfileEnv(prof, p, keyMarks); err != nil {
		return err
	}
	profiles.Content = append(profiles.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Value: name, Tag: "!!str"}, prof,
	)
	return nil
}

func writeProfileRelations(prof *yaml.Node, p Profile) {
	writeExtendsNode(prof, p.Extends)
	writeUnsetNode(prof, p.Unset)
}

func writeProfileEnv(prof *yaml.Node, p Profile, keyMarks map[string]bool) error {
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
	yamldoc.RemoveKey(prof, "restricted")
	groups := map[string][]string{}
	for _, k := range slices.Sorted(maps.Keys(p.Env)) {
		r, ok := envname.Get(p.Restrictions, k)
		if !ok {
			continue
		}
		if r.Source == "" || DangerousKey(k) && (r.ApprovedKey != k || r.ApprovedSource != r.Source) {
			return fmt.Errorf("invalid restriction for %s", k)
		}
		groups[r.Source] = append(groups[r.Source], k)
	}
	for _, source := range slices.Sorted(maps.Keys(groups)) {
		m := yamldoc.EnsureMapping(prof, "restricted")
		list := &yaml.Node{Kind: yaml.SequenceNode, Style: yaml.FlowStyle}
		for _, k := range groups[source] {
			list.Content = append(list.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: k})
		}
		m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: source}, list)
	}
	return nil
}

// WriteDocument writes an edited config document to path: data must pass the
// decode a load gives a user file, and the write goes through the common
// writer, so a local file is written only while trusted and its new bytes
// are recorded as trusted once they land.
func WriteDocument(path string, data []byte) error {
	return WriteDocumentAt(path, data, Version{})
}

func WriteDocumentAt(path string, data []byte, expected Version) error {
	before, version, err := expected.read(path)
	if err != nil {
		return err
	}
	// The raw editor can repair broken ordinary YAML, but it cannot silently downgrade an unsupported snapshot.
	var root yaml.Node
	if yaml.Unmarshal(before, &root) == nil && model.HasSnapshotFields(&root) {
		if _, err = model.DecodeFile(before, path); err != nil {
			return err
		}
	}
	return writeCandidate(path, data, version, nil, nil)
}

func writeCandidate(path string, data []byte, expected Version, replace Replace, wantDefault *string) error {
	doc, err := model.DecodeFile(data, path)
	if err != nil {
		return err
	}
	if wantDefault != nil && string(doc.Default) != *wantDefault {
		return fmt.Errorf("cannot change default: check for an inherited YAML default")
	}
	return writeConfigWith(path, data, store.Config, expected, replace)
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
	return writeRemotesAt(path, remotes, Version{}, "")
}

func WriteRemotesAt(path string, remotes map[string]RemoteRecord, expected Version) error {
	return writeRemotesAt(path, remotes, expected, "")
}

// RemotePin binds a declaration to the file opened before ref resolution.
type RemotePin struct {
	path, name string
	version    Version
	original   RemoteRecord
}

func OpenRemotePin(path, name string, original RemoteRecord, expected Version) (RemotePin, error) {
	cfg, version, err := ReadTargetAt(path, false, expected)
	if err != nil {
		return RemotePin{}, err
	}
	if !cfg.Remotes[name].Equal(original) {
		return RemotePin{}, versionConflict(path)
	}
	return RemotePin{path, name, version, original}, nil
}

func (p RemotePin) Write(ref string) error { return p.write(ref, "") }

func (p RemotePin) WriteTag(rs store.Remotes, url, ref string) error {
	if _, _, err := p.version.read(p.path); err != nil {
		return err
	}
	return PinRemoteTag(rs, p.name, url, ref, func() error { return p.write(ref, rs.Root()) })
}

func (p RemotePin) WriteDownload(rs store.Remotes, meta RemoteMetadata, recheck func() error) error {
	return rs.WithLock(false, func() error {
		if err := recheck(); err != nil {
			return err
		}
		if err := p.write(meta.Ref, rs.Root()); err != nil {
			return err
		}
		return WriteRemoteMetadata(rs, p.name, meta)
	})
}

func (p RemotePin) write(ref, lockedRoot string) error {
	cfg, _, err := ReadTargetAt(p.path, false, p.version)
	if err != nil {
		return err
	}
	if p.original.Ref == ref {
		return nil
	}
	rec := p.original
	rec.Ref = ref
	cfg.Remotes[p.name] = rec
	return writeRemotesAt(p.path, cfg.Remotes, p.version, lockedRoot)
}

func writeRemotesAt(path string, remotes map[string]RemoteRecord, expected Version, lockedRoot string) error {
	if err := ValidateRemotes(remotes); err != nil {
		return err
	}
	root, _, err := readRoot(path, expected)
	if err != nil {
		return err
	}
	body := root.Content[0]
	if yamldoc.FindIndex(body, "sealed") >= 0 {
		return fmt.Errorf("sealed snapshots cannot contain remotes")
	}
	if len(remotes) == 0 {
		yamldoc.RemoveKey(body, "remotes")
	} else {
		section := yamldoc.EnsureMapping(body, "remotes")
		section.Content = nil
		for _, name := range slices.Sorted(maps.Keys(remotes)) {
			section.Content = append(section.Content, remoteEntry(name, remotes[name])...)
		}
	}
	if lockedRoot != "" {
		rootInfo, err := os.Stat(lockedRoot)
		if err != nil {
			return err
		}
		dir, err := os.Stat(filepath.Dir(expected.target))
		if err != nil {
			return err
		}
		if os.SameFile(rootInfo, dir) {
			out, err := marshalRoot(path, root)
			if err != nil {
				return err
			}
			return writeConfigLocked(path, expected.target, out, store.Config, expected, store.Write)
		}
	}
	return saveRootAt(path, root, expected)
}

// ValidateRemotes rejects a record set the pull and load paths could not use,
// with every message naming the record it refuses. It is the write-side twin of
// the load checks, run before anything is written so a bad set leaves the config
// untouched; the gate states the rule and applies it to nested declarations too.
func ValidateRemotes(remotes map[string]RemoteRecord) error {
	converted := make(map[model.RecordName]model.Record, len(remotes))
	for name, rec := range remotes {
		converted[model.RecordName(name)] = rec.toModel()
	}
	return gate.ValidateRemotes(converted)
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
	return DeleteProfileAt(path, name, Version{})
}

func DeleteProfileAt(path, name string, expected Version) error {
	data, version, err := expected.read(path)
	if err != nil {
		return err
	}
	before, err := model.DecodeFile(data, path)
	if err != nil {
		return err
	}
	key := model.ProfileName(name)
	if _, ok := before.Profiles[key]; !ok {
		if expected.target != "" {
			return fmt.Errorf("cannot remove profile %q: not present in the target file", name)
		}
		return nil
	}
	doc, err := yamldoc.Parse(path, data)
	if err != nil {
		return err
	}
	body := doc.Root().Content[0]
	if pm := yamldoc.ProfilesMapping(body); pm != nil {
		yamldoc.RemoveKey(pm, name)
	}
	wantDefault := before.Default
	if wantDefault == key {
		yamldoc.RemoveKey(body, "default")
		wantDefault = ""
	}
	out, err := yaml.Marshal(doc.Root())
	if err != nil {
		return err
	}
	after, err := model.DecodeFile(out, path)
	if err != nil {
		return err
	}
	if _, remains := after.Profiles[key]; remains || after.Default != wantDefault {
		return fmt.Errorf("cannot remove profile %q: check for an inherited YAML profile or default", name)
	}
	return writeConfigFileAt(path, out, store.Config, version)
}
