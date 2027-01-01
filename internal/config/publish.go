package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/yamldoc"
	"gopkg.in/yaml.v3"
)

// PublishState reports whether the config file at path carries the publish
// mark. A file with enver sections and no mark is a local config. A missing or
// unreadable file, a document that is not a mapping, a file that is neither
// marked nor carries an enver section, and an invalid mark are all errors.
func PublishState(path string) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return false, publishRefusal(err)
	}
	kind, _, err := InspectFile(data)
	if err != nil {
		return false, publishRefusal(err)
	}
	switch kind {
	case FileSealed:
		return false, publishRefusal(fmt.Errorf("cannot publish a sealed snapshot"))
	case FilePublish:
		return true, nil
	case FileLocal:
		return false, nil
	default:
		return false, publishRefusal(fmt.Errorf("config file %s is not an enver config", path))
	}
}

// PublishCandidate renders the bytes the config file at path would hold with
// its top-level publish key set to mark, or removed when mark is false. The
// file on disk is never touched: the caller writes the candidate once it has
// been validated. A missing file is an error, not an empty config. A mark that
// arrives through a top-level merge key is refused, since only a spelled-out
// key can be set or cleared, and so is a publish value whose anchor other keys
// alias or a file holding more than one YAML document, since rendering the
// candidate would break the aliases or drop the trailing documents.
func PublishCandidate(path string, mark bool) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, publishRefusal(err)
	}
	kind, _, err := InspectFile(data)
	if kind == FileSealed {
		return nil, fmt.Errorf("cannot publish a sealed snapshot")
	}
	if err != nil {
		return nil, publishRefusal(err)
	}
	doc, err := singleDocument(path, data)
	if err != nil {
		return nil, publishRefusal(err)
	}
	root := yamldoc.FirstRoot(*doc)
	if root == nil || root.Kind != yaml.MappingNode {
		return nil, publishRefusal(fmt.Errorf("config file %s is not a mapping", path))
	}
	if kind == FilePublish && yamldoc.FindIndex(root, "publish") < 0 {
		return nil, publishRefusal(mergeKeyMarkError(path))
	}
	if err := writePublishMark(path, doc, root, mark); err != nil {
		return nil, publishRefusal(err)
	}
	out, err := yaml.Marshal(doc)
	if err != nil {
		return nil, err
	}
	if err := checkPublishCandidate(path, out, mark); err != nil {
		return nil, publishRefusal(err)
	}
	return out, nil
}

// publishRefusal gives err the class of a problem in the user's files and
// keeps its text: the file is what the publish commands were asked to read or
// to change, and the error came from reading or changing it. An error that
// already names its class keeps it.
func publishRefusal(err error) error {
	if apperr.CodeOf(err) != apperr.General {
		return err
	}
	return apperr.Wrap(err, apperr.Config, err.Error())
}

// singleDocument parses data as exactly one YAML document. yaml.Unmarshal reads
// only the first document of a stream and silently ignores the rest, so a
// candidate rendered from it would delete every trailing document with its
// comments; a stream that holds more than one is refused instead.
func singleDocument(path string, data []byte) (*yaml.Node, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return &doc, nil
		}
		return nil, err
	}
	var extra yaml.Node
	switch err := dec.Decode(&extra); {
	case err == nil:
		return nil, fmt.Errorf("config file %s holds more than one YAML document; enver publish edits a single-document file, because rewriting it would drop every document after the first", path)
	case !errors.Is(err, io.EOF):
		return nil, err
	}
	return &doc, nil
}

// writePublishMark sets the top-level publish key to a boolean scalar or
// removes it, leaving every other key in place. The value is replaced rather
// than edited in place, so an anchor it carries is dropped: when no other key
// aliases it that is what makes the edit safe, and when one does the edit is
// refused instead — rewriting the anchored value would flip every alias with
// it, and removing the key would leave them dangling.
func writePublishMark(path string, doc, root *yaml.Node, mark bool) error {
	idx := yamldoc.FindIndex(root, "publish")
	if idx < 0 {
		if mark {
			root.Content = append(root.Content,
				&yaml.Node{Kind: yaml.ScalarNode, Value: "publish", Tag: "!!str"},
				&yaml.Node{Kind: yaml.ScalarNode, Value: "true", Tag: "!!bool"},
			)
		}
		return nil
	}
	val := root.Content[idx]
	if val.Anchor != "" && aliasedElsewhere(doc, val) {
		return anchoredMarkError(path, val.Anchor)
	}
	if !mark {
		yamldoc.RemoveKey(root, "publish")
		return nil
	}
	root.Content[idx] = &yaml.Node{
		Kind:        yaml.ScalarNode,
		Value:       "true",
		Tag:         "!!bool",
		HeadComment: val.HeadComment,
		LineComment: val.LineComment,
		FootComment: val.FootComment,
	}
	return nil
}

// aliasedElsewhere reports whether any alias in n's tree resolves to target,
// the node an edit would detach or rewrite.
func aliasedElsewhere(n, target *yaml.Node) bool {
	if n == nil {
		return false
	}
	if n.Kind == yaml.AliasNode && n.Alias == target {
		return true
	}
	for _, child := range n.Content {
		if aliasedElsewhere(child, target) {
			return true
		}
	}
	return false
}

// anchoredMarkError names the anchor whose aliases the edit would break, so
// the author can remove or rewrite it by hand.
func anchoredMarkError(path, anchor string) error {
	return fmt.Errorf("config file %s: the top-level publish value carries the anchor &%s, which other keys alias; enver publish cannot change or remove it without breaking them", path, anchor)
}

// checkPublishCandidate re-inspects the rendered bytes, so the caller never
// receives a candidate that does not classify as the mark asked for: a merge
// key can still supply the mark after a spelled-out key is cleared, or shadow
// a spelled-out key with its own value.
func checkPublishCandidate(path string, out []byte, mark bool) error {
	kind, _, err := InspectFile(out)
	if err != nil {
		return fmt.Errorf("config file %s: rendered publish candidate is invalid: %w", path, err)
	}
	if (kind == FilePublish) != mark {
		return mergeKeyMarkError(path)
	}
	return nil
}

// mergeKeyMarkError names the limitation the candidate renderer refuses to
// paper over: a merge-supplied mark cannot be set or cleared by editing a
// spelled-out top-level key.
func mergeKeyMarkError(path string) error {
	return fmt.Errorf("config file %s: the publish mark arrives through a top-level merge key; only a spelled-out top-level publish key can be set or cleared", path)
}
