package yamldoc

import "gopkg.in/yaml.v3"

// Doc is one config document as a node tree, so edits keep the comments, key
// order and anchors the author wrote.
type Doc struct{ root *yaml.Node }

// New returns an empty mapping document, the state of a config file that does
// not exist yet.
func New() *Doc {
	return &Doc{root: &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode}}}}
}

// Parse reads data as one config document. Empty data is an empty document;
// a root that is not a mapping is an error naming label.
func Parse(label string, data []byte) (*Doc, error) {
	if len(data) == 0 {
		return New(), nil
	}
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	if err := RequireMappingRoot(label, &root); err != nil {
		return nil, err
	}
	return &Doc{root: &root}, nil
}

// Root is the document node, for callers that still walk the tree themselves.
func (d *Doc) Root() *yaml.Node { return d.root }

// Body is the top-level mapping.
func (d *Doc) Body() *yaml.Node { return d.root.Content[0] }

// Bytes renders the document.
func (d *Doc) Bytes() ([]byte, error) { return yaml.Marshal(d.root) }
