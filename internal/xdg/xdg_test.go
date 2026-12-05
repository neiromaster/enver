package xdg

import (
	"errors"
	"path/filepath"
	"testing"
)

func env(vars map[string]string) func(string) string {
	return func(k string) string { return vars[k] }
}

func home(dir string, err error) func() (string, error) {
	return func() (string, error) { return dir, err }
}

func TestConfigHomeUsesTheProcess(t *testing.T) {
	// t.TempDir is absolute on every platform, unlike a "/xdg" literal that
	// Windows filepath.IsAbs rejects (no volume).
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	if got := ConfigHome(); got != xdg {
		t.Fatalf("ConfigHome with XDG set = %q, want %q", got, xdg)
	}
}

func TestConfigHomeLadder(t *testing.T) {
	t.Parallel()
	xdg := t.TempDir()
	cases := []struct {
		name string
		env  map[string]string
		home func() (string, error)
		want string
	}{
		{"XDG_CONFIG_HOME wins", map[string]string{"XDG_CONFIG_HOME": xdg, "HOME": "/env/home"}, home("/stub/home", nil), xdg},
		{"HOME next", map[string]string{"HOME": "/env/home"}, home("/stub/home", nil), filepath.Join("/env/home", ".config")},
		{"platform home", nil, home("/home/u", nil), filepath.Join("/home/u", ".config")},
		{"Windows home", nil, home(`C:\Users\u`, nil), filepath.Join(`C:\Users\u`, ".config")},
		{"no home at all", nil, home("", errors.New("home is not set")), filepath.Join("/", ".config")},
		// A relative XDG_CONFIG_HOME is ignored per the basedir spec — only
		// absolute values count — so a stray relative setting cannot relocate
		// the config (and the key file) into the working directory.
		{"relative XDG ignored", map[string]string{"XDG_CONFIG_HOME": "enver-cfg", "HOME": "/env/home"}, home("/stub/home", nil), filepath.Join("/env/home", ".config")},
	}
	for _, c := range cases {
		if got := configHome(env(c.env), c.home); got != c.want {
			t.Errorf("%s: configHome = %q, want %q", c.name, got, c.want)
		}
	}
}
