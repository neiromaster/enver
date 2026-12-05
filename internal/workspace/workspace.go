// Package workspace is the session one enver invocation runs in: the global
// flags resolved once into the files the command reads and writes and the
// options the use cases take. Commands receive it instead of reading flag
// variables, so "which config is this" has one answer per run.
package workspace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/store"
)

// Mode says how the config is assembled.
type Mode int

const (
	// Merged reads the global config, ./.enver.yaml and pulled remotes.
	Merged Mode = iota
	// SingleFile reads one --file as the whole config.
	SingleFile
)

// Flags are the root flags as the user typed them.
type Flags struct {
	Chdir      string
	ConfigPath string
	KeyPath    string
	File       string
	NoLocal    bool
	NoExpand   bool
	Global     bool
}

// Workspace is one invocation's resolved view of its config files.
type Workspace struct {
	Flags
	Mode Mode
	// Opts are the options the app use cases take for this session.
	Opts app.Options
}

// New applies --chdir, the one flag that changes the process, checks that a
// --file can work as the whole config, and returns the workspace. It runs
// once per invocation, before any command logic.
func New(f Flags) (*Workspace, error) {
	if err := app.Chdir(f.Chdir); err != nil {
		return nil, err
	}
	if f.File != "" {
		if err := checkFile(f); err != nil {
			return nil, err
		}
	}
	return Describe(f), nil
}

// Describe returns the workspace the flags name without touching the
// process. New calls it once --chdir is applied.
func Describe(f Flags) *Workspace {
	ws := &Workspace{Flags: f, Mode: Merged}
	ws.Opts = app.Options{
		ConfigPath: f.ConfigPath,
		KeyPath:    f.KeyPath,
		NoLocal:    f.NoLocal,
		NoExpand:   f.NoExpand,
	}
	if f.File != "" {
		ws.Mode = SingleFile
		ws.Opts.ConfigPath = ""
		ws.Opts.NoLocal = false
		ws.Opts.FilePath = f.File
	}
	return ws
}

// GlobalPath is the user config this session reads.
func (ws *Workspace) GlobalPath() string { return store.GlobalPath(ws.ConfigPath) }

// LocalPath is the ./.enver.yaml layer of the current directory.
func (ws *Workspace) LocalPath() string { return store.LocalPath() }

// WriteTarget is the file mutators write: the --file file under --file, local
// by default, global under --global.
func (ws *Workspace) WriteTarget() string {
	switch {
	case ws.File != "":
		return ws.File
	case ws.Global:
		return ws.GlobalPath()
	}
	return ws.LocalPath()
}

// TargetLayer names the layer WriteTarget is.
func (ws *Workspace) TargetLayer() string {
	switch {
	case ws.File != "":
		return config.LayerFile
	case ws.Global:
		return config.LayerGlobal
	}
	return config.LayerLocal
}

// Remotes is the remote store this session reads and writes: the
// machine-wide one, or the --file's own beside it.
func (ws *Workspace) Remotes() store.Remotes {
	if ws.File != "" {
		return store.FileRemotes(ws.File)
	}
	return store.DefaultRemotes()
}

// checkFile checks that --file can work as the whole config. Conflicting
// layer flags and unusable paths are refused here, once, rather than per
// command.
func checkFile(f Flags) error {
	for _, conflict := range []struct {
		set  bool
		flag string
	}{
		{f.ConfigPath != "", "config"},
		{f.NoLocal, "no-local"},
		{f.Global, "global"},
	} {
		if conflict.set {
			return fmt.Errorf("--file cannot be combined with --%s: it is the whole config", conflict.flag)
		}
	}
	abs, err := filepath.Abs(f.File)
	if err != nil {
		return err
	}
	if info, err := os.Stat(abs); err == nil && info.IsDir() {
		return fmt.Errorf("--file %s is a directory; name a config file", abs)
	}
	// A missing parent is fine: a writer creates it, and a reader reports the
	// missing file. Only a parent path that is a file cannot work.
	for dir := filepath.Dir(abs); ; dir = filepath.Dir(dir) {
		if info, err := os.Stat(dir); err == nil {
			if !info.IsDir() {
				return fmt.Errorf("--file %s: %s is not a directory", abs, dir)
			}
			break
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	en := filepath.Join(filepath.Dir(abs), ".enver")
	if info, err := os.Stat(en); err == nil && !info.IsDir() {
		return fmt.Errorf("%s exists but is not a directory, so no content can be stored beside %s", en, abs)
	}
	return nil
}

type ctxKey struct{}

// WithContext returns ctx carrying ws.
func WithContext(ctx context.Context, ws *Workspace) context.Context {
	return context.WithValue(ctx, ctxKey{}, ws)
}

// FromContext returns the workspace ctx carries, or nil.
func FromContext(ctx context.Context) *Workspace {
	if ctx == nil {
		return nil
	}
	ws, _ := ctx.Value(ctxKey{}).(*Workspace)
	return ws
}
