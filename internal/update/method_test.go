package update

import (
	"os"
	"path/filepath"
	"testing"
)

// fakeSystem finds nothing and runs nothing; a case sets what it needs.
func fakeSystem() System {
	return System{
		LookPath: func(string) (string, error) { return "", os.ErrNotExist },
		Run:      func(string, ...string) bool { return false },
		Output:   func(string, ...string) (string, error) { return "", os.ErrNotExist },
		GoBinDir: func() (string, bool) { return "", false },
	}
}

func TestResolveMethod(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		exe   string
		setup func(s *System)
		want  Method
	}{
		{
			name: "npm path",
			exe:  filepath.Join("home", "u", "node_modules", "@enver-go", "enver-darwin-arm64", "bin", "enver"),
			setup: func(s *System) {
				s.LookPath = func(string) (string, error) { return "", os.ErrNotExist }
				s.Run = func(string, ...string) bool { return false }
			},
			want: MethodNPM,
		},
		{
			name: "brew installed",
			exe:  filepath.Join("/opt", "homebrew", "Cellar", "enver", "0.9.1", "bin", "enver"),
			setup: func(s *System) {
				s.LookPath = func(string) (string, error) { return "/opt/homebrew/bin/brew", nil }
				s.Run = func(name string, args ...string) bool {
					return name == "/opt/homebrew/bin/brew" && len(args) == 2 &&
						args[0] == "list" && args[1] == "enver"
				}
				s.Output = func(name string, args ...string) (string, error) { return "/opt/homebrew", nil }
			},
			want: MethodBrew,
		},
		{
			name: "brew installed but exe elsewhere",
			exe:  filepath.Join("/home", "u", ".local", "bin", "enver"),
			setup: func(s *System) {
				s.LookPath = func(string) (string, error) { return "/opt/homebrew/bin/brew", nil }
				s.Run = func(name string, args ...string) bool {
					return name == "/opt/homebrew/bin/brew" && len(args) == 2 &&
						args[0] == "list" && args[1] == "enver"
				}
				s.Output = func(name string, args ...string) (string, error) { return "/opt/homebrew", nil }
				s.GoBinDir = func() (string, bool) { return filepath.Join("/home", "u", "go", "bin"), true }
			},
			want: MethodDirect,
		},
		{
			name: "go bin",
			exe:  filepath.Join("home", "u", "go", "bin", "enver"),
			setup: func(s *System) {
				s.LookPath = func(string) (string, error) { return "", os.ErrNotExist }
				s.Run = func(string, ...string) bool { return false }
				s.GoBinDir = func() (string, bool) { return filepath.Join("home", "u", "go", "bin"), true }
			},
			want: MethodGo,
		},
		{
			name: "direct",
			exe:  filepath.Join("usr", "local", "bin", "enver"),
			setup: func(s *System) {
				s.LookPath = func(string) (string, error) { return "", os.ErrNotExist }
				s.Run = func(string, ...string) bool { return false }
				s.GoBinDir = func() (string, bool) { return filepath.Join("home", "u", "go", "bin"), true }
			},
			want: MethodDirect,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := fakeSystem()
			if c.setup != nil {
				c.setup(&s)
			}
			if got := s.ResolveMethod(c.exe); got != c.want {
				t.Errorf("ResolveMethod(%s) = %v, want %v", c.exe, got, c.want)
			}
		})
	}
}

// TestMethodFromPath pins the path-only install detection and proves it runs
// nothing: every command hook fails the test if called.
func TestMethodFromPath(t *testing.T) {
	t.Parallel()
	gobin := filepath.Join("/home", "u", "go", "bin")
	cases := []struct {
		name string
		exe  string
		want Method
	}{
		{name: "npm path", exe: filepath.Join("/home", "u", "node_modules", "@enver-go", "enver-darwin-arm64", "bin", "enver"), want: MethodNPM},
		{name: "brew cask", exe: filepath.Join("/opt", "homebrew", "Caskroom", "enver", "0.20.0", "enver"), want: MethodBrew},
		{name: "brew cask linux", exe: filepath.Join("/home", "linuxbrew", ".linuxbrew", "Caskroom", "enver", "0.20.0", "enver"), want: MethodBrew},
		{name: "brew formula", exe: filepath.Join("/opt", "homebrew", "Cellar", "enver", "0.9.1", "bin", "enver"), want: MethodBrew},
		{name: "go bin", exe: filepath.Join(gobin, "enver"), want: MethodGo},
		{name: "direct", exe: filepath.Join("/usr", "local", "bin", "enver"), want: MethodDirect},
		{name: "other cellar package", exe: filepath.Join("/opt", "homebrew", "Cellar", "other", "1.0", "bin", "enver"), want: MethodDirect},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := System{
				LookPath: func(string) (string, error) { t.Fatal("MethodFromPath looked a command up"); return "", nil },
				Run:      func(string, ...string) bool { t.Fatal("MethodFromPath ran a command"); return false },
				Output:   func(string, ...string) (string, error) { t.Fatal("MethodFromPath ran a command"); return "", nil },
				GoBinDir: func() (string, bool) { return gobin, true },
			}
			if got := s.MethodFromPath(c.exe); got != c.want {
				t.Errorf("MethodFromPath(%s) = %v, want %v", c.exe, got, c.want)
			}
		})
	}
}

func TestNPMCommandGlobal(t *testing.T) {
	gbin := filepath.Join("home", "u", "npm", "global")
	exe := filepath.Join(gbin, "@enver-go", "enver-darwin-arm64", "bin", "enver")
	t.Parallel()
	s := fakeSystem()
	s.Output = func(name string, args ...string) (string, error) { return gbin, nil }

	name, args, ok := s.Command(MethodNPM, exe)
	if !ok {
		t.Fatal("global npm detected as not manageable")
	}
	if name != "npm" || len(args) != 3 || args[0] != "update" || args[1] != "-g" || args[2] != "@enver-go/enver" {
		t.Errorf("global npm command = %s %v, want npm update -g @enver-go/enver", name, args)
	}
}

func TestNPMCommandLocal(t *testing.T) {
	proj := filepath.Join("work", "project")
	exe := filepath.Join(proj, "node_modules", "@enver-go", "enver-darwin-arm64", "bin", "enver")
	t.Parallel()
	s := fakeSystem()
	s.Output = func(name string, args ...string) (string, error) { return "", os.ErrNotExist }

	name, args, ok := s.Command(MethodNPM, exe)
	if !ok {
		t.Fatal("local npm detected as not manageable")
	}
	if name != "npm" || len(args) != 4 || args[2] != "--prefix" || args[3] != proj {
		t.Errorf("local npm command = %s %v, want --prefix %s", name, args, proj)
	}
}

func TestDirectHasNoCommand(t *testing.T) {
	if _, _, ok := fakeSystem().Command(MethodDirect, "/some/bin/enver"); ok {
		t.Fatal("direct install must not delegate")
	}
}
