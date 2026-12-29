package update

import (
	"go/build"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Method identifies how enver was installed.
type Method int

const (
	// MethodDirect is a binary installed outside any package manager.
	MethodDirect Method = iota
	// MethodNPM is an npm install (@enver-go/enver).
	MethodNPM
	// MethodBrew is a Homebrew install of the enver cask.
	MethodBrew
	// MethodGo is a go install github.com/neiromaster/enver/cmd/enver.
	MethodGo
)

func (m Method) String() string {
	switch m {
	case MethodNPM:
		return "npm"
	case MethodBrew:
		return "brew"
	case MethodGo:
		return "go"
	default:
		return "direct"
	}
}

// System is what install detection asks the machine: commands on PATH, the
// go install directory, and the output of package-manager commands. Tests supply
// their own; DefaultSystem asks the real one.
type System struct {
	LookPath func(file string) (string, error)
	// Run reports whether a command completed with exit status 0.
	Run func(name string, args ...string) bool
	// Output runs a command and returns its trimmed stdout.
	Output func(name string, args ...string) (string, error)
	// GoBinDir returns where `go install` writes binaries.
	GoBinDir func() (string, bool)
}

// DefaultSystem asks the real machine.
func DefaultSystem() System {
	return System{
		LookPath: exec.LookPath,
		Run: func(name string, args ...string) bool {
			return exec.Command(name, args...).Run() == nil
		},
		Output: func(name string, args ...string) (string, error) {
			out, err := exec.Command(name, args...).Output()
			return strings.TrimSpace(string(out)), err
		},
		GoBinDir: func() (string, bool) {
			if g := os.Getenv("GOBIN"); g != "" {
				return g, true
			}
			if gopath := build.Default.GOPATH; gopath != "" {
				return filepath.Join(gopath, "bin"), true
			}
			return "", false
		},
	}
}

// brewPath returns the brew binary: the one on PATH, else the two standard
// Homebrew prefixes.
func (s System) brewPath() string {
	if p, err := s.LookPath("brew"); err == nil {
		return p
	}
	for _, p := range []string{"/opt/homebrew/bin/brew", "/usr/local/bin/brew"} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

// ResolveMethod reports how the binary at exe was installed. exe must be the
// symlink-resolved executable path (see cmd/enver execPath).
func (s System) ResolveMethod(exe string) Method {
	if strings.Contains(filepath.ToSlash(exe), "/node_modules/@enver-go") {
		return MethodNPM
	}
	if b := s.brewPath(); b != "" && s.Run(b, "list", "enver") {
		if prefix, err := s.Output(b, "--prefix"); err == nil && within(prefix, exe) {
			return MethodBrew
		}
	}
	if dir, ok := s.GoBinDir(); ok && within(dir, exe) {
		return MethodGo
	}
	return MethodDirect
}

// MethodFromPath reports how the binary at exe was installed from its
// location alone. It runs no command: a package manager's first call can go
// to the network or take seconds, which a read-only report must not do.
// exe must be the symlink-resolved executable path.
func (s System) MethodFromPath(exe string) Method {
	slash := filepath.ToSlash(exe)
	if strings.Contains(slash, "/node_modules/@enver-go") {
		return MethodNPM
	}
	if strings.Contains(slash, "/Cellar/enver/") || strings.Contains(slash, "/Caskroom/enver/") {
		return MethodBrew
	}
	if dir, ok := s.GoBinDir(); ok && within(dir, exe) {
		return MethodGo
	}
	return MethodDirect
}

// within reports whether path is inside dir.
func within(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// Command returns the owning package manager's update invocation for this
// install; ok is false for MethodDirect, which requires a manual update.
func (s System) Command(m Method, exe string) (name string, args []string, ok bool) {
	switch m {
	case MethodNPM:
		return s.npmCommand(exe)
	case MethodBrew:
		return "brew", []string{"upgrade", "enver"}, true
	case MethodGo:
		return "go", []string{"install", "github.com/neiromaster/enver/cmd/enver@latest"}, true
	default:
		return "", nil, false
	}
}

// npmCommand decides global vs local: a global install lives under `npm root
// -g`; anything else under node_modules is a local install whose project root
// is the path before /node_modules/.
func (s System) npmCommand(exe string) (string, []string, bool) {
	if g, err := s.Output("npm", "root", "-g"); err == nil && withinPrefix(g, exe) {
		return "npm", []string{"update", "-g", "@enver-go/enver"}, true
	}
	i := strings.Index(filepath.ToSlash(exe), "/node_modules/")
	if i < 0 {
		return "", nil, false
	}
	projectRoot := filepath.FromSlash(filepath.ToSlash(exe)[:i])
	return "npm", []string{"update", "@enver-go/enver", "--prefix", projectRoot}, true
}

// withinPrefix reports whether path is inside dir, slash-normalized (so the
// npm root -g result compares correctly on Windows too).
func withinPrefix(dir, path string) bool {
	dir = strings.TrimSuffix(filepath.ToSlash(dir), "/")
	path = filepath.ToSlash(path)
	return path == dir || strings.HasPrefix(path, dir+"/")
}
