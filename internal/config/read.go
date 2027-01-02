package config

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/model"
)

// Version identifies the bytes behind a working copy. A missing file differs
// from an empty one. The zero value means no prior working copy.
type Version struct {
	target string
	exists bool
	digest [sha256.Size]byte
}

// Keep .. intact until symlinks in the existing prefix have been followed.
func absolutePath(path string) (string, error) {
	if runtime.GOOS == "windows" {
		abs, err := filepath.Abs(path)
		if err != nil {
			return "", err
		}
		path = abs
	} else if !filepath.IsAbs(path) {
		cwd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		path = cwd + "/" + path
	}
	return path, nil
}

// A dangling link can itself name a missing tree, so peel only missing names.
func canonicalTarget(path string) (string, error) {
	path, err := absolutePath(path)
	if err != nil {
		return "", err
	}
	var tail string
	for links := 0; ; {
		info, err := os.Lstat(path)
		if err == nil && info.Mode()&os.ModeSymlink == 0 {
			real, err := filepath.EvalSymlinks(path)
			if err != nil {
				return "", err
			}
			return filepath.Join(real, tail), nil
		}
		dir, name := filepath.Split(path)
		if err == nil {
			if links == 40 {
				return "", fmt.Errorf("too many levels of symbolic links: %s", path)
			}
			link, err := os.Readlink(path)
			if err != nil {
				return "", err
			}
			if !filepath.IsAbs(link) {
				link = dir + link
			}
			path = link
			links++
			continue
		}
		if !os.IsNotExist(err) || name == "" || name == ".." {
			return "", err
		}
		tail = filepath.Join(name, tail)
		path = dir
		for len(path) > len(filepath.VolumeName(path))+1 && os.IsPathSeparator(path[len(path)-1]) {
			path = path[:len(path)-1]
		}
	}
}

func ReadDocument(path string) ([]byte, Version, error) {
	target, err := canonicalTarget(path)
	if err != nil {
		return nil, Version{}, err
	}
	data, version, err := readDocumentBytes(path, target)
	if err == nil && path != target {
		_, physical, err := readDocumentBytes(target, target)
		if err != nil {
			return nil, Version{}, err
		}
		if version != physical {
			return nil, Version{}, versionConflict(path)
		}
	}
	return data, version, err
}

func readDocumentBytes(path, target string) ([]byte, Version, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, Version{target: target}, nil
	}
	if err != nil {
		return nil, Version{}, apperr.Wrap(err, apperr.Config, fmt.Sprintf("read %s", path))
	}
	return data, Version{target: target, exists: true, digest: sha256.Sum256(data)}, nil
}

func versionConflict(path string) error {
	return apperr.New(apperr.Config, fmt.Sprintf("%s changed since it was opened; reopen it and try again", path))
}

func (v Version) Check(path string, current Version) error {
	if v.target != "" && v != current {
		return versionConflict(path)
	}
	return nil
}

func (v Version) read(path string) ([]byte, Version, error) {
	data, current, err := ReadDocument(path)
	if err == nil {
		if err := v.Check(path, current); err != nil {
			return nil, Version{}, err
		}
	}
	return data, current, err
}

func ReadTargetAt(path string, explicit bool, expected Version) (Config, Version, error) {
	data, v, err := expected.read(path)
	if err != nil {
		return Config{}, Version{}, err
	}
	if !v.exists {
		return Config{}, v, nil
	}
	if explicit {
		doc, err := model.DecodeFile(data, path)
		if err != nil {
			return Config{}, Version{}, err
		}
		return FromModel(doc), v, nil
	}
	cfg, err := parseConfig(path, data)
	return cfg, v, err
}

// ReadProfile loads one profile from the file at path, including its comments
// and whether the file names it default. ok is false (no error) if file or
// profile is absent. An empty file is an empty config, matching the struct path.
func ReadProfile(path, name string) (p Profile, isDefault bool, ok bool, err error) {
	return ReadTargetProfile(path, name, false)
}

func ReadTargetProfile(path, name string, explicit bool) (p Profile, isDefault bool, ok bool, err error) {
	cfg, err := LoadTarget(path, explicit)
	if err != nil {
		return Profile{}, false, false, err
	}
	if cfg.Default == name {
		isDefault = true
	}
	prof, ok := cfg.Profiles[name]
	if !ok {
		return Profile{}, isDefault, false, nil
	}
	return prof, isDefault, true, nil
}
