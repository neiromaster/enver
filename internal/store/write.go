package store

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Kind tells Write what a file holds, which decides how its mode is treated.
type Kind int

const (
	// Config is a config file or remote content: it may hold plaintext
	// secrets, so a new one is private, but an existing file keeps whatever
	// mode its owner chose.
	Config Kind = iota
	// Secret always holds secret material — the key cache, a decrypted
	// export — so an existing file that others can read is tightened too.
	Secret
	// Shim is an executable wrapper, never written through a final link.
	Shim
	// remote is fetched content and its state sidecar; Remotes.Write is the
	// only way to write it, since the store root is part of the check.
	remote
)

func (k Kind) String() string {
	switch k {
	case Secret:
		return "secret"
	case Shim:
		return "shim"
	case remote:
		return "remote"
	}
	return "config"
}

const (
	newFileMode os.FileMode = 0o600
	newDirMode  os.FileMode = 0o700
)

// EnsureDir creates missing directories with the same permissions as Write.
func EnsureDir(dir string) error { return os.MkdirAll(dir, newDirMode) }

// Write replaces path with data atomically: the bytes go to a temp file in
// the same directory, which is synced and renamed over the target, and the
// directory is synced after (not on Windows). A reader sees the old content
// or the new, never a torn file, and a failed write leaves the old content.
//
// A Shim is installed executable (0755) and refuses a final link.
// Otherwise a new file is created 0600 and missing directories 0700. An existing file
// keeps its mode, except that a Secret file others can read is narrowed to
// 0600. For Config and Secret, a symlink at path is followed: the link's
// target is written and the link stays, so a config kept in a dotfiles repo
// is not replaced by a copy. Remote content goes through Remotes.Write, which
// never follows links.
func Write(path string, data []byte, kind Kind) error {
	if kind != remote && kind != Shim {
		var err error
		if path, err = ResolveLink(path, nil); err != nil {
			return err
		}
	}
	dir := filepath.Dir(path)
	if err := EnsureDir(dir); err != nil {
		return err
	}
	mode := newFileMode
	if kind == Shim {
		fi, err := os.Lstat(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err == nil && fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return errors.New("refusing to install a shim over a link")
		}
		mode = 0o755
	} else if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
		if kind == Secret && mode&0o077 != 0 {
			mode = newFileMode
		}
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	committed = true
	return syncDir(dir)
}

// WriteIfChanged is Write for an edit that may change nothing: data equal to
// the bytes already on disk leaves the file, and its modtime, alone.
func WriteIfChanged(path string, data []byte, kind Kind) error {
	current, err := os.ReadFile(path)
	switch {
	case err == nil && bytes.Equal(current, data):
		return nil
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return err
	}
	return Write(path, data, kind)
}

// TightenSecret restricts the file whose contents the caller verified, even if
// a link or directory entry has since changed.
func TightenSecret(f *os.File) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("expected a regular secret file")
	}
	if info.Mode().Perm()&0o077 == 0 {
		return nil
	}
	return f.Chmod(newFileMode)
}

// OthersCanRead reports a file's mode and whether users other than its owner
// can read it. Always false on Windows, where POSIX mode bits say nothing
// about access, and for a file that cannot be stat'ed.
func OthersCanRead(path string) (os.FileMode, bool) {
	if runtime.GOOS == "windows" {
		return 0, false
	}
	fi, err := os.Stat(path)
	if err != nil {
		return 0, false
	}
	mode := fi.Mode().Perm()
	return mode, mode&0o044 != 0
}

// ResolveLink follows a chain of symlinks at path to the file they name,
// which may not exist yet. A path that is not a link is returned unchanged.
// If non-nil, check may reject any hop, including the final destination.
func ResolveLink(path string, check func(string) error) (string, error) {
	for range 40 {
		if check != nil {
			if err := check(path); err != nil {
				return "", err
			}
		}
		fi, err := os.Lstat(path)
		if err != nil || fi.Mode()&os.ModeSymlink == 0 {
			return path, nil
		}
		target, err := os.Readlink(path)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(path), target)
		}
		path = target
	}
	return "", errors.New("too many levels of symbolic links: " + path)
}

// WithLock serializes cache publication across processes. A deletion in a
// store that doesn't exist is already complete.
func (r Remotes) WithLock(create bool, write func() error) error {
	root := r.Root()
	if err := refuseStoreLinks(root, root); err != nil {
		return err
	}
	if create {
		if err := EnsureDir(root); err != nil {
			return err
		}
	} else if _, err := os.Stat(root); os.IsNotExist(err) {
		return nil
	}
	return WithDirLock(root, write)
}

// Write stores fetched content or a state sidecar at path inside r. The store
// can sit in a cloned repository, so its symlinks are not the user's: a link
// at path is replaced rather than followed, and a link among the store's
// directories, the store root itself, or the .enver directory a per-file
// store sits in is refused — following one would let a repository steer
// fetched content to any path the user can write.
func (r Remotes) Write(path string, data []byte) error {
	if err := refuseStoreLinks(r.Root(), path); err != nil {
		return err
	}
	return Write(path, data, remote)
}

func refuseStoreLinks(dir, path string) error {
	root := filepath.Clean(dir)
	dirs := []string{root}
	for d := filepath.Dir(filepath.Clean(path)); d != root; d = filepath.Dir(d) {
		rel, err := filepath.Rel(root, d)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			break
		}
		dirs = append(dirs, d)
	}
	if parent := filepath.Dir(root); filepath.Base(parent) == ".enver" {
		dirs = append(dirs, parent)
	}
	for _, d := range dirs {
		fi, err := os.Lstat(d)
		if err != nil {
			continue
		}
		// Go reports a Windows junction or other reparse point as irregular
		// rather than as a symlink; it redirects just the same.
		if fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return fmt.Errorf("refusing to write remote content through the link %s", d)
		}
	}
	return nil
}

func syncDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	return d.Sync()
}
