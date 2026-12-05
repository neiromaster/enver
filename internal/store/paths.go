// Package store owns where enver's files live and how they are written: the
// config and remote-content paths, and the one writer every config, key and
// export file goes through.
package store

import (
	"os"
	"path/filepath"

	"github.com/neiromaster/enver/internal/xdg"
)

// LocalFilename is the per-directory config layer.
const LocalFilename = ".enver.yaml"

// GlobalPath resolves the user-level config location:
// $XDG_CONFIG_HOME/enver/config.yaml, falling back to ~/.config/enver/config.yaml.
// A non-empty override is returned as-is.
func GlobalPath(override string) string {
	if override != "" {
		return override
	}
	return filepath.Join(xdg.ConfigHome(), "enver", "config.yaml")
}

// LocalPath is the local layer: LocalFilename in cwd. No walk-up.
func LocalPath() string {
	cwd, err := os.Getwd()
	if err != nil {
		return LocalFilename
	}
	return filepath.Join(cwd, LocalFilename)
}

// Remotes is one remote store: the directory holding each record's pristine
// content and its state sidecar, one <name>.yaml and one <name>.meta per
// record, where a record name may be a slash path whose segments become
// nested directories. The machine-wide store serves the merged config; a
// --file config keeps its own beside the file.
type Remotes struct{ Dir string }

// DefaultRemotes is the machine-wide store under the user config directory.
func DefaultRemotes() Remotes {
	return Remotes{Dir: filepath.Join(xdg.ConfigHome(), "enver", "remotes")}
}

// FileRemotes is the store of a standalone config file (see FileStoreDir).
func FileRemotes(file string) Remotes {
	if abs, err := filepath.Abs(file); err == nil {
		file = abs
	}
	return Remotes{Dir: FileStoreDir(file)}
}

// ContentPath is the file holding name's pristine pulled content. A path
// name becomes a directory chain, so the record ollama/claude mirrors to
// <dir>/ollama/claude.yaml.
func (r Remotes) ContentPath(name string) string {
	return filepath.Join(r.Root(), filepath.FromSlash(name)) + ".yaml"
}

// StatePath is the sidecar recording what name's content was fetched from.
func (r Remotes) StatePath(name string) string {
	return filepath.Join(r.Root(), filepath.FromSlash(name)) + ".meta"
}

// Root is the store directory. The zero Remotes is the machine-wide store,
// so a view loaded without a store never reads or writes the working
// directory by accident.
func (r Remotes) Root() string {
	if r.Dir == "" {
		return DefaultRemotes().Dir
	}
	return r.Dir
}

// FileStoreDir is where the stored content of the records a standalone config
// declares lives: next to the file, under .enver, named after the file, so a
// file checked into a repo carries its own remote store instead of writing into
// the user's machine-wide one, and two files in one directory keep their stores
// apart. FileRemotes is the store built on it.
func FileStoreDir(file string) string {
	return filepath.Join(filepath.Dir(file), ".enver", filepath.Base(file))
}
