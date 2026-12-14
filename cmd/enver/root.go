// Enver injects environment variables from named, layered YAML profiles
// into any child command.
//
// Configuration is a two-layer merge: one global store at
// ~/.config/enver/config.yaml overlaid by an optional project file,
// ./.enver.yaml. Profiles inherit values through multi-parent extends
// chains resolved root-first, and unset fences keep listed keys out of
// the injected environment so shell values pass through untouched.
// Secret values are encrypted at rest with argon2id-derived keys and
// AES-256-GCM. enver never writes to the target tool's own
// configuration.
//
// # Commands
//
//   - x runs a child command with the resolved profile environment
//     injected, stdio connected, exit code propagated.
//   - show prints a resolved profile with per-value provenance and
//     masks secret values in text output.
//   - export prints shell export lines for a profile.
//   - list prints available profiles; validate reports config errors.
//   - add, edit, remove, rename, duplicate and default manage profiles.
//     add and edit always drive an interactive UI and need a TTY on
//     stdin; remove, rename, duplicate and default prompt only for
//     missing arguments and otherwise run non-interactively (remove
//     takes --yes to skip its confirmation).
//   - import converts a .env file into a profile; dotenv prints the
//     profile back in .env form.
//   - encrypt, decrypt and keygen manage encryption of secret values; a key
//     written with a leading ~ mark is an encrypt candidate whatever its
//     name, and the mark stays in the file across encrypt and decrypt.
//   - pull fetches a remote config, validates it, and stores it as the
//     lowest layer, so profiles can extend names another machine
//     publishes; nothing is fetched while a profile is read.
//   - update updates the enver binary to the latest release; --check only
//     reports whether an update is available.
//
// Full documentation lives at
// https://github.com/neiromaster/enver/tree/main/docs.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/render"
	"github.com/neiromaster/enver/internal/store"
	"github.com/neiromaster/enver/internal/ui"
	"github.com/neiromaster/enver/internal/version"
	"github.com/neiromaster/enver/internal/workspace"
	"github.com/spf13/cobra"
)

// globalOptions is the root's persistent flags. It is a named type so tests
// can reset the process view with its zero value.
type globalOptions struct {
	configPath string
	keyPath    string
	noLocal    bool
	noExpand   bool
	global     bool
	local      bool
	chdir      string
	// file is the --file value exactly as typed: hints and the write target
	// spell it that way, while applyFile derives the absolute path from it.
	file string
}

func (en *cli) newRootCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "enver",
		Short: "Inject environment variables from layered YAML profiles into a command",
		Long: `enver — environment profile injector.

Runs commands with environment variables from named, layered YAML profiles —
the user config ($XDG_CONFIG_HOME/enver/config.yaml) plus ./.enver.yaml in the
current directory — without touching any tool's own config.`,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
}

func (en *cli) initRoot() {
	en.rootCmd.Version = version.String()

	pf := en.rootCmd.PersistentFlags()
	pf.StringVar(&en.globalFlags.configPath, "config", "", "override the global config file")
	pf.StringVar(&en.globalFlags.keyPath, "key", "", "key file (or ENVER_KEY env)")
	pf.BoolVar(&en.globalFlags.noLocal, "no-local", false, "ignore the ./.enver.yaml layer when reading")
	pf.BoolVar(&en.globalFlags.noExpand, "no-expand", false, "do not expand $VAR references")
	pf.BoolVarP(&en.globalFlags.global, "global", "g", false, "write to the global config (mutating commands; a profile only it holds, and every new profile, goes there anyway)")
	pf.BoolVar(&en.globalFlags.local, "local", false, "write to ./.enver.yaml (mutating commands; a profile only it holds goes there anyway)")
	pf.StringVar(&en.globalFlags.chdir, "chdir", "", "run as if started from this directory (.enver.yaml, relative --config and relative --file resolve against it)")
	pf.StringVarP(&en.globalFlags.file, "file", "f", "", "work on this config file as the whole config (no global or ./.enver.yaml layer); content pulled for it is stored in .enver/<file> beside it")

	en.rootCmd.AddCommand(en.xCmd, en.showCmd, en.exportCmd, en.dotenvCmd, en.importCmd, en.listCmd, en.keygenCmd, en.encryptCmd, en.decryptCmd, en.addCmd, en.defaultCmd, en.validateCmd, en.publishCmd, en.removeCmd, en.renameCmd, en.duplicateCmd, en.editCmd, en.updateCmd, en.pullCmd, en.sealCmd, en.allowCmd, en.denyCmd, en.trustCmd)

	en.rootCmd.PersistentPreRunE = func(cmd *cobra.Command, args []string) error {
		if err := en.attachWorkspace(cmd); err != nil {
			return err
		}
		return requireReadableFile(cmd, en.wsOf(cmd))
	}

	en.classifyUsageMistakes()
	en.applyHelpLayout(en.rootCmd)
}

// classifyUsageMistakes marks what the command parser refuses — an unknown
// flag, a wrong number of arguments — as a usage mistake. The class rides on
// the error, so the exit status needs no list of messages to match.
func (en *cli) classifyUsageMistakes() {
	en.rootCmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return apperr.Wrap(err, apperr.Usage, err.Error())
	})
	for _, cmd := range en.rootCmd.Commands() {
		args := cmd.Args
		cmd.Args = func(c *cobra.Command, given []string) error {
			err := args(c, given)
			if err == nil {
				return nil
			}
			if usage := usageMessage(c, en.importCmd); usage != "" {
				return apperr.New(apperr.Usage, usage)
			}
			return apperr.Wrap(err, apperr.Usage, err.Error())
		}
	}
}

// usageMessage is the refusal for a wrong number of arguments of the command
// that takes a file and an optional profile: its own usage line, which says
// more than an argument count. Every other command keeps the parser's words.
func usageMessage(cmd, importCmd *cobra.Command) string {
	if cmd == importCmd {
		return "usage: enver import <file> [profile]"
	}
	return ""
}

// renderLoadWarnings is the one sink for load-time advisories, wired to
// the workspace's Warn sink: every read command, TUI entry, and the x path before it hands
// the process to the child reports them the same way, and none of them needs its
// own copy of the wiring. An advisory is its fact on one line and, when it has
// a next step, that step on the line after it, through the sanitizer.
func (en *cli) renderLoadWarnings(warnings []config.Warning) {
	en.renderWarnings(en.loadWarningsOut, warnings...)
}

// renderWarnings prints advisories on w: each is its fact on one line and,
// when it has a next step, that step on the line after it.
func (en *cli) renderWarnings(w io.Writer, warnings ...config.Warning) {
	session := en.hintSession()
	for _, warning := range warnings {
		render.Warning(w, warning.Text, session, &warning.Hint)
	}
}

// renderNotice prints a one-line note from app on stderr (loadWarningsOut),
// prefixed like the CLI's own errors.
func (en *cli) renderNotice(msg string) {
	render.Fprintln(en.loadWarningsOut, "enver: "+withHintFlags(msg, en.hintFlags()))
}

// renderNoticeWithHint prints a note that has a next step: the fact under
// the program's name, then the step on its own line, spelled the way a
// refusal spells it. The fact and the step are two lines by construction, so
// no line break carried inside either can start a line without its prefix.
func (en *cli) renderNoticeWithHint(msg string, hint apperr.Hint) {
	render.Note(en.loadWarningsOut, "enver:", withHintFlags(msg, en.hintFlags()), en.hintSession(), &hint)
}

func (en *cli) main() {
	c, err := en.execute()
	if err == nil {
		return
	}
	var ce *codedError
	if errors.As(err, &ce) && ce.silent {
		os.Exit(ce.code)
	}
	en.fail(err, c)
	os.Exit(exitStatus(err))
}

// fail prints a refusal and is the only place one reaches the user: the
// package that prints sanitizes what it is given, so a control character in a
// name read from a file cannot drive the terminal. A command the text still
// holds as words gets the flags of the session before the text is printed; a
// next step the error carries as data gets its own line, with the same flags
// after its verb. Every refusal of the command that runs a child is printed
// under its name, so a caller tells it from the output of that child.
func (en *cli) fail(err error, cmd *cobra.Command) {
	flags := ""
	var session render.Session
	prefix := "enver"
	if cmd != nil {
		ws := en.wsOf(cmd)
		flags = hintFlagsFor(ws)
		session = sessionOf(ws)
		if cmd == en.xCmd {
			prefix = xName
		}
	}
	shown := errorWithText(err, withHintFlags(err.Error(), flags))
	render.Error(en.errorOut, shown, prefix, session)
}

// hintSession is the flags of the invocation as a suggested command repeats
// them.
func (en *cli) hintSession() render.Session { return sessionOf(en.wsOf(nil)) }

func sessionOf(ws *workspace.Workspace) render.Session {
	return render.Session{Chdir: ws.Chdir, Config: ws.ConfigPath, File: ws.File, Key: ws.KeyPath}
}

// errorWithText is err as it is shown: the same refusal with its text
// replaced, so a refusal keeps the next step it carries.
func errorWithText(err error, text string) error {
	var typed *apperr.Error
	if errors.As(err, &typed) {
		shown := *typed
		shown.Msg = text
		return &shown
	}
	return &shownError{err: err, text: text}
}

// shownError is a refusal whose text was rewritten: it prints the new text
// and unwraps to the refusal it was made from, so the next step that refusal
// states is still found through it.
type shownError struct {
	err  error
	text string
}

func (e *shownError) Error() string { return e.text }
func (e *shownError) Unwrap() error { return e.err }

// exitStatus is the one place a refusal becomes an exit status: the class
// of the error, except for the documented codes of the one command that
// reports a state rather than a failure.
func exitStatus(err error) int {
	var ce *codedError
	if errors.As(err, &ce) {
		return ce.code
	}
	return int(apperr.CodeOf(err))
}

// execute runs the command line and returns the command it belongs to. A word
// the root does not know as a command is refused while the command line is
// still being mapped to a command, before any hook that could class it runs;
// the root's own validator is the only one left unset, and the mapper refuses
// on its own only there, so a refusal of the root is that usage mistake.
func (en *cli) execute() (*cobra.Command, error) {
	c, err := en.rootCmd.ExecuteC()
	if err == nil || c != en.rootCmd || apperr.CodeOf(err) != apperr.General {
		return c, err
	}
	return c, apperr.Wrap(err, apperr.Usage, err.Error())
}

// flagsFromGlobals copies the parsed root flags. It is the one reader of
// globalFlags: everything else takes the Workspace built from it.
func (en *cli) flagsFromGlobals() workspace.Flags {
	return workspace.Flags{
		Chdir:      en.globalFlags.chdir,
		ConfigPath: en.globalFlags.configPath,
		KeyPath:    en.globalFlags.keyPath,
		File:       en.globalFlags.file,
		NoLocal:    en.globalFlags.noLocal,
		NoExpand:   en.globalFlags.noExpand,
		Global:     en.globalFlags.global,
		Local:      en.globalFlags.local,
	}
}

// buildWorkspace applies the root flags once — --chdir, then --file — and
// returns the session the command runs in. PersistentPreRunE and the
// completion functions, which bypass it, both come through here.
func (en *cli) buildWorkspace() (*workspace.Workspace, error) {
	ws, err := workspace.New(en.flagsFromGlobals())
	if err != nil {
		return nil, err
	}
	return en.withTerminal(ws), nil
}

// withTerminal gives the session the terminal and the output sinks the use
// cases report through: whether a prompt can be shown, the passphrase
// prompt, and where load advisories and notices are printed.
func (en *cli) withTerminal(ws *workspace.Workspace) *workspace.Workspace {
	ws.Opts.Interactive = func() bool { return en.interactive() }
	ws.Opts.Prompt = func(prompt string) (string, error) { return en.promptPassword(prompt) }
	ws.Opts.Warn = en.renderLoadWarnings
	ws.Opts.Notice = en.renderNotice
	ws.Opts.NoticeWithHint = en.renderNoticeWithHint
	// Completion never asks: the question would land in the middle of a
	// command line being typed.
	if en.trustAskable() && !en.completing() {
		ws.Opts.TrustAsk = en.askTrust
	}
	return ws
}

// completing reports whether this invocation answers a shell completion
// request.
func (en *cli) completing() bool {
	return len(en.osArgs) > 1 && strings.HasPrefix(en.osArgs[1], "__complete")
}

// wsOf returns the workspace PersistentPreRunE put on cmd's context. A
// command run without it (a test calling RunE) gets the workspace the flags
// describe, without applying --chdir or --file a second time.
func (en *cli) wsOf(cmd *cobra.Command) *workspace.Workspace {
	if cmd != nil {
		if ws := workspace.FromContext(cmd.Context()); ws != nil {
			return ws
		}
	}
	return en.withTerminal(workspace.Describe(en.flagsFromGlobals()))
}

// attachWorkspace builds the workspace for a completion function, which runs
// without PersistentPreRunE, and puts it on cmd's context for wsOf.
func (en *cli) attachWorkspace(cmd *cobra.Command) error {
	ws, err := en.buildWorkspace()
	if err != nil {
		return err
	}
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	cmd.SetContext(workspace.WithContext(ctx, ws))
	return nil
}

// applyGlobalFlags builds the workspace for callers that only need its side
// effects applied (tests).
func (en *cli) applyGlobalFlags() error {
	_, err := en.buildWorkspace()
	return err
}

// applyChdir applies --chdir alone (tests).
func (en *cli) applyChdir() error {
	return app.Chdir(en.globalFlags.chdir)
}

// applyFile applies --file alone, without --chdir (tests).
func (en *cli) applyFile() error {
	f := en.flagsFromGlobals()
	f.Chdir = ""
	_, err := workspace.New(f)
	return err
}

// target scopes ws to the file a write to profile name goes to, asking on a
// terminal when both user layers hold it.
func (en *cli) target(ws *workspace.Workspace, name string) (*workspace.Workspace, error) {
	var choose workspace.Chooser
	if en.interactive() {
		choose = en.chooseLayer
	}
	t, err := ws.TargetFor(name, choose)
	var both *workspace.BothLayersError
	if errors.As(err, &both) {
		return nil, apperr.New(apperr.Usage, fmt.Sprintf("profile %q exists in both %s and %s; pass --local or --global", both.Name, displayPath(both.Global), displayPath(both.Local)))
	}
	if err != nil || name == "" || ws.Global || ws.File != "" || ws.NoLocal || !t.Global {
		return t, err
	}
	// A name neither user layer holds is a new profile — or a patch copy of
	// remote content. The user config only sees records it declares itself,
	// so a patch of a remote declared in ./.enver.yaml alone lands there.
	silent := ws.Opts
	silent.Warn = nil
	view, err := app.LoadStack(silent)
	if err != nil || !config.IsRemoteLayer(view.Layer(name)) {
		return t, nil
	}
	global, err := config.LoadFile(ws.GlobalPath())
	if err != nil {
		return nil, err
	}
	if !view.RecordVisible(global, name) {
		return ws.Scoped(false), nil
	}
	return t, nil
}

// chooseLayer asks which of the files holding name a write goes to.
func (en *cli) chooseLayer(name string, paths []string) (int, error) {
	opts := make([]ui.Option, len(paths))
	for i, p := range paths {
		opts[i] = ui.Option{Value: strconv.Itoa(i), Label: displayPath(p)}
	}
	picked, err := en.uiSelect(fmt.Sprintf("Profile %q is in both files; which one?", name), opts)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(picked)
}

// displayPath spells a file for a message: the home directory as ~/, with
// forward slashes after it on every OS.
func displayPath(p string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if rel, err := filepath.Rel(home, p); err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
			return "~/" + filepath.ToSlash(rel)
		}
	}
	return p
}

// loadTargetFor scopes ws to the file a write to name goes to and reads it.
func (en *cli) loadTargetFor(ws *workspace.Workspace, name string) (*workspace.Workspace, string, config.Config, error) {
	ws, err := en.target(ws, name)
	if err != nil {
		return nil, "", config.Config{}, err
	}
	path, cfg, err := loadTarget(ws)
	return ws, path, cfg, err
}

// userProfiles is what a writer's picker and completion offer: the --file's
// profiles, the pinned layer's under --global or --local, else every profile
// either user layer holds.
func userProfiles(ws *workspace.Workspace) (config.Config, error) {
	switch {
	case ws.File != "":
		return config.LoadFile(ws.File)
	case ws.Global:
		return config.LoadFile(ws.GlobalPath())
	case ws.Local:
		return config.LoadFile(ws.LocalPath())
	}
	global, err := config.LoadFile(ws.GlobalPath())
	if err != nil {
		return config.Config{}, err
	}
	if ws.NoLocal {
		return global, nil
	}
	local, err := config.LoadFile(ws.LocalPath())
	if err != nil {
		return config.Config{}, err
	}
	out := config.Config{Profiles: map[string]config.Profile{}}
	for n, p := range global.Profiles {
		out.Profiles[n] = p
	}
	for n, p := range local.Profiles {
		out.Profiles[n] = p
	}
	return out, nil
}

// readsFile names the commands that only read the --file config. On a file
// that does not exist they fail plainly; reading it as an empty config would
// answer "no profiles defined yet", or seal an empty file.
var readsFile = map[string]bool{"x": true, "show": true, "export": true, "dotenv": true, "list": true, "seal": true}

// requireReadableFile refuses a read command whose --file does not exist.
func requireReadableFile(cmd *cobra.Command, ws *workspace.Workspace) error {
	if ws.File == "" || !readsFile[cmd.Name()] {
		return nil
	}
	if _, err := os.Stat(ws.File); errors.Is(err, os.ErrNotExist) {
		return apperr.New(apperr.Config, fmt.Sprintf("config file %s does not exist; create it with `%s`", ws.File, hint(ws, "add")))
	}
	return nil
}

// hintFlags reproduces the invocation's relocation flags in a hint line, in the
// order applyGlobalFlags applies them, so a hint copied back into the original
// shell addresses the same config file. Layer-selecting flags stay out: -g and
// --no-local pick the command's own layer rather than replaying the view.
func (en *cli) hintFlags() string { return hintFlagsFor(en.wsOf(nil)) }

func hintFlagsFor(ws *workspace.Workspace) string {
	var parts []string
	for _, f := range []struct {
		name  string
		value string
	}{
		{"--chdir", ws.Chdir},
		{"--config", ws.ConfigPath},
		{"--file", ws.File},
	} {
		if f.value != "" {
			parts = append(parts, f.name+" "+hintPath(f.value))
		}
	}
	return strings.Join(parts, " ")
}

// hintPath spells a path inside a hint line: quoted only when it contains
// whitespace, so the common case stays bare. Backslash is a literal in cmd.exe,
// PowerShell and Go's own Windows argv parsing, so a Windows path goes into the
// hint verbatim inside plain quotes, except that its trailing separator run
// doubles: one backslash before the closing quote escapes that quote under the
// Windows argv rules and the argument would swallow the rest of the line.
// strconv.Quote stays for POSIX shells.
func hintPath(p string) string {
	if strings.IndexFunc(p, unicode.IsSpace) < 0 {
		return p
	}
	if runtime.GOOS == "windows" {
		trimmed := strings.TrimRight(p, `\`)
		return `"` + p + strings.Repeat(`\`, len(p)-len(trimmed)) + `"`
	}
	return strconv.Quote(p)
}

// interactiveOnly refuses an interactive command started where it cannot ask.
// That is a mistake in the invocation, not a failure: the command needs a
// terminal and was not given one.
func (en *cli) interactiveOnly(name string) error {
	if en.interactive() {
		return nil
	}
	return apperr.New(apperr.Usage, fmt.Sprintf("%s is interactive; run it in a terminal", name))
}

// requireInteractive refuses a command that needs to ask for something it was
// not given, for the same reason.
func (en *cli) requireInteractive(what string) error {
	if en.interactive() {
		return nil
	}
	return apperr.New(apperr.Usage, fmt.Sprintf("%s required; pass it as an argument (stdin is not a terminal)", what))
}

// aborted prints the shared notice for a declined destructive confirm and
// returns the write error, so declining exits 0 instead of reading as a
// failure. Call it on the stream the command prints its notices to (stdout).
func aborted(w io.Writer) error {
	_, err := fmt.Fprintln(w, "\naborted")
	return err
}

// underViewFor answers the view a patch session's backdrop resolves against:
// the full view while the target holds no copy of name (a bootstrap bases on
// the remote projection), else the view that holds the name out of the target
// layer and the layers above it, so the remote shows through the copy.
func underViewFor(st stage, name string, bootstrap bool) config.StackView {
	if bootstrap {
		return st.view
	}
	return st.under(name)
}

// patchRemoteFor names the remote a patch session bases on, or "" when the name
// resolves to no remote content. The --global rule for patches lives here: a
// record the global file does not declare is refused while the target holds no
// copy, and once it holds one the invisible record simply yields no base, since
// the copy would mean nothing outside this directory.
func patchRemoteFor(ws *workspace.Workspace, view config.StackView, targetCfg config.Config, name string, bootstrap bool) (string, error) {
	remote, ok := config.RemoteName(view.Layer(name))
	if !ok {
		return "", nil
	}
	if ws.Global && !view.RecordVisible(targetCfg, name) {
		if bootstrap {
			return "", patchRecordRefusal(name, remote)
		}
		return "", nil
	}
	return remote, nil
}

// loadTarget reads the file mutators rewrite: local by default, global under
// --global. Existence is judged against this file, never the merged view — a
// profile visible through extends but absent here is not a write target.
func loadTarget(ws *workspace.Workspace) (path string, cfg config.Config, err error) {
	path = ws.WriteTarget()
	cfg, err = config.LoadFile(path)
	return path, cfg, err
}

// requireTargetProfile reports notFound when the write target has no profile
// named name, keeping the cross-layer hint in one place. verb is the mutator
// asking, so the refusal can name the remedy that verb's user meant.
func requireTargetProfile(ws *workspace.Workspace, cfg config.Config, path, name, verb string) error {
	if _, ok := cfg.Profiles[name]; !ok {
		return notFoundInTarget(ws, name, path, verb)
	}
	return nil
}

// requireWriteTargetProfile resolves the file encrypt and decrypt rewrite and
// gates a named profile on the target declaring it: sealing or opening values
// happens in the user's own copy, so a name only remote content provides is a
// miss the scope hint answers. An unnamed run (encrypt --all) covers whatever
// the target holds.
func requireWriteTargetProfile(ws *workspace.Workspace, profile, verb string) (string, error) {
	path, cfg, err := loadTarget(ws)
	if err != nil {
		return "", err
	}
	if profile == "" {
		return path, nil
	}
	return path, requireTargetProfile(ws, cfg, path, profile, verb)
}

// picker is the extends-picker set: the names offered and the parents each
// one names, for the option labels.
type picker struct {
	names   []string
	extends func(name string) []string
}

// pickerFor is the extends-picker set: the full view by default (a local
// profile may extend a global one), the global file alone under --global.
func pickerFor(ws *workspace.Workspace, view config.StackView) (picker, error) {
	if ws.Global {
		global, err := config.LoadFile(store.GlobalPath(ws.ConfigPath))
		if err != nil {
			return picker{}, err
		}
		return pickerOf(global), nil
	}
	return picker{names: view.ProfileNames(), extends: view.Parents}, nil
}

// pickerOf offers the profiles one file declares.
func pickerOf(cfg config.Config) picker {
	return picker{names: cfg.ProfileNames(), extends: func(n string) []string { return cfg.Profiles[n].Extends }}
}

// notFoundInTarget hints at --global when the profile lives in the other layer,
// and at the remedy remote content leaves when the profile lives only there: a
// patch copy for a writer, the removal of the record for a delete. Under --file
// there is no other user layer to point at, so only the remote hint remains.
func notFoundInTarget(ws *workspace.Workspace, name, target, verb string) error {
	notFound := func(format string, args ...any) error {
		return apperr.New(apperr.Config, fmt.Sprintf(format, args...))
	}
	if ws.File == "" {
		other := store.LocalPath()
		if target == other {
			other = store.GlobalPath(ws.ConfigPath)
		}
		if c, err := config.LoadFile(other); err == nil {
			if _, ok := c.Profiles[name]; ok {
				if ws.Global {
					return notFound("profile %q not found in global config; it is local — run without --global", name)
				}
				return notFound("profile %q not found in local .enver.yaml; it is global — pass --global (-g)", name)
			}
		}
	}
	// A load that fails here would only replace a message the caller already
	// knows is a miss, so the plain not-found answer stands.
	if view, err := app.LoadStack(ws.Opts); err == nil {
		if remote, ok := config.RemoteName(view.Layer(name)); ok {
			return remoteOnlyRefusal(ws, name, remote, verb)
		}
	}
	return notFound("profile %q not found", name)
}

// remoteOnlyRefusal names the remedy for a profile only remote content provides.
// A delete cannot patch anything, so it points at the pull that removes the
// content; every other verb points at the patch copy that claims the name.
func remoteOnlyRefusal(ws *workspace.Workspace, name, remote, verb string) error {
	// A name only remote content provides is still a name the user's own files
	// do not hold: a configuration problem.
	noCopy := func(remedy string) error {
		return apperr.New(apperr.Config, fmt.Sprintf("profile %q comes from remote %q and has no copy here; %s", name, remote, remedy))
	}
	switch verb {
	case "remove", "rename", "duplicate":
		return noCopy("remove the remote content with `" + hint(ws, "pull", "--rm", topRecord(remote)) + "`")
	}
	return noCopy("add a patch copy first (`" + addCommandLine(ws, name) + "`)")
}

// topRecord is the record a nested record hangs off: pull --rm takes top-level
// records only, and removing one removes the subtree it declares.
func topRecord(record string) string {
	parent, _, _ := strings.Cut(record, "/")
	return parent
}

// addCommandLine is the command a scope hint points at: the patch copy lands in
// the write target, so it needs the same scope flag the refused write carried.
// The relocation flags come through the hint seam; -g rides along as an
// argument, since cobra accepts persistent flags in any position.
func addCommandLine(ws *workspace.Workspace, name string) string {
	switch {
	case ws.Resolved:
	case ws.Global:
		return hint(ws, "add", "-g", name)
	case ws.Local:
		return hint(ws, "add", "--local", name)
	}
	return hint(ws, "add", name)
}

func (en *cli) targetProfiles(cmd *cobra.Command, toComplete string) []string {
	if err := en.attachWorkspace(cmd); err != nil {
		return nil
	}
	cfg, err := en.completionTarget(cmd)
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(cfg.Profiles))
	for _, n := range cfg.ProfileNames() {
		if strings.HasPrefix(n, toComplete) {
			out = append(out, n)
		}
	}
	return out
}

// completionTarget is the config completion offers profile names from: the
// profiles a write could reach — the file under --file, the pinned layer
// under --global or --local, else both user layers (remove, rename,
// duplicate, default, encrypt and decrypt refuse a name only remote content
// projects).
func (en *cli) completionTarget(cmd *cobra.Command) (config.Config, error) {
	return userProfiles(en.wsOf(cmd))
}

// rawCompleteWords returns the raw words the shell passed to the __complete
// invocation (everything after the __complete/__completeNoDesc token,
// including the word being completed), or nil when this process is not a
// completion request. ValidArgsFunction sees cobra's post-parse argument
// view, where a typed `--` is invisible: the probe parse that runs before
// the real one leaves ArgsLenAtDash pointing past the typed line either way.
// The raw line is the only honest source for whether the cursor sits after
// the dash.
func (en *cli) rawCompleteWords() []string {
	for i, arg := range en.osArgs {
		if arg == "__complete" || arg == "__completeNoDesc" {
			return en.osArgs[i+1:]
		}
	}
	return nil
}

// completeProfile backs read commands: merged-config completion. Every
// positional before `--` is a member of the run-line composition, so each
// such position offers the merged profile names minus those already typed;
// tokens after `--` belong to the child command (enver x) and fall back to
// file completion. Completion is a silent read: the candidates are the whole
// output, so a load warning would be injected into the shell's own stream.
func (en *cli) completeProfile(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if err := en.attachWorkspace(cmd); err != nil {
		return nil, cobra.ShellCompDirectiveError
	}
	raw := en.rawCompleteWords()
	if raw != nil {
		for _, w := range raw[:len(raw)-1] {
			if w == "--" {
				return nil, cobra.ShellCompDirectiveDefault
			}
		}
	}
	names := app.MatchingProfiles(completionOptions(cmd), toComplete)
	out := make([]string, 0, len(names))
	for _, n := range names {
		if !slices.Contains(args, n) {
			out = append(out, n)
		}
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}

// completionOptions points a merged load at the view the completion describes:
// the --file target alone, or the global and local layers the flags select.
func completionOptions(cmd *cobra.Command) app.Options {
	cfgPath, _ := cmd.Flags().GetString("config")
	noLocal, _ := cmd.Flags().GetBool("no-local")
	file, _ := cmd.Flags().GetString("file")
	return app.Options{ConfigPath: cfgPath, NoLocal: noLocal, FilePath: file}
}

// completeProfileInTarget backs mutators: write-target-scoped completion.
func (en *cli) completeProfileInTarget(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveDefault
	}
	return en.targetProfiles(cmd, toComplete), cobra.ShellCompDirectiveNoFileComp
}

// completeProfileInTargetOrRemote backs the two commands that bootstrap a patch
// copy over a name only remote content provides (add and edit): they offer the
// target's own names plus the merged names a remote projects, since those are
// the names they can patch into the target. A user layer's own name stays out —
// a local target refuses a global profile, so offering it would suggest a
// command that fails — and so does a name no pulled content provides. Each verb
// then keeps its own refusals out of the offers: add drops a name its name rule
// rejects, and the global bootstrap drops a name whose record only another
// layer declares.
func (en *cli) completeProfileInTargetOrRemote(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveDefault
	}
	out := en.targetProfiles(cmd, toComplete)
	g, _ := cmd.Flags().GetBool("global")
	var projected []string
	if target, err := en.completionTarget(cmd); err == nil {
		if g {
			projected = app.MatchingRemoteProfilesForTarget(completionOptions(cmd), toComplete, target)
		} else {
			projected = app.MatchingRemoteProfiles(completionOptions(cmd), toComplete)
		}
	}
	for _, name := range projected {
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	if cmd.Name() == "add" {
		out = slices.DeleteFunc(out, func(n string) bool { return !profileNameRe.MatchString(n) })
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}

// codedError carries a process exit code out of a command. main unwraps it:
// a silent error exits with code without printing; others print the message
// first. Without one, main exits 1.
type codedError struct {
	err    error
	code   int
	silent bool
}

func (e *codedError) Error() string { return e.err.Error() }
func (e *codedError) Unwrap() error { return e.err }

// exitErr wraps err as an exit-code-2 failure for main.
func exitErr(err error, code int) error {
	return &codedError{err: err, code: code}
}
