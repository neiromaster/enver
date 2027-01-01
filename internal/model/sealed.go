package model

import (
	"bytes"
	"errors"
	"io"
	"strings"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/envname"
	"gopkg.in/yaml.v3"
)

var errSnapshot = errors.New("sealed and restricted require a standalone snapshot (--file)")

// HasSnapshotFields also recognizes fields supplied by YAML merge keys.
func HasSnapshotFields(root *yaml.Node) bool {
	if root.Kind == yaml.DocumentNode {
		root = root.Content[0]
	}
	type visit struct {
		node  *yaml.Node
		depth int
	}
	seen := map[visit]bool{}
	var scan func(*yaml.Node, int) bool
	scan = func(n *yaml.Node, depth int) bool {
		n = derefAlias(n)
		if n == nil || seen[visit{n, depth}] {
			return false
		}
		seen[visit{n, depth}] = true
		if n.Kind == yaml.SequenceNode {
			for _, item := range n.Content {
				if scan(item, depth) {
					return true
				}
			}
			return false
		}
		if n.Kind != yaml.MappingNode {
			return false
		}
		for i := 0; i < len(n.Content); i += 2 {
			key, val := derefAlias(n.Content[i]), n.Content[i+1]
			if key.Tag == "!!merge" {
				if scan(val, depth) {
					return true
				}
				continue
			}
			switch depth {
			case 0:
				if key.Value == "sealed" || key.Value == "profiles" && scan(val, 1) {
					return true
				}
			case 1:
				if scan(val, 2) {
					return true
				}
			case 2:
				if key.Value == "restricted" {
					return true
				}
			}
		}
		return false
	}
	return scan(root, 0)
}

// DecodeFile accepts snapshot metadata only at the explicit, trusted file boundary.
func DecodeFile(data []byte, label string) (Document, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var root yaml.Node
	if err := dec.Decode(&root); err != nil || !HasSnapshotFields(&root) {
		return Decode(data, label)
	}
	invalid := apperr.New(apperr.Config, "parse "+label+": invalid sealed snapshot (expected sealed: 1 and restricted lists of own env keys)")
	if dec.Decode(new(yaml.Node)) != io.EOF || !validSnapshotNode(root.Content[0], "root") {
		return Document{}, invalid
	}
	var raw rawDocument
	if root.Decode(&raw) != nil {
		return Document{}, invalid
	}
	doc, err := documentFromRaw(raw, false, false)
	if err != nil {
		return Document{}, invalid
	}
	var meta struct {
		Version  int `yaml:"sealed"`
		Profiles map[ProfileName]struct {
			Restricted map[string][]string `yaml:"restricted"`
		} `yaml:"profiles"`
	}
	if root.Decode(&meta) != nil || meta.Version != 1 {
		return Document{}, invalid
	}
	doc.Sealed = true
	for name, m := range meta.Profiles {
		p := doc.Profiles[name]
		own := map[string]string{}
		for k := range p.Env.All() {
			own[envname.Fold(k)] = k
		}
		for source, keys := range m.Restricted {
			for _, segment := range strings.Split(source, "/") {
				if !ValidRecordName(segment) {
					return Document{}, invalid
				}
			}
			for _, key := range keys {
				k, ok := own[envname.Fold(key)]
				if !ok || DangerousKey(k) && key != k {
					return Document{}, invalid
				}
				delete(own, envname.Fold(key))
				e, _ := p.Env.Get(k)
				e.Restriction = ApprovedRestriction(source, k)
				p.Env.Set(k, e)
			}
		}
		doc.Profiles[name] = p
	}
	return doc, nil
}

func ApprovedRestriction(source, key string) Restriction {
	r := Restriction{Source: source}
	if DangerousKey(key) {
		r.ApprovedKey = key
		r.ApprovedSource = source
	}
	return r
}

func validSnapshotNode(n *yaml.Node, role string) bool {
	if n.Anchor != "" || n.Kind == yaml.AliasNode {
		return false
	}
	switch role {
	case "sealed":
		return n.Tag == "!!int" && n.Value == "1"
	case "text", "description", "default":
		return n.Tag == "!!str" && n.Kind == yaml.ScalarNode
	case "value":
		return n.Kind == yaml.ScalarNode && (n.Tag == "!!str" || n.Tag == "!!int" || n.Tag == "!!float" || n.Tag == "!!bool" || n.Tag == "!!timestamp")
	case "extends", "requires", "unset", "keys":
		if role != "keys" && n.Kind == yaml.ScalarNode {
			return validSnapshotNode(n, "text")
		}
		if n.Kind != yaml.SequenceNode || n.Tag != "!!seq" {
			return false
		}
		for _, item := range n.Content {
			if !validSnapshotNode(item, "text") {
				return false
			}
		}
		return true
	}
	if n.Kind != yaml.MappingNode || n.Tag != "!!map" {
		return false
	}
	seen := map[string]bool{}
	for i := 0; i < len(n.Content); i += 2 {
		key, v := n.Content[i], n.Content[i+1]
		if !validSnapshotNode(key, "text") || seen[key.Value] {
			return false
		}
		seen[key.Value] = true
		child := key.Value
		switch role {
		case "root":
			if child != "sealed" && child != "default" && child != "profiles" {
				return false
			}
		case "profiles":
			child = "profile"
		case "profile":
			switch child {
			case "description", "extends", "unset", "requires", "env", "restricted":
			default:
				return false
			}
		case "env":
			child = "value"
		case "restricted":
			child = "keys"
		}
		if !validSnapshotNode(v, child) {
			return false
		}
	}
	return true
}
