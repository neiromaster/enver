package model

import (
	"slices"
	"strings"
)

// dangerousExact, dangerousPrefixes and dangerousSuffixes name the keys that
// steer which program runs or what it loads before its own code: a shell
// startup file, a preloaded library, an interpreter's module path, a proxy
// that sees all traffic. Matching ignores case on every platform.
var (
	dangerousExact = []string{
		// shells and the programs they hand off to
		"PATH", "PATHEXT", "COMSPEC", "SHELL", "HOME", "ENV", "BASH_ENV", "ZDOTDIR", "PROMPT_COMMAND",
		"EDITOR", "VISUAL", "PAGER", "MANPAGER", "BROWSER", "LESSOPEN", "LESSCLOSE",
		// interpreters, runtimes and build tools
		"NODE_OPTIONS", "NODE_PATH", "NODE_EXTRA_CA_CERTS", "NODE_TLS_REJECT_UNAUTHORIZED",
		"RUBYOPT", "RUBYLIB", "PERLLIB", "JAVA_TOOL_OPTIONS", "_JAVA_OPTIONS", "JDK_JAVA_OPTIONS",
		"RUSTC_WRAPPER", "GOFLAGS",
		// the C library and certificate bundles
		"GCONV_PATH", "CURL_CA_BUNDLE", "REQUESTS_CA_BUNDLE",
	}
	dangerousPrefixes = []string{
		"LD_", "DYLD_", "PYTHON", "PERL5", "GIT_", "SSL_CERT_", "XDG_",
		"NPM_CONFIG_", "CARGO_", "DOTNET_", "CORECLR_",
	}
	dangerousSuffixes = []string{"_PROXY"}
)

// DangerousKey reports whether name is a key remote content may set only with
// the user's leave (allow_keys).
func DangerousKey(name string) bool {
	upper := strings.ToUpper(name)
	if slices.Contains(dangerousExact, upper) {
		return true
	}
	for _, p := range dangerousPrefixes {
		if strings.HasPrefix(upper, p) {
			return true
		}
	}
	for _, s := range dangerousSuffixes {
		if strings.HasSuffix(upper, s) {
			return true
		}
	}
	return false
}
