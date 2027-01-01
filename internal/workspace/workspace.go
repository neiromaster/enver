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
	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/crypto"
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
	// Local pins writes to ./.enver.yaml, as Global pins them to the user
	// config.
	Local bool
}

// Workspace is one invocation's resolved view of its config files.
type Workspace struct {
	Flags
	Mode Mode
	// Opts are the options the app use cases take for this session.
	Opts app.Options
	// Resolved marks Global/Local as chosen by TargetFor rather than typed:
	// a hint repeats only the scope flag the user gave.
	Resolved bool
}

// New applies --chdir, the one flag that changes the process, checks that a
// --file can work as the whole config, and returns the workspace. It runs
// once per invocation, before any command logic. Every refusal here is about
// the flags themselves, so it is a usage mistake.
func New(f Flags) (*Workspace, error) {
	ws, err := newWorkspace(f)
	if err != nil {
		return nil, apperr.Wrap(err, apperr.Usage, err.Error())
	}
	return ws, nil
}

func newWorkspace(f Flags) (*Workspace, error) {
	if err := app.Chdir(f.Chdir); err != nil {
		return nil, err
	}
	if f.Global && f.Local {
		return nil, fmt.Errorf("--local and --global are mutually exclusive")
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

// CryptScan is what keygen needs to know about the encrypted values of the
// configs this session reads: the global and local configs always take part,
// and a --file file joins them, because the key cache is machine-wide and a
// new key is judged against every config's ciphertext, not just the one the
// command names.
func (ws *Workspace) CryptScan() (app.CryptScan, error) {
	var salts crypto.SaltScan
	var explicit os.FileInfo
	if ws.File != "" {
		explicit, _ = os.Stat(ws.File)
	}
	// Keep the first sample in global/local/file order even when --file
	// names a layer through an alias.
	scanned := false
	for _, path := range []string{ws.GlobalPath(), ws.LocalPath(), ws.File} {
		if path == "" {
			continue
		}
		isFile := path == ws.File
		if !isFile && explicit != nil {
			info, err := os.Stat(path)
			isFile = err == nil && os.SameFile(info, explicit)
		}
		if isFile {
			if scanned {
				continue
			}
			scanned = true
			path = ws.File
		}
		if err := config.ScanTargetCrypt(path, &salts, isFile); err != nil {
			return app.CryptScan{}, err
		}
	}
	salt, params, sample := salts.Result()
	return app.CryptScan{Salt: salt, Params: params, Sample: sample}, nil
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

// Chooser asks the user which of the files holding profile name a write
// should go to, returning the index into paths. nil means there is no one to
// ask.
type Chooser func(name string, paths []string) (int, error)

// TargetFor answers where a write to profile name goes and returns the
// workspace scoped to that file:
//
//   - --file: the file; --global or --local: that layer;
//   - a profile one user layer holds: that layer;
//   - a profile both hold: choose asks, and without a chooser it is an error
//     naming both files;
//   - anything else — a new profile, a patch copy of remote content, or no
//     name at all: the user config.
//
// --no-local hides ./.enver.yaml from the lookup, as it does from reads.
func (ws *Workspace) TargetFor(name string, choose Chooser) (*Workspace, error) {
	if ws.File != "" || ws.Global || ws.Local {
		return ws, nil
	}
	global, local := ws.GlobalPath(), ws.LocalPath()
	inGlobal, inLocal := false, false
	if name != "" {
		var err error
		if inGlobal, err = declares(global, name); err != nil {
			return nil, err
		}
		if !ws.NoLocal {
			if inLocal, err = declares(local, name); err != nil {
				return nil, err
			}
		}
	}
	switch {
	case inGlobal && inLocal:
		if choose == nil {
			return nil, &BothLayersError{Name: name, Global: global, Local: local}
		}
		i, err := choose(name, []string{global, local})
		if err != nil {
			return nil, err
		}
		return ws.Scoped(i == 0), nil
	case inLocal:
		return ws.Scoped(false), nil
	}
	return ws.Scoped(true), nil
}

// BothLayersError reports a profile both user layers hold when there is no
// one to ask which to write.
type BothLayersError struct {
	Name, Global, Local string
}

func (e *BothLayersError) Error() string {
	return fmt.Sprintf("profile %q exists in both %s and %s; pass --local or --global", e.Name, e.Global, e.Local)
}

// Scoped returns a copy of ws pinned to the user config or the local file.
func (ws *Workspace) Scoped(global bool) *Workspace {
	c := *ws
	c.Global, c.Local = global, !global
	c.Resolved = true
	return &c
}

func declares(path, name string) (bool, error) {
	cfg, err := config.LoadFile(path)
	if err != nil {
		return false, err
	}
	_, ok := cfg.Profiles[name]
	return ok, nil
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
		{f.Local, "local"},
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
