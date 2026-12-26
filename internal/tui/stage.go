package tui

import (
	"errors"
	"fmt"
	"strings"

	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/resolve"
	"github.com/neiromaster/enver/internal/workspace"
)

// stage is the stack a working copy is judged against: the documents one
// invocation reads and the layer the copy being written lives in.
type stage struct {
	view   config.StackView
	target resolve.LayerKind
}

// stageFor pairs a loaded view with the layer ws writes.
func stageFor(ws *workspace.Workspace, view config.StackView) stage {
	return stage{view: view, target: config.KindOf(ws.TargetLayer())}
}

// resolveAs resolves name as it would stand with p as the target layer's copy,
// so an uncommitted working copy previews without touching the filesystem. The
// copies above the target would only hide the edit and are left out; the ones
// below stay, since the copy overrides them.
func (st stage) resolveAs(name string, p config.Profile) (config.Resolved, error) {
	return st.view.Probe(st.target, name, p).Resolve([]string{name})
}

// under is the view an edit of name's target copy overrides.
func (st stage) under(name string) config.StackView {
	return st.view.Under(st.target, name)
}

// underView is the view a patch session's backdrop resolves against: the full
// view while the target holds no copy of name (a bootstrap bases on the remote
// projection), else the view that holds the name out of the target layer and
// the layers above it, so the remote shows through the copy.
func underView(st stage, name string, bootstrap bool) config.StackView {
	if bootstrap {
		return st.view
	}
	return st.under(name)
}

// extendsCycles reports whether giving name the pending extends would leave
// its chain unresolvable through a loop. A dangling parent fails resolution
// without being a cycle — that state stays commitable and surfaces as an
// external picker row instead.
func extendsCycles(st stage, name string, extends config.Extends) bool {
	_, err := st.resolveAs(name, config.Profile{Extends: extends})
	return errors.Is(err, config.ErrExtendsCycle)
}

// extendsCycleError is the verdict the extends picker of the editor gives up
// front, while the menu is still open: a pick that would loop the chain is
// refused before the working copy changes.
func extendsCycleError(st stage, name string, extends config.Extends) error {
	if len(extends) > 0 && extendsCycles(st, name, extends) {
		return fmt.Errorf("extends %s would create a cycle", strings.Join(extends, ", "))
	}
	return nil
}
