package app

import (
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/resolve"
)

// WriteQuery describes one whole-env write whose secret marks must be answered
// for a caller that cannot resolve them itself: the writer sees only the file it
// rewrites, so an ancestor in any other layer is invisible to it.
type WriteQuery struct {
	// View is the stack the write is read against. An empty view means the
	// caller has none, and the writer keeps its own in-file fallback.
	View config.StackView
	// Target is the kind of the layer being rewritten.
	Target resolve.LayerKind
	// Copy is the target file's copy of the profile as it stands before the
	// write; the zero profile when the file holds none.
	Copy config.Profile
	Name string
	// Extends is the extends the write leaves in the target file.
	Extends config.Extends
	// ClearsFences reports that the write drops the target file's own unset list.
	ClearsFences bool
	// Keys is exactly the set of keys the write will write: the writer indexes
	// the answer by these strings.
	Keys []string
}

// WriteMarks answers the secret marks for a whole-env write. It stands the
// target copy as the write leaves it — the profile takes q.Extends, and its own
// unset list goes when q.ClearsFences — in the target layer, over every copy
// and parent below it, and answers the marks a reader of that stack would see.
// A key the target copy defines keeps that entry's own mark, so a plain value
// there outranks an inherited mark; any other key takes the resolved mark,
// where a later parent and a higher copy decide. An empty view answers nil, so
// the writer keeps its own in-file fallback.
func WriteMarks(q WriteQuery) map[string]bool {
	if len(q.View.Stack) == 0 {
		return nil
	}
	p := q.Copy
	p.Extends = q.Extends
	if q.ClearsFences {
		p.Unset = nil
	}
	return q.View.Probe(q.Target, q.Name, p).MarksForWrite(q.Name, q.Keys)
}
