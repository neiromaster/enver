package config

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/envname"
	"github.com/neiromaster/enver/internal/varsubst"
)

// Pulled content is someone else's file. A value from it reaches the child
// like any other, but it may not steer what runs or read what the user keeps
// secret:
//
//   - interpolation in a remote value sees only the profile's own keys, never
//     the process environment, and never a ~-marked or encrypted key;
//   - a remote value of a dangerous key (DangerousKey) is refused unless the
//     user's record for that remote lists the key under allow_keys.
//
// A violation is a PolicyError: the profile does not resolve.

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

// PolicyError refuses a profile whose remote values break the rules for
// pulled content; it leaves as a configuration error. Hint is what the user
// can do about it: the fact alone says what was refused.
type PolicyError struct {
	msg  string
	Hint apperr.Hint
}

func (e *PolicyError) Error() string { return e.msg }

// ExitCode names the class of this refusal: a problem in the configuration.
func (e *PolicyError) ExitCode() int { return int(apperr.Config) }

// NextStep is what the refusal suggests instead.
func (e *PolicyError) NextStep() apperr.Hint { return e.Hint }

// CheckRemoteKeys refuses r when a dangerous key's winning value came from a
// remote whose record in the user's files does not list it under allow_keys.
// A nested record answers to the top-level record that brought it in. Every
// refused key is named.
func (v StackView) CheckRemoteKeys(r Resolved) error {
	var refused []string
	records := v.Records()
	for _, k := range slices.Sorted(maps.Keys(r.Env)) {
		layer, ok := remoteLayerOf(r.Sources, k)
		if !ok || !DangerousKey(k) {
			continue
		}
		record, _ := RemoteName(layer)
		top, _, _ := strings.Cut(record, "/")
		if slices.ContainsFunc(records[top].AllowKeys, func(a string) bool { return strings.EqualFold(a, k) }) {
			continue
		}
		refused = append(refused, fmt.Sprintf("%s (%s)", k, layer))
	}
	if len(refused) == 0 {
		return nil
	}
	// The comment on topRecordOf names every entry of refused as "KEY
	// (remote:path)", so the record of the first one stands for the rest.
	return &PolicyError{
		msg:  fmt.Sprintf("remote content sets %s, which can change what runs", strings.Join(refused, ", ")),
		Hint: apperr.Hint{Text: fmt.Sprintf("patch the key in your layer, or list it under allow_keys of the %s record", topRecordOf(r.Sources, refused))},
	}
}

// topRecordOf names the top-level record of the first refused key, for the
// hint. Every entry of refused is "KEY (remote:path)".
func topRecordOf(sources map[string]Source, refused []string) string {
	k, _, _ := strings.Cut(refused[0], " ")
	layer, _ := remoteLayerOf(sources, k)
	record, _ := RemoteName(layer)
	top, _, _ := strings.Cut(record, "/")
	return top
}

// remoteLayerOf returns the layer label of k's winning entry when a remote
// supplied it.
func remoteLayerOf(sources map[string]Source, k string) (string, bool) {
	s, ok := envname.Get(sources, k)
	if !ok || !IsRemoteLayer(s.Layer) {
		return "", false
	}
	return s.Layer, true
}

// ExpandResolved expands $VAR references in r.Env by the rules of each
// value's layer: a user value reads the profile and osEnv, a remote value
// reads only the profile's non-secret keys (no ~ mark, not encrypted at rest).
// A remote value reaching a secret is a PolicyError naming both keys.
func ExpandResolved(r Resolved, osEnv map[string]string) (map[string]string, error) {
	out, err := varsubst.ExpandRules(r.Env, osEnv, varsubst.Rules{
		Restricted: func(k string) bool {
			_, ok := remoteLayerOf(r.Sources, k)
			return ok
		},
		Secret: func(k string) bool { return secretAtRest(r, k) },
	})
	var ref *varsubst.SecretRefError
	if errors.As(err, &ref) {
		layer, _ := remoteLayerOf(r.Sources, ref.Key)
		return nil, &PolicyError{
			msg:  fmt.Sprintf("remote value of %s (%s) references secret %s", ref.Key, layer, ref.Ref),
			Hint: apperr.Hint{Text: fmt.Sprintf("patch %s in your layer", ref.Key)},
		}
	}
	return out, err
}

// secretAtRest reports a key the user keeps secret: written with a ~ mark, or
// stored encrypted (before or after decryption replaced the value). A value
// in a format this build cannot read is ciphertext the user sealed all the
// same: not reading it is no reason to hand it to remote content.
func secretAtRest(r Resolved, k string) bool {
	if marked, _ := envname.Get(r.Marked, k); marked {
		return true
	}
	if enc, _ := envname.Get(r.Encrypted, k); enc {
		return true
	}
	v, _ := envname.Get(r.Env, k)
	return crypto.IsEncrypted(v) || crypto.ForeignEncPrefix(v) != ""
}
