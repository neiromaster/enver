// Package app holds the shared run and resolve logic behind the enver
// commands.
package app

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/envname"
	"github.com/neiromaster/enver/internal/keys"
	"github.com/neiromaster/enver/internal/runner"
	"github.com/neiromaster/enver/internal/store"
)

// Options carries the flags shared by the enver commands.
type Options struct {
	ConfigPath string
	KeyPath    string
	NoLocal    bool
	NoExpand   bool // skip $VAR interpolation
	// FilePath names one config file to work on as the whole config: reads come
	// from it and the content pulled for it, and no user layer contributes.
	// Setting it makes ConfigPath and NoLocal meaningless.
	FilePath string
	// TolerateMissingKey degrades an absent key to a per-key report instead of
	// a failure. Only an interactive view that works on the config may set it:
	// a child process, a machine consumer and a display that prints a profile
	// started with unreadable values fail somewhere else, so they refuse.
	TolerateMissingKey bool
	// TolerateRemoteWrongKey degrades a decrypt failure on a value a remote
	// supplied to a per-key report instead of failing the whole profile: such
	// ciphertext most likely belongs to its author's key, so it is a value to
	// patch rather than a key mismatch about the user's own file. Only a display
	// path may set it; the exec and export paths refuse instead.
	TolerateRemoteWrongKey bool

	// The terminal and the output sinks the CLI supplies; use cases never
	// touch the terminal or print advisories themselves.
	//
	// Interactive reports whether a prompt can be shown; nil means it cannot.
	Interactive func() bool
	// Prompt reads a hidden passphrase.
	Prompt func(prompt string) (string, error)
	// Keychain is the system keychain the key chain reads; nil means the run
	// has no keychain and the chain moves on to the key file.
	Keychain keys.Keychain
	// Ask asks a yes/no question on a terminal, returning def when the user
	// just presses Enter. It is asked before a key recovered from a passphrase
	// is stored. nil skips the question and stores nothing.
	Ask func(msg string, def bool) (bool, error)
	// Choose asks which protection a new key gets: true for a random key,
	// false for a passphrase. keygen asks it on a terminal when --random was
	// not given. nil goes straight to the passphrase.
	Choose func() (random bool, err error)
	// Warn receives the advisories a merged load collects: content pulled
	// from a source its record no longer points at, content no record
	// declares, and bare-name fold collisions. nil drops them, which is what
	// a shell completion wants.
	Warn func(warnings []config.Warning)
	// Notice receives one-line notes about side effects the user did not ask
	// for by name, such as a key cached after passphrase recovery.
	Notice func(msg string)
	// NoticeWithHint receives a note that has a next step: what happened,
	// and the command to run. The one who prints puts the flags of the
	// session into the command and gives each of the two lines its own
	// prefix. nil drops them.
	NoticeWithHint func(msg string, hint apperr.Hint)
	// TrustAsk asks whether to trust a ./.enver.yaml the user has not
	// allowed. nil skips such a file with a notice instead: the CLI sets it
	// only on a terminal, and never for machine output or completion.
	TrustAsk config.TrustAsk
	// Launch starts the child: the command, its environment, the environment
	// its program is looked up by, the profile label, and the writer a start
	// that fails for good explains itself on. nil is the real launcher. A
	// failure the launcher can return comes back from Run as an error.
	Launch func(cmdArgs, env, lookup []string, profile string, execErr io.Writer) (int, error)
	// LaunchErr receives the reason of a start that failed for good. nil
	// drops it.
	LaunchErr io.Writer
	// LaunchNote receives what the run has to say right before the child
	// starts, as plain text: warning says whether it is a warning or a note.
	// It is the launch's own sink, apart from Warn and Notice, which belong to
	// the session: the load and the key resolution report on those, and a
	// command that prints its launch's lines under its own name must not move
	// theirs. nil drops them.
	LaunchNote func(warning bool, text string)
}

func (o Options) interactive() bool { return o.Interactive != nil && o.Interactive() }

func (o Options) notice(msg string) {
	if o.Notice != nil {
		o.Notice(msg)
	}
}

// noticeWithHint says one thing that has a next step, when anyone listens.
func (o Options) noticeWithHint(msg string, hint apperr.Hint) {
	if o.NoticeWithHint != nil {
		o.NoticeWithHint(msg, hint)
	}
}

// ErrNoKey reports that a key is needed and none was found: encrypted values
// are in play, but no --key, ENVER_KEY, or key file resolved one, and a
// passphrase cannot be recovered without a prompt. It is the absence of a key,
// not an unusable one — a wrong key is a misconfiguration and never matches.
// Callers add the keys that stayed unread (WithEncryptedKeys) so the failure
// says what it blocked. A missing key is a key problem, so the error carries
// that exit class and NoKeyHint.
var ErrNoKey = apperr.New(apperr.Key, "no key found").WithHint(apperr.Hint{Text: NoKeyHint})

// NoKeyHint is the next step for every refusal that comes from no key being
// at hand, whether a value was to be read or to be sealed. It is a sentence,
// not one command: it names three ways to bring a key.
const NoKeyHint = "enver keygen, or pass --key <file>, or set ENVER_KEY"

// SaltlessKeyHint is the next step for a refusal that comes from a key that
// reads but cannot seal: a key passed inline carries no salt. A new key is
// the other way, so it is named second.
const SaltlessKeyHint = "pass --key <file>, or run enver keygen"

// WithEncryptedKeys annotates a missing-key error with the sorted names of the
// values that stayed unread: the fact grows, the class and the next step stay,
// and the annotated result still matches ErrNoKey via errors.Is.
func WithEncryptedKeys(err error, keys []string) error {
	if !errors.Is(err, ErrNoKey) || len(keys) == 0 {
		return err
	}
	var typed *apperr.Error
	if !errors.As(err, &typed) {
		return err
	}
	shown := *typed
	shown.Msg = fmt.Sprintf("%s (encrypted: %s)", typed.Msg, strings.Join(slices.Sorted(slices.Values(keys)), ", "))
	if errors.Is(shown.Err, ErrNoKey) {
		return &shown
	}
	// The annotation wrapped ErrNoKey itself: keep it reachable through the
	// cause, as the annotated result was reachable before.
	shown.Err = ErrNoKey
	return &shown
}

// noKeyReason is the short per-key explanation the display paths render.
const noKeyReason = "no key — run enver keygen"

// wrongKeyReason is the per-key explanation the display paths render for remote
// ciphertext the configured key cannot read.
const wrongKeyReason = "wrong key (remote)"

// NoProfilesError is the first-run refusal for a config that declares neither
// profiles nor remotes: nothing can resolve and nothing has been fetched, so
// the next step names both ways to create the first profile. A config with
// records but no profiles is not this state — its named misses already carry
// the pull remedy.
func NoProfilesError() error {
	return apperr.New(apperr.Config, "no profiles defined yet").WithHint(FirstRunStep())
}

// FirstRunStep is what to do on a config that holds no profile: a sentence,
// because it offers two commands and no command line holds both. A sentence
// names the commands without the flags of the session. The first-run refusal
// carries it, and the empty listing prints it in place of the step.
func FirstRunStep() apperr.Hint {
	return apperr.Hint{Text: "run enver add, or enver import <file> <profile>"}
}

// ResolveProfiles is the read-side trio: load the layer stack, apply the
// default to an empty profile list, resolve the composition. Every consuming
// command shares this sequence. The returned label is the post-default list
// joined with "+" ("a+b"; a lone profile stays a bare name), which JSON
// output and the exec title still need.
func ResolveProfiles(opts Options, profiles []string) (string, config.Resolved, error) {
	view, err := LoadStack(opts)
	if err != nil {
		return "", config.Resolved{}, err
	}
	if len(view.ProfileNames()) == 0 && len(view.Records()) == 0 {
		return "", config.Resolved{}, NoProfilesError()
	}
	profiles, err = profilesOrDefault(profiles, view.Default())
	if err != nil {
		return "", config.Resolved{}, err
	}
	r, err := ResolveView(view, profiles, opts)
	return strings.Join(profiles, "+"), r, err
}

// LoadStack reads the stack of documents the options name and reports the
// load advisories through opts.Warn.
func LoadStack(opts Options) (config.StackView, error) {
	view, err := config.LoadStackWith(config.LoadOptions{
		GlobalOverride: opts.ConfigPath,
		UseLocal:       !opts.NoLocal,
		FilePath:       opts.FilePath,
		Ask:            opts.TrustAsk,
	})
	if opts.Warn != nil {
		opts.Warn(view.Warnings)
		// The untrusted-file notice rides with the load advisories: a caller
		// that drops those (shell completion) stays silent about it too.
		if view.TrustNotice != "" {
			opts.noticeWithHint(view.TrustNotice, view.TrustHint)
		}
	}
	return view, err
}

// ResolveView resolves profiles against an already-loaded view through the
// same decryption and degradation seam the read commands use. It exists for a
// caller holding a view that must not load a second time — a second load would
// replay the load advisories and re-read the layers mid-command.
func ResolveView(view config.StackView, profiles []string, opts Options) (config.Resolved, error) {
	r, err := view.Resolve(profiles)
	if err != nil {
		return config.Resolved{}, err
	}
	if err := view.CheckRemoteKeys(r); err != nil {
		return config.Resolved{}, err
	}
	return finish(r, opts)
}

// Chdir changes to dir when non-empty. Wired into PersistentPreRunE and the
// completion handlers, which bypass it; "" is a no-op.
func Chdir(dir string) error {
	if dir == "" {
		return nil
	}
	return os.Chdir(dir)
}

// finish decrypts the encrypted values of a resolved profile and expands $VAR
// interpolation unless opts.NoExpand. A key is required only when encrypted
// values are present, and then only a missing key is forgivable: with
// opts.TolerateMissingKey the ciphertext stays in place and each such key is
// reported in Undecryptable. A present key that cannot read a value a remote
// supplied degrades the same way under opts.TolerateRemoteWrongKey and refuses
// the profile otherwise; one that cannot read a user-layer value is always an
// error. Comments ride through untouched.
func finish(r config.Resolved, opts Options) (config.Resolved, error) {
	// Record ciphertext before decryption overwrites it: masking and the
	// plaintext-secret warning both key off how a value sits at rest.
	for k, v := range r.Env {
		if crypto.IsEncrypted(v) {
			if r.Encrypted == nil {
				r.Encrypted = map[string]bool{}
			}
			r.Encrypted[k] = true
		}
	}
	if prefix := foreignEncPrefix(r.Env); prefix != "" {
		return config.Resolved{}, crypto.ForeignEncError(prefix)
	}
	if !hasEncrypted(r.Env) {
		return expand(r, nil, opts)
	}
	key, _, err := ResolveKeyOrPrompt(opts, func() ([]byte, crypto.Argon2Params, crypto.Sample, error) {
		return firstSaltAndSample(r.Env)
	})
	if err != nil {
		if !errors.Is(err, ErrNoKey) {
			return config.Resolved{}, err
		}
		if !opts.TolerateMissingKey {
			return config.Resolved{}, WithEncryptedKeys(err, slices.Collect(maps.Keys(r.Encrypted)))
		}
		// Only an absent key degrades: the ciphertext stays for the renderer to
		// annotate, and the values a key could read still expand.
		r.Undecryptable = make(map[string]string, len(r.Encrypted))
		for k := range r.Encrypted {
			r.Undecryptable[k] = noKeyReason
		}
		return expand(r, r.Encrypted, opts)
	}
	// A value a remote supplied is ciphertext its author may have written for a
	// key nobody here holds, so a failure there costs only that key; a user-layer
	// failure is a key mismatch about the user's own file and stays loud. Every
	// failure is collected before deciding, so a refusal names them all.
	var remoteWrong, remoteOpened, ownWrong []string
	var ownCause error
	for k, v := range r.Env {
		if !crypto.IsEncrypted(v) {
			continue
		}
		plain, err := crypto.DecryptValue(v, k, key)
		if err != nil {
			if !remoteSourced(r.Sources, k) {
				ownWrong = append(ownWrong, k)
				if ownCause == nil {
					// Every value the key does not open fails the same way; one
					// cause stands for all of them.
					ownCause = err
				}
				continue
			}
			remoteWrong = append(remoteWrong, k)
			continue
		}
		if remoteSourced(r.Sources, k) {
			remoteOpened = append(remoteOpened, k)
		}
		r.Env[k] = plain
	}
	// The mismatch about the user's own file ends the run before anything is
	// said about remote content: nothing of this profile can be trusted.
	if len(ownWrong) > 0 {
		slices.Sort(ownWrong)
		return config.Resolved{}, wrongKeyError(ownWrong, ownCause)
	}
	if len(remoteOpened) > 0 && opts.Warn != nil {
		slices.Sort(remoteOpened)
		opts.Warn([]config.Warning{{Text: remoteOpenedWarning(remoteOpened)}})
	}
	if len(remoteWrong) > 0 {
		slices.Sort(remoteWrong)
		if !opts.TolerateRemoteWrongKey {
			return config.Resolved{}, wrongRemoteKeyError(remoteWrong)
		}
		r.Undecryptable = make(map[string]string, len(remoteWrong))
		unread := make(map[string]bool, len(remoteWrong))
		for _, k := range remoteWrong {
			r.Undecryptable[k] = wrongKeyReason
			unread[k] = true
		}
		return expand(r, unread, opts)
	}
	return expand(r, nil, opts)
}

// remoteSourced reports whether k's winning entry came from a remote's content,
// the only provenance whose ciphertext a consumer may legitimately lack the key
// for. A value with no recorded source counts as the user's own, so an
// unattributable failure never degrades quietly.
func remoteSourced(sources map[string]config.Source, k string) bool {
	s, ok := envname.Get(sources, k)
	return ok && config.IsRemoteLayer(s.Layer)
}

// remoteOpenedWarning flags remote ciphertext that your own key opens. A
// remote's author seals with their key, so a value yours decrypts is most
// likely your own ciphertext, copied out of a config you published into a key
// the remote decides where to send.
func remoteOpenedWarning(keys []string) string {
	return fmt.Sprintf("remote value decrypts with your key: %s; a remote should not carry your own ciphertext, check where it came from", strings.Join(keys, ", "))
}

// wrongKeyError refuses values of the user's own layers that the key in play
// does not open, naming every one of them in order. The fact states the
// cause the way the crypto layer words it; the typed failure stays in the
// chain as the cause, so the refusal keeps matching it. The next step is the
// one every refusal about such a key carries.
func wrongKeyError(keys []string, cause error) error {
	var failure *crypto.DecryptError
	if !errors.As(cause, &failure) {
		return apperr.WithHint(cause, apperr.Hint{Text: crypto.WrongKeyHint})
	}
	fact := fmt.Sprintf("decryption failed: wrong key, or the values were encrypted for a different key name (encrypted: %s; %v)", strings.Join(keys, ", "), failure.Unwrap())
	return apperr.Wrap(failure, apperr.Key, fact).WithHint(apperr.Hint{Text: crypto.WrongKeyHint})
}

// wrongRemoteKeyError refuses a path that must not carry a value it cannot
// vouch for — a child environment or a file export — so a secret never goes
// missing quietly: name every key, and the patch path the pull warning already
// documents. Plaintext patches while foreign ciphertext remains, encryption only
// once every foreign value is replaced: two salts in one profile break
// passphrase recovery.
// remoteCiphertextStep is what to do about a remote value the configured key
// cannot read: the order matters, since two salts in one profile break
// passphrase recovery.
const remoteCiphertextStep = "patch these keys with plaintext values in your own layer while foreign ciphertext remains, and encrypt only after every foreign value is replaced"

func wrongRemoteKeyError(keys []string) error {
	return apperr.WithHint(fmt.Errorf("remote ciphertext cannot be decrypted with the configured key: %s", strings.Join(keys, ", ")),
		apperr.Hint{Text: remoteCiphertextStep})
}

// Run is the full run path: parse args, load config, resolve the profile, and
// exec the child command with the merged environment. The child's non-zero exit
// code is propagated via os.Exit (cobra's RunE only signals 0/1).
func Run(args []string, dashAt int, opts Options) error {
	profiles, cmdArgs := ParseProfilesAndCmd(args, dashAt)
	if len(cmdArgs) == 0 {
		// Nothing that can run follows the profile list: a mistake in the
		// invocation, refused before the config is read.
		if dashAt < 0 && len(args) > 1 {
			// The next step is the shape of the line, not the line that was
			// typed: a word of the typed line, say one with a space or a
			// quote inside, would have to be printed in a form the shell
			// reads back as that same word, and there is no such form for
			// every word. The shape is a sentence, so it gets no flags of
			// the session.
			return apperr.New(apperr.Usage, "missing `--` before the command").WithHint(apperr.Hint{
				Text: "enver x <profile> -- <command>",
			})
		}
		// There is no line to suggest: the sample of the line has a
		// placeholder where the profiles go, so it is not a command to copy.
		return apperr.New(apperr.Usage, "a command is required after `--`")
	}
	label, r, err := ResolveProfiles(opts, profiles)
	if err != nil {
		return err
	}
	if err := CheckRequires(r, opts); err != nil {
		return err
	}
	if envname.Has(r.Env, profileVar) {
		opts.launchNote(true, fmt.Sprintf("profile sets %s; enver sets it to %q for the child", profileVar, label))
	}
	env, notice, err := childEnv(opts, withProfileVar(r.Env, label))
	if err != nil {
		return err
	}
	if notice != "" {
		opts.launchNote(false, notice)
	}
	// A PATH from remote content reaches the child, but the program itself is
	// found by the PATH enver was started with.
	var lookup []string
	if source, _ := envname.Get(r.Sources, "PATH"); source.Restriction.Source != "" || remoteSourced(r.Sources, "PATH") {
		lookup = os.Environ()
	}
	launch := opts.Launch
	if launch == nil {
		launch = runner.Run
	}
	code, err := launch(cmdArgs, env, lookup, label, opts.LaunchErr)
	if err != nil {
		return &LaunchRefusal{err}
	}
	if code != 0 {
		os.Exit(code)
	}
	return nil
}

// LaunchRefusal is a refusal of the launch: the child was to start and did
// not. The shell prints it under the name of the command that runs a child;
// a refusal raised before the launch is not marked, and keeps its own prefix.
// The text and the exit class are the launcher's.
type LaunchRefusal struct{ Err error }

func (e *LaunchRefusal) Error() string { return e.Err.Error() }
func (e *LaunchRefusal) Unwrap() error { return e.Err }

// launchNote says one thing before the child starts, when anyone listens.
func (o Options) launchNote(warning bool, text string) {
	if o.LaunchNote != nil {
		o.LaunchNote(warning, text)
	}
}

// profileVar tells the child which profiles it runs under — the same label
// the tab title carries, "base+slot" for a composition — so a prompt or a
// status line can show it.
const profileVar = "ENVER_PROFILE"

// withProfileVar returns env plus profileVar=label, replacing any spelling of
// it the profile set: enver's own value is the one that describes the run.
func withProfileVar(env map[string]string, label string) map[string]string {
	out := make(map[string]string, len(env)+1)
	for k, v := range env {
		out[k] = v
	}
	envname.Delete(out, profileVar)
	out[profileVar] = label
	return out
}

// profilesOrDefault applies the config default to an empty profile list and
// errors when nothing is selectable. Centralizes the guard shared by Run,
// show, export, and dotenv so the fallback and message stay consistent.
func profilesOrDefault(profiles []string, def string) ([]string, error) {
	if len(profiles) > 0 {
		return profiles, nil
	}
	if def == "" {
		// A default that was never set is a configuration problem.
		return nil, apperr.New(apperr.Config, "no profile specified and no default set in config").WithHint(apperr.Hint{Run: &apperr.Command{Verb: "default", Args: []string{"<profile>"}}})
	}
	return []string{def}, nil
}

// ParseProfilesAndCmd splits args at the `--` separator (cobra's ArgsLenAtDash).
// Every token before the dash is a profile, composed left-to-right; everything
// after is the child command and its own args. Without a dash nothing is
// interpretable — there is no command position to anchor the split — so both
// halves come back empty and Run raises the loud usage errors.
func ParseProfilesAndCmd(args []string, dashAt int) (profiles []string, cmdArgs []string) {
	if dashAt >= 0 {
		return args[:dashAt], args[dashAt:]
	}
	return nil, nil
}

// SaltSource locates the salt, KDF parameters, and a sample of some
// encrypted value, for passphrase recovery when no key is configured. A
// nil salt means the source holds no encrypted value. Called only on the
// no-key path, so expensive sources stay idle when a key resolves.
type SaltSource func() (salt []byte, params crypto.Argon2Params, sample crypto.Sample, err error)

// ResolveKeyOrPrompt resolves the decryption key from --key, the ENVER_KEY env
// var, the keychain, the key file, or a passphrase typed on a terminal, in that
// order. salt is nil only for ENVER_KEY keys, which can decrypt (the salt is
// embedded in each encrypted value) but not encrypt.
func ResolveKeyOrPrompt(opts Options, saltSource SaltSource) (key, salt []byte, err error) {
	o := opts.keyOptions()
	o.Recover = saltSource
	if opts.interactive() {
		if opts.Prompt == nil {
			return nil, nil, fmt.Errorf("passphrase recovery is not configured")
		}
		o.Prompt = opts.Prompt
		o.Ask = opts.Ask
	}
	k, err := keys.Resolve(o)
	if err != nil {
		return nil, nil, err
	}
	if k.Source == keys.None {
		return nil, nil, ErrNoKey
	}
	return k.Bytes, k.Salt, nil
}

// KeyCachePath is the key cache a keygen writes: the file the session named,
// else the user's default cache. The guard and the write share it.
func KeyCachePath(opts Options) string {
	if opts.KeyPath != "" {
		return opts.KeyPath
	}
	return store.KeyPath()
}

// KeyAvailable reports whether a key resolves. It never prompts — resolveKey
// reads --key, ENVER_KEY, the keychain and the key cache only — so a caller can
// consult it before a write that would need to decrypt. A key source that
// fails to load is unavailable, not available: only a resolved key counts.
func KeyAvailable(opts Options) bool {
	k, err := resolveKey(opts)
	return k.Source != keys.None && err == nil
}

// keyOptions is what the chain knows about a run before any terminal enters:
// the non-interactive sources.
func (opts Options) keyOptions() keys.Options {
	return keys.Options{
		FlagPath:  opts.KeyPath,
		CachePath: store.KeyPath(),
		Env:       os.Getenv,
		Chain:     opts.Keychain,
		Notice:    opts.Notice,
	}
}

// resolveKey resolves the decryption key without a terminal: --key, ENVER_KEY,
// the keychain, or the key file. Source None with no error means no key;
// callers decide whether that is an error.
func resolveKey(opts Options) (keys.Key, error) {
	return keys.Resolve(opts.keyOptions())
}

// MatchingProfiles returns profile names beginning with toComplete, for shell
// completion. CLI wrappers map the result onto their framework's directives
// (cobra ShellCompDirective), keeping this package free of cobra. Completion is
// a silent read: the candidates are the whole output, so a load warning would be
// injected into the shell's own stream.
func MatchingProfiles(opts Options, toComplete string) []string {
	return matchingProfiles(opts, toComplete, nil)
}

// MatchingRemoteProfiles returns the merged profile names beginning with
// toComplete that remote content projects, for the completion of commands that
// can bootstrap a patch copy over such a name. It never returns a user layer's
// own name: those commands still refuse a name only another layer owns. The
// load stays silent, exactly as MatchingProfiles does.
func MatchingRemoteProfiles(opts Options, toComplete string) []string {
	return matchingProfiles(opts, toComplete, func(view config.StackView, name string) bool {
		return config.IsRemoteLayer(view.Layer(name))
	})
}

// MatchingRemoteProfilesForTarget is the -g variant of MatchingRemoteProfiles:
// it additionally drops a remote-projected name whose record the target does not
// declare, since a global bootstrap over such a name is refused. The name is
// still projected by the merged view — the other layer's record is what puts it
// there — so only the target comparison separates the two.
func MatchingRemoteProfilesForTarget(opts Options, toComplete string, target config.Config) []string {
	return matchingProfiles(opts, toComplete, func(view config.StackView, name string) bool {
		return config.IsRemoteLayer(view.Layer(name)) && view.RecordVisible(target, name)
	})
}

// matchingProfiles is the one candidate scan both completion variants share;
// keep decides which merged names are eligible, and nil admits every one.
func matchingProfiles(opts Options, toComplete string, keep func(config.StackView, string) bool) []string {
	view, err := config.LoadStack(opts.ConfigPath, !opts.NoLocal, opts.FilePath)
	if err != nil {
		return nil
	}
	names := view.ProfileNames()
	out := make([]string, 0, len(names))
	for _, n := range names {
		if !strings.HasPrefix(n, toComplete) {
			continue
		}
		if keep != nil && !keep(view, n) {
			continue
		}
		out = append(out, n)
	}
	return out
}

func hasEncrypted(env map[string]string) bool {
	for _, v := range env {
		if crypto.IsEncrypted(v) {
			return true
		}
	}
	return false
}

func foreignEncPrefix(env map[string]string) string {
	for _, v := range env {
		if p := crypto.ForeignEncPrefix(v); p != "" {
			return p
		}
	}
	return ""
}

// expand resolves $VAR interpolation in r.Env unless opts.NoExpand, each
// value by its layer's rules (see config.ExpandResolved). The unreadable keys
// keep their ciphertext exactly as it sits at rest; each is seeded empty for
// the expansion so a plaintext value depending on it resolves to nothing
// instead of borrowing the process environment's same-named variable: the
// profile's own entry wins, unreadable or not.
func expand(r config.Resolved, unreadable map[string]bool, opts Options) (config.Resolved, error) {
	if opts.NoExpand {
		return r, nil
	}
	raw := r.Env
	seeded := r
	seeded.Env = make(map[string]string, len(raw))
	for k, v := range raw {
		if unreadable[k] {
			v = ""
		}
		seeded.Env[k] = v
	}
	out, derived, err := config.ExpandPreview(seeded, interpolationEnv())
	if err != nil {
		return config.Resolved{}, err
	}
	for k := range unreadable {
		out[k] = raw[k]
	}
	r.Env = out
	r.Derived = derived
	return r, nil
}

// osEnvMap snapshots the process environment as a map for interpolation and
// runner.MergedEnv.
func osEnvMap() map[string]string {
	m := make(map[string]string)
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok {
			m[k] = v
		}
	}
	return m
}

// interpolationEnv is the process environment as $VAR interpolation sees it:
// everything except enver's own ENVER_* variables. ENVER_KEY is the
// decryption credential; letting a layer write "${ENVER_KEY}" into a plain
// variable would hand it to the child even though childEnv withholds the
// variable itself. A profile's own ENVER_-prefixed keys stay referable — only
// the process environment is filtered.
func interpolationEnv() map[string]string {
	m := osEnvMap()
	for k := range m {
		if envname.HasPrefix(k, "ENVER_") {
			delete(m, k)
		}
	}
	return m
}

// childEnv merges the process environment with the resolved profile env for
// the exec path, dropping ENVER_KEY first: enver's own decryption credential
// must not ride along into every child process, unlike the user's shell
// exports. Interpolation never sees it either (see interpolationEnv).
// ENVER_FORWARD_KEY (any non-empty value) opts out so nested enver
// invocations can decrypt. The returned notice, when non-empty, is printed to
// stderr before exec: dropping a key the user set is the one silent behavior
// change worth announcing.
func childEnv(opts Options, profileEnv map[string]string) (env []string, notice string, err error) {
	m := osEnvMap()
	if os.Getenv("ENVER_FORWARD_KEY") != "" {
		key, err := resolveKey(opts)
		if err != nil {
			return nil, "", err
		}

		// Re-export the key that actually decrypts, whatever source it came
		// from (--key file, ENVER_KEY, the keychain, or the key file), so
		// nested enver invocations under the child (make → enver x) can
		// decrypt too. Salt-less, so the child can decrypt but not encrypt.
		// Without a key there is nothing to forward; a stray empty entry goes
		// too.
		envname.Delete(m, "ENVER_KEY")
		if key.Source != keys.None {
			envname.Set(m, "ENVER_KEY", crypto.EncodeKey(key.Bytes))
		}
		return runner.MergedEnv(m, profileEnv), "", nil
	}
	if os.Getenv("ENVER_KEY") != "" {
		notice = "ENVER_KEY is not passed to the child and is not available to $VAR interpolation; set ENVER_FORWARD_KEY=1 to forward it"
	}
	envname.Delete(m, "ENVER_KEY")
	return runner.MergedEnv(m, profileEnv), notice, nil
}

// firstSaltAndSample returns the salt, KDF parameters, and sample of an
// encrypted value the map iteration reaches in env, or zero values when
// there is none. Values
// disagreeing on salt or KDF parameters are an error: one passphrase cannot
// recover two eras, and picking one by map order would make recovery flip
// between working and failing per run.
func firstSaltAndSample(env map[string]string) ([]byte, crypto.Argon2Params, crypto.Sample, error) {
	var scan crypto.SaltScan
	for k, v := range env {
		if err := scan.Add(k, v); err != nil {
			return nil, crypto.Argon2Params{}, crypto.Sample{}, err
		}
	}
	salt, params, sample := scan.Result()
	return salt, params, sample, nil
}
