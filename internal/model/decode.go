package model

import (
	"fmt"
	"maps"
	"slices"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/envname"
	"gopkg.in/yaml.v3"
)

// Decode parses one config document. label names it in errors — a path for a
// user file, a role for content the caller identifies itself.
//
// Beyond YAML syntax, Decode refuses what enver cannot run safely or
// unambiguously: a malformed secret mark, two spellings of one variable in one
// env mapping, env, unset, required and record names outside their rules, a
// profile name outside the profile-name rule, and a copy of a profile that both
// sets and unsets the same variable. A file marked for publishing gets the
// published profile-name rule; see DecodeRemote. Every refusal is a problem in
// a config file, so it carries that exit class.
func Decode(data []byte, label string) (Document, error) {
	return decodeDocument(data, label, false, apperr.Config)
}

// DecodeRemote is Decode for content pulled from a remote: profile names must
// follow the published rule, at most one '/', whether or not the content
// carries the publishing mark. Its refusals are about content that came over
// the network, so they carry the remote exit class.
func DecodeRemote(data []byte, label string) (Document, error) {
	return decodeDocument(data, label, true, apperr.Remote)
}

// DecodeLenient decodes one config document from an already parsed YAML node
// tree without judging names: profile, env, unset and record names outside
// their rules stay as written, and a profile that both sets and unsets a key
// stays as it is. The gate decodes fetched content this way so every name the
// load-time rule refuses becomes a finding of its own rather than a parse
// refusal, while the structural faults — a malformed secret mark, two
// spellings of one variable in one env mapping, a name list of the wrong shape
// — are still errors.
func DecodeLenient(root *yaml.Node) (Document, error) {
	if HasSnapshotFields(root) {
		return Document{}, errSnapshot
	}
	var raw rawDocument
	if err := root.Decode(&raw); err != nil {
		return Document{}, err
	}
	return documentFromRaw(raw, true, true)
}

func decodeDocument(data []byte, label string, published bool, class apperr.Code) (Document, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return Document{}, apperr.Wrap(err, class, fmt.Sprintf("parse %s: %v", label, err))
	}
	if HasSnapshotFields(&root) {
		return Document{}, apperr.Wrap(errSnapshot, class, fmt.Sprintf("parse %s: %v", label, errSnapshot))
	}
	var raw rawDocument
	if err := root.Decode(&raw); err != nil {
		return Document{}, apperr.Wrap(err, class, fmt.Sprintf("parse %s: %v", label, err))
	}
	doc, err := documentFromRaw(raw, published, false)
	if err != nil {
		return Document{}, apperr.Wrap(err, class, fmt.Sprintf("parse %s: %v", label, err))
	}
	return doc, nil
}

// rawDocument is a document as the decoder reads it, before any name is
// judged.
type rawDocument struct {
	Default  string                `yaml:"default"`
	Profiles map[string]rawProfile `yaml:"profiles"`
	Remotes  map[string]rawRecord  `yaml:"remotes"`
	Publish  yaml.Node             `yaml:"publish"`
}

// documentFromRaw builds the document from the decoded raw form. lenient skips
// every name rule, leaving the checks to the caller.
func documentFromRaw(raw rawDocument, published, lenient bool) (Document, error) {
	// Only the boolean true marks a file for publishing. Any other publish
	// value leaves the file unmarked rather than unloadable: validate reports
	// the malformed mark, and a load has no business refusing the profiles.
	var publish bool
	if raw.Publish.Tag == "!!bool" {
		_ = raw.Publish.Decode(&publish)
	}
	doc := Document{Default: ProfileName(raw.Default), Publish: publish}
	for _, name := range slices.Sorted(maps.Keys(raw.Remotes)) {
		if !lenient && !ValidRecordName(name) {
			return Document{}, fmt.Errorf("remotes defines invalid record name %q (want [A-Za-z0-9][A-Za-z0-9_-]*)", name)
		}
		if doc.Remotes == nil {
			doc.Remotes = map[RecordName]Record{}
		}
		r := raw.Remotes[name]
		doc.Remotes[RecordName(name)] = Record(r)
	}
	for _, name := range slices.Sorted(maps.Keys(raw.Profiles)) {
		p := raw.Profiles[name].Profile
		if !lenient {
			if err := checkProfile(name, p, published || doc.Publish); err != nil {
				return Document{}, err
			}
		}
		if doc.Profiles == nil {
			doc.Profiles = map[ProfileName]Profile{}
		}
		doc.Profiles[ProfileName(name)] = p
	}
	return doc, nil
}

type rawRecord struct {
	URL      string `yaml:"url"`
	Ref      string `yaml:"ref"`
	NoPrefix bool   `yaml:"no_prefix"`
	// AllowKeys lists the dangerous keys the record's content may set.
	AllowKeys []string `yaml:"allow_keys"`
}

func checkProfile(name string, p Profile, published bool) error {
	switch {
	case published && !ValidPublishedProfileName(name):
		return fmt.Errorf("invalid profile name %q (want letters, digits, '-' or '_', starting with a letter or digit, with at most one '/' in a published or pulled file)", name)
	case !ValidProfileName(name):
		return fmt.Errorf("invalid profile name %q (want '/'-separated segments of letters, digits, '-' or '_', each starting with a letter or digit)", name)
	}
	for _, k := range p.Env.Keys() {
		if !envname.Valid(k) {
			return fmt.Errorf("profile %q defines invalid env key name %q (want [A-Za-z_][A-Za-z0-9_]*)", name, k)
		}
	}
	for _, u := range p.Unset {
		if !envname.Valid(u) {
			return fmt.Errorf("profile %q unsets invalid env key name %q (want [A-Za-z_][A-Za-z0-9_]*)", name, u)
		}
		if p.Env.Has(u) {
			return fmt.Errorf("profile %q both sets and unsets %q; keep one", name, u)
		}
	}
	for _, r := range p.Requires {
		if !envname.Valid(r.Name) {
			return fmt.Errorf("profile %q requires invalid env key name %q (want [A-Za-z_][A-Za-z0-9_]*)", name, r.Name)
		}
	}
	return nil
}

// rawProfile decodes a profile: the plain fields through the YAML decoder, the
// env by walking its nodes, so the secret mark is stripped and recorded, a
// malformed mark is refused, and each comment is keyed by the stripped name.
type rawProfile struct{ Profile }

func (p *rawProfile) UnmarshalYAML(value *yaml.Node) error {
	var r struct {
		Extends     nameList          `yaml:"extends"`
		Unset       nameList          `yaml:"unset"`
		Requires    nameList          `yaml:"requires"`
		Description string            `yaml:"description"`
		Env         map[string]string `yaml:"env"`
	}
	if err := value.Decode(&r); err != nil {
		return err
	}
	if err := r.Extends.check("extends"); err != nil {
		return err
	}
	if err := r.Unset.check("unset"); err != nil {
		return err
	}
	if err := r.Requires.check("requires"); err != nil {
		return err
	}
	out := Profile{Description: r.Description}
	for _, n := range r.Extends.names {
		out.Extends = append(out.Extends, ProfileName(n))
	}
	for _, u := range r.Unset.names {
		name, _ := envname.SplitMarked(u)
		if !slices.ContainsFunc(out.Unset, func(d string) bool { return envname.Equal(d, name) }) {
			out.Unset = append(out.Unset, name)
		}
	}
	for _, q := range r.Requires.names {
		name, secret := envname.SplitMarked(q)
		out.Requires = append(out.Requires, Requirement{Name: name, Secret: secret})
	}
	env := envMapping(value)
	if env == nil {
		// The decoder resolved an env the node walk cannot see; a silent drop
		// would lose the whole environment, so refuse the shape instead.
		if len(r.Env) > 0 {
			return fmt.Errorf("profile env is not a mapping enver can read")
		}
	} else if err := out.applyEnv(env); err != nil {
		return err
	}
	p.Profile = out
	return nil
}

// applyEnv records one env mapping's entries, merge keys included: `<<`
// sources land lowest priority first, so an explicit key still overrides the
// merged copy it shares a name with, and a mark written inside an anchor is
// honored. Names collide only within the mapping that spells them out — an
// override is what a merge is for.
func (p *Profile) applyEnv(env *yaml.Node) error {
	sources := mergeSources(env)
	for i := len(sources) - 1; i >= 0; i-- {
		if err := p.applyEnv(sources[i]); err != nil {
			return err
		}
	}
	authored := map[string]string{} // runtime name -> key as written
	for i := 0; i+1 < len(env.Content); i += 2 {
		keyNode, valNode := env.Content[i], env.Content[i+1]
		if keyNode.Tag == "!!merge" {
			continue
		}
		name, marked := envname.SplitMarked(keyNode.Value)
		if name == "" && marked {
			return fmt.Errorf("env key %q carries the secret mark but no name", keyNode.Value)
		}
		if envname.IsMarked(name) || name == string(envname.SecretMark) {
			return fmt.Errorf("env key %q has a doubled secret mark; write one `~`", keyNode.Value)
		}
		if prev, ok := envname.Get(authored, name); ok {
			return fmt.Errorf("env keys %q and %q are the same variable; keep one", prev, keyNode.Value)
		}
		envname.Set(authored, name, keyNode.Value)
		var v string
		if err := valNode.Decode(&v); err != nil {
			return err
		}
		p.Env.Set(name, EnvEntry{Value: v, Marked: marked, Comment: stripCommentPrefix(keyNode.HeadComment)})
	}
	return nil
}

// stripCommentPrefix removes the leading "# " the YAML parser keeps on the
// first line of a head comment.
func stripCommentPrefix(c string) string {
	if len(c) >= 2 && c[0] == '#' && c[1] == ' ' {
		return c[2:]
	}
	return c
}

// nameList is a field that takes one name or a list of names. Any other shape
// is an error naming the field: a mapping (unset: {FOO: reason}) must not
// silently disable the field it was meant to configure.
type nameList struct {
	names []string
	bad   int // line of a shape that is neither, 0 when fine
}

func (l *nameList) UnmarshalYAML(value *yaml.Node) error {
	switch value.Kind {
	case yaml.AliasNode:
		return l.UnmarshalYAML(value.Alias)
	case yaml.ScalarNode:
		if value.Tag != "!!null" && value.Value != "" {
			l.names = []string{value.Value}
		}
		return nil
	case yaml.SequenceNode:
		return value.Decode(&l.names)
	default:
		l.bad = value.Line
		return nil
	}
}

func (l nameList) check(field string) error {
	if l.bad != 0 {
		return fmt.Errorf("line %d: %s must be a single name or a list of names", l.bad, field)
	}
	return nil
}

// envMapping returns a profile's env mapping, looking through aliases and
// profile-level merge keys so env supplied by an anchor is still found. A direct
// key wins over a merged one, and of several merge sources the earlier wins,
// matching the decoder's own precedence.
func envMapping(profile *yaml.Node) *yaml.Node {
	profile = derefAlias(profile)
	if profile == nil || profile.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(profile.Content); i += 2 {
		if profile.Content[i].Value == "env" && profile.Content[i].Tag != "!!merge" {
			if env := derefAlias(profile.Content[i+1]); env != nil && env.Kind == yaml.MappingNode {
				return env
			}
			return nil
		}
	}
	for _, src := range mergeSources(profile) {
		if env := envMapping(src); env != nil {
			return env
		}
	}
	return nil
}

func derefAlias(n *yaml.Node) *yaml.Node {
	for n != nil && n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	return n
}

// mergeSources returns the mappings a mapping pulls in through `<<` keys, in
// YAML precedence order: an earlier source wins.
func mergeSources(mapping *yaml.Node) []*yaml.Node {
	var out []*yaml.Node
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Tag == "!!merge" {
			out = append(out, mergeValues(derefAlias(mapping.Content[i+1]))...)
		}
	}
	return out
}

func mergeValues(v *yaml.Node) []*yaml.Node {
	switch {
	case v == nil:
		return nil
	case v.Kind == yaml.MappingNode:
		return []*yaml.Node{v}
	case v.Kind == yaml.SequenceNode:
		var out []*yaml.Node
		for _, item := range v.Content {
			out = append(out, mergeValues(derefAlias(item))...)
		}
		return out
	}
	return nil
}
