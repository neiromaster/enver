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

// RemotesDir is the directory holding a remote's pristine content and its state
// sidecar, one <name>.yaml and one <name>.meta per record, where a record name
// may be a slash path whose segments become nested directories. A var so tests
// and callers embedding enver can redirect it.
var RemotesDir = func() string {
	return filepath.Join(xdg.ConfigHome(), "enver", "remotes")
}

// RemoteContentPath is the file holding name's pristine pulled content. A path
// name becomes a directory chain, so the record ollama/claude mirrors to
// remotes/ollama/claude.yaml.
func RemoteContentPath(name string) string {
	return filepath.Join(RemotesDir(), filepath.FromSlash(name)) + ".yaml"
}

// RemoteStatePath is the sidecar recording what name's content was fetched from.
// Callers that need to inspect or remove the file use this rather than build the
// name themselves, so the layout stays in one place.
func RemoteStatePath(name string) string {
	return filepath.Join(RemotesDir(), filepath.FromSlash(name)) + ".meta"
}

// FileStoreDir is where the stored content of the records a standalone config
// declares lives: next to the file, under .enver, named after the file, so a
// file checked into a repo carries its own remote store instead of writing into
// the user's machine-wide one, and two files in one directory keep their stores
// apart. Callers point RemotesDir here before a standalone load or pull.
func FileStoreDir(file string) string {
	return filepath.Join(filepath.Dir(file), ".enver", filepath.Base(file))
}
