package runner

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

var errShimSelf = errors.New("command resolves to the shim itself; use the real command's absolute path or a different shim name")

// CheckShimTarget searches in lookup order after creating the destination
// directory, so PATH aliases already resolve as they will after installation.
func CheckShimTarget(target, command string) error {
	parent, err := os.Stat(filepath.Dir(target))
	if err != nil {
		return err
	}
	dirs := filepath.SplitList(os.Getenv("PATH"))
	explicitDir, name := filepath.Split(command)
	if explicitDir != "" {
		dirs = []string{explicitDir}
	}
	names := shimCandidates(name)
	for _, dir := range dirs {
		if dir == "" && runtime.GOOS == "windows" {
			continue
		}
		if explicitDir == "" {
			dir, err = filepath.Abs(dir)
			if err != nil {
				return err
			}
		}
		for _, name := range names {
			// An explicit path goes to exec unchanged, including symlink/.. components.
			candidate := explicitDir + name
			if explicitDir == "" {
				candidate = filepath.Join(dir, name)
			}
			self, err := futureShim(candidate, target, parent)
			if err != nil {
				return err
			}
			if self {
				return errShimSelf
			}
			if runtime.GOOS == "windows" {
				if fi, err := os.Stat(candidate); err == nil && !fi.IsDir() { //nolint:gosec // lookup explicitly searches the caller's PATH
					return nil
				}
			} else if _, err := exec.LookPath(candidate); err == nil {
				return nil
			}
		}
	}
	return nil
}

// A Windows lookup tries an explicit extension first, then PATHEXT in order.
func shimCandidates(command string) []string {
	if runtime.GOOS != "windows" {
		return []string{command}
	}
	exts := os.Getenv("PATHEXT")
	if exts == "" {
		exts = ".COM;.EXE;.BAT;.CMD"
	}
	var names []string
	if filepath.Ext(command) != "" {
		names = append(names, command)
	}
	for ext := range strings.SplitSeq(exts, ";") {
		if ext == "" {
			continue
		}
		if !strings.HasPrefix(ext, ".") {
			ext = "." + ext
		}
		names = append(names, command+ext)
	}
	return names
}

// Compare directory entries rather than existing inodes: replacing one
// hard link leaves the other name pointing at the original executable.
func futureShim(candidate, target string, parent os.FileInfo) (bool, error) {
	for range 40 {
		// Split preserves link/.. in explicit paths until the OS resolves it.
		dir, name := filepath.Split(candidate)
		if dir == "" {
			dir = "." + string(filepath.Separator)
		}
		base := filepath.Base(target)
		if strings.EqualFold(name, base) {
			if info, err := os.Stat(dir); err == nil && os.SameFile(info, parent) { //nolint:gosec // compare aliases of caller-selected directories
				if name == base || runtime.GOOS == "windows" {
					return true, nil
				}
				fold, err := foldsCase(filepath.Dir(target))
				if fold || err != nil {
					return fold, err
				}
			}
		}
		link, err := os.Readlink(candidate)
		if err != nil {
			return false, nil
		}
		if !filepath.IsAbs(link) {
			link = dir + link
		}
		candidate = link
	}
	return false, nil
}

// Case sensitivity belongs to the destination filesystem, not the OS.
func foldsCase(dir string) (bool, error) {
	f, err := os.CreateTemp(dir, ".shim-*")
	if err != nil {
		return false, err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if err := f.Close(); err != nil {
		return false, err
	}
	alternate := filepath.Join(dir, strings.ToUpper(filepath.Base(f.Name())))
	_, err = os.Lstat(alternate)
	if os.IsNotExist(err) {
		return false, nil
	}
	return err == nil, err
}
