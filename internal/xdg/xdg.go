// Package xdg resolves the XDG locations shared by the config path and the
// key-file path, so the two ladders cannot drift.
package xdg

import (
	"os"
	"path/filepath"
)

// ConfigHome returns the XDG config home: $XDG_CONFIG_HOME when set to an
// absolute path (the basedir spec ignores relative values), else
// $HOME/.config, falling back to the platform home directory from
// os.UserHomeDir (%USERPROFILE% on Windows) when $HOME is unset. A missing
// home falls back to "/" so the result stays an absolute path either way.
func ConfigHome() string {
	return configHome(os.Getenv, os.UserHomeDir)
}

// configHome is ConfigHome over an environment and a platform home lookup,
// so tests drive both without touching the process.
func configHome(getenv func(string) string, homeDir func() (string, error)) string {
	if x := getenv("XDG_CONFIG_HOME"); x != "" && filepath.IsAbs(x) {
		return x
	}
	if home := getenv("HOME"); home != "" {
		return filepath.Join(home, ".config")
	}
	home, err := homeDir()
	if err != nil || home == "" {
		home = "/"
	}
	return filepath.Join(home, ".config")
}
