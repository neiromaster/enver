package main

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

// extendsCycles reports whether giving name the pending extends would leave
// its chain unresolvable through a loop. A dangling parent fails resolution
// without being a cycle — that state stays commitable and surfaces as an
// external picker row instead.
func extendsCycles(st stage, name string, extends config.Extends) bool {
	_, err := st.resolveAs(name, config.Profile{Extends: extends})
	return errors.Is(err, config.ErrExtendsCycle)
}

// extendsCycleError is the one verdict every extends-mutation path shares:
// add and import reject their pick up front, the edit picker bounces while
// the menu is still open, and commitValidate is the last line at Done. Same
// condition, same message, one source.
func extendsCycleError(st stage, name string, extends config.Extends) error {
	if len(extends) > 0 && extendsCycles(st, name, extends) {
		return fmt.Errorf("extends %s would create a cycle", strings.Join(extends, ", "))
	}
	return nil
}
