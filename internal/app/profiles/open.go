package profiles

import (
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/model/change"
	"github.com/neiromaster/enver/internal/workspace"
)

// Opened is a profile opened for a screen: the working copy as the file holds
// it, and what the screen needs to change it by the rules.
type Opened struct {
	Version config.Version
	// Draft is the working copy. A profile the file does not hold opens empty.
	Draft change.Draft
	// Context judges the operations the screen applies to the working copy:
	// what the profile inherits, and whether its parents come back to it. It
	// is the rule the save judges by.
	Context change.Context
	// Created reports that the file does not hold the profile: the save
	// creates it.
	Created bool
	// Default reports that the file names the profile as the default, as it
	// stands now; the save compares against it whether the screen toggled it.
	Default bool
	// Path and Layer are the file of the save and the layer it is in.
	Path  string
	Layer string
	// ChainWalkable reports whether the extends chain of the working copy as
	// the file holds it can be walked; ChainErr says why it cannot. The
	// inherited rows of a screen are empty when it cannot, exactly as when
	// the profile inherits nothing, and a new key is refused at the save:
	// the screen tells the one from the other by these two.
	ChainWalkable bool
	ChainErr      error
}

// Open reads the profile name is saved into and hands it to a screen as a
// working copy with the rule its operations are judged by. It writes nothing.
func Open(ws *workspace.Workspace, name string, opts Options) (Opened, error) {
	l, err := locate(ws, name, opts)
	if err != nil {
		return Opened{}, err
	}
	d := draftOf(name, l.before)
	chainErr := l.ctx.unwalked(&d)
	return Opened{
		Version:       l.version,
		Draft:         d,
		Context:       l.ctx.Context,
		Created:       !l.existed,
		Default:       l.isDefault,
		Path:          l.path,
		Layer:         l.layer,
		ChainWalkable: chainErr == nil,
		ChainErr:      chainErr,
	}, nil
}
