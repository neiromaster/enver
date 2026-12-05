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
	"github.com/neiromaster/enver/internal/config"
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

var globalFlags globalOptions

var rootCmd = &cobra.Command{
	Use:   "enver",
	Short: "Inject environment variables from layered YAML profiles into a command",
	Long: `enver — environment profile injector.

Runs commands with environment variables from named, layered YAML profiles —
the user config ($XDG_CONFIG_HOME/enver/config.yaml) plus ./.enver.yaml in the
current directory — without touching any tool's own config.`,
	SilenceUsage:  true,
	SilenceErrors: true,
}

func init() {
	rootCmd.Version = version.String()

	pf := rootCmd.PersistentFlags()
	pf.StringVar(&globalFlags.configPath, "config", "", "override the global config file")
	pf.StringVar(&globalFlags.keyPath, "key", "", "key file (or ENVER_KEY env)")
	pf.BoolVar(&globalFlags.noLocal, "no-local", false, "ignore the ./.enver.yaml layer when reading")
	pf.BoolVar(&globalFlags.noExpand, "no-expand", false, "do not expand $VAR references")
	pf.BoolVarP(&globalFlags.global, "global", "g", false, "write to the global config (mutating commands; a profile only it holds, and every new profile, goes there anyway)")
	pf.BoolVar(&globalFlags.local, "local", false, "write to ./.enver.yaml (mutating commands; a profile only it holds goes there anyway)")
	pf.StringVar(&globalFlags.chdir, "chdir", "", "run as if started from this directory (.enver.yaml, relative --config and relative --file resolve against it)")
	pf.StringVarP(&globalFlags.file, "file", "f", "", "work on this config file as the whole config (no global or ./.enver.yaml layer); content pulled for it is stored in .enver/<file> beside it")

	rootCmd.AddCommand(xCmd, showCmd, exportCmd, dotenvCmd, importCmd, listCmd, keygenCmd, encryptCmd, decryptCmd, addCmd, defaultCmd, validateCmd, publishCmd, removeCmd, renameCmd, duplicateCmd, editCmd, updateCmd, pullCmd, sealCmd)

	rootCmd.PersistentPreRunE = func(cmd *cobra.Command, args []string) error {
		if err := attachWorkspace(cmd); err != nil {
			return err
		}
		return requireReadableFile(cmd, wsOf(cmd))
	}

	applyHelpLayout(rootCmd)
}

// loadWarningsOut is where the advisories a merged load collects are printed:
// stderr, so a command's stdout stays the machine-readable output it promises.
// A var so tests can capture the stream.
var loadWarningsOut io.Writer = os.Stderr

// renderLoadWarnings is the one sink for load-time advisories, wired to
// the workspace's Warn sink: every read command, TUI entry, and the x path before it hands
// the process to the child reports them the same way, and none of them needs its
// own copy of the wiring.
func renderLoadWarnings(warnings []string) {
	flags := hintFlags()
	for _, warning := range warnings {
		_, _ = fmt.Fprintf(loadWarningsOut, "warning: %s\n", withHintFlags(warning, flags))
	}
}

// renderNotice prints a one-line note from app on stderr (loadWarningsOut),
// prefixed like the CLI's own errors.
func renderNotice(msg string) {
	_, _ = fmt.Fprintf(loadWarningsOut, "enver: %s\n", withHintFlags(msg, hintFlags()))
}

func main() {
	c, err := rootCmd.ExecuteC()
	if err == nil {
		return
	}
	flags := ""
	if c != nil {
		flags = hintFlagsFor(wsOf(c))
	}
	var ce *codedError
	if errors.As(err, &ce) {
		if !ce.silent {
			fmt.Fprintf(os.Stderr, "enver: %s\n", withHintFlags(ce.err.Error(), flags))
		}
		os.Exit(ce.code)
	}
	fmt.Fprintf(os.Stderr, "enver: %s\n", withHintFlags(err.Error(), flags))
	os.Exit(1)
}

// flagsFromGlobals copies the parsed root flags. It is the one reader of
// globalFlags: everything else takes the Workspace built from it.
func flagsFromGlobals() workspace.Flags {
	return workspace.Flags{
		Chdir:      globalFlags.chdir,
		ConfigPath: globalFlags.configPath,
		KeyPath:    globalFlags.keyPath,
		File:       globalFlags.file,
		NoLocal:    globalFlags.noLocal,
		NoExpand:   globalFlags.noExpand,
		Global:     globalFlags.global,
		Local:      globalFlags.local,
	}
}

// buildWorkspace applies the root flags once — --chdir, then --file — and
// returns the session the command runs in. PersistentPreRunE and the
// completion functions, which bypass it, both come through here.
func buildWorkspace() (*workspace.Workspace, error) {
	ws, err := workspace.New(flagsFromGlobals())
	if err != nil {
		return nil, err
	}
	return withTerminal(ws), nil
}

// promptPassword reads a hidden passphrase from the terminal, and interactive
// reports whether one is attached; tests replace both.
var (
	promptPassword = ui.Password
	interactive    = ui.Interactive
)

// withTerminal gives the session the terminal and the output sinks the use
// cases report through: whether a prompt can be shown, the passphrase
// prompt, and where load advisories and notices are printed.
func withTerminal(ws *workspace.Workspace) *workspace.Workspace {
	ws.Opts.Interactive = func() bool { return interactive() }
	ws.Opts.Prompt = func(prompt string) (string, error) { return promptPassword(prompt) }
	ws.Opts.Warn = renderLoadWarnings
	ws.Opts.Notice = renderNotice
	return ws
}

// wsOf returns the workspace PersistentPreRunE put on cmd's context. A
// command run without it (a test calling RunE) gets the workspace the flags
// describe, without applying --chdir or --file a second time.
func wsOf(cmd *cobra.Command) *workspace.Workspace {
	if cmd != nil {
		if ws := workspace.FromContext(cmd.Context()); ws != nil {
			return ws
		}
	}
	return withTerminal(workspace.Describe(flagsFromGlobals()))
}

// attachWorkspace builds the workspace for a completion function, which runs
// without PersistentPreRunE, and puts it on cmd's context for wsOf.
func attachWorkspace(cmd *cobra.Command) error {
	ws, err := buildWorkspace()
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
func applyGlobalFlags() error {
	_, err := buildWorkspace()
	return err
}

// applyChdir applies --chdir alone (tests).
func applyChdir() error {
	return app.Chdir(globalFlags.chdir)
}

// applyFile applies --file alone, without --chdir (tests).
func applyFile() error {
	f := flagsFromGlobals()
	f.Chdir = ""
	_, err := workspace.New(f)
	return err
}

// target scopes ws to the file a write to profile name goes to, asking on a
// terminal when both user layers hold it.
func target(ws *workspace.Workspace, name string) (*workspace.Workspace, error) {
	var choose workspace.Chooser
	if interactive() {
		choose = chooseLayer
	}
	t, err := ws.TargetFor(name, choose)
	var both *workspace.BothLayersError
	if errors.As(err, &both) {
		return nil, fmt.Errorf("profile %q exists in both %s and %s; pass --local or --global", both.Name, displayPath(both.Global), displayPath(both.Local))
	}
	if err != nil || name == "" || ws.Global || ws.File != "" || ws.NoLocal || !t.Global {
		return t, err
	}
	// A name neither user layer holds is a new profile — or a patch copy of
	// remote content. The user config only sees records it declares itself,
	// so a patch of a remote declared in ./.enver.yaml alone lands there.
	silent := ws.Opts
	silent.Warn = nil
	merged, err := app.Load(silent)
	if err != nil || !config.IsRemoteLayer(merged.ProfileLayer[name]) {
		return t, nil
	}
	global, err := config.LoadFile(ws.GlobalPath())
	if err != nil {
		return nil, err
	}
	if !config.RemoteRecordVisible(merged, global, name) {
		return ws.Scoped(false), nil
	}
	return t, nil
}

// chooseLayer asks which of the files holding name a write goes to.
func chooseLayer(name string, paths []string) (int, error) {
	opts := make([]ui.Option, len(paths))
	for i, p := range paths {
		opts[i] = ui.Option{Value: strconv.Itoa(i), Label: displayPath(p)}
	}
	picked, err := uiSelect(fmt.Sprintf("Profile %q is in both files; which one?", name), opts)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(picked)
}

// uiSelect is the single-choice prompt; tests replace it.
var uiSelect = ui.Select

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
func loadTargetFor(ws *workspace.Workspace, name string) (*workspace.Workspace, string, config.Config, error) {
	ws, err := target(ws, name)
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
		return fmt.Errorf("config file %s does not exist; create it with `%s`", ws.File, hint(ws, "add"))
	}
	return nil
}

// hintFlags reproduces the invocation's relocation flags in a hint line, in the
// order applyGlobalFlags applies them, so a hint copied back into the original
// shell addresses the same config file. Layer-selecting flags stay out: -g and
// --no-local pick the command's own layer rather than replaying the view.
func hintFlags() string { return hintFlagsFor(wsOf(nil)) }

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

func requireInteractive(what string) error {
	if interactive() {
		return nil
	}
	return fmt.Errorf("%s required; pass it as an argument (stdin is not a terminal)", what)
}

func interactiveOnly(name string) error {
	if interactive() {
		return nil
	}
	return fmt.Errorf("%s is interactive; run it in a terminal", name)
}

// aborted prints the shared notice for a declined destructive confirm and
// returns the write error, so declining exits 0 instead of reading as a
// failure. Call it on the stream the command prints its notices to (stdout).
func aborted(w io.Writer) error {
	_, err := fmt.Fprintln(w, "\naborted")
	return err
}

// underViewFor answers the view a patch session's backdrop resolves against:
// the merged view while the target holds no copy of name (a bootstrap bases on
// the merged remote projection), else the under-view that holds the name out of
// the target layer, so the remote shows through the copy.
func underViewFor(ws *workspace.Workspace, merged config.Config, name string, bootstrap bool) (config.Config, error) {
	if bootstrap {
		return merged, nil
	}
	return app.LoadUnderView(ws.Opts, ws.TargetLayer(), name)
}

// patchRemoteFor names the remote a patch session bases on, or "" when the name
// resolves to no remote content. The --global rule for patches lives here: a
// record the global file does not declare is refused while the target holds no
// copy, and once it holds one the invisible record simply yields no base, since
// the copy would mean nothing outside this directory.
func patchRemoteFor(ws *workspace.Workspace, view, targetCfg config.Config, name string, bootstrap bool) (string, error) {
	remote, ok := config.RemoteName(view.ProfileLayer[name])
	if !ok {
		return "", nil
	}
	if ws.Global && !config.RemoteRecordVisible(view, targetCfg, name) {
		if bootstrap {
			return "", patchRecordRefusal(name, remote)
		}
		return "", nil
	}
	return remote, nil
}

// underLayers reads the stack a write sits on, nearest first: the global file
// under a local write, and every pulled remote below that. Under --file the
// file replaces the user layers, so only the remotes pulled for it remain. A
// remote never folds over a user layer, whichever layer declares its record, so
// the records come from the merged view the write's marks are answered against.
// The advisories about that content are the merged load's to report, which is
// why they are dropped here. A secret mark inherited from any of those layers
// cannot be guessed, so their read errors surface here rather than as a quietly
// unmarked key.
func underLayers(ws *workspace.Workspace, merged config.Config) ([]config.Layer, error) {
	remotes, _, err := config.RemoteLayers(merged.Store, merged.Remotes)
	if err != nil {
		return nil, err
	}
	under := make([]config.Layer, 0, len(remotes)+1)
	if ws.File == "" && !ws.Global {
		global, err := config.LoadFile(store.GlobalPath(ws.ConfigPath))
		if err != nil {
			return nil, err
		}
		under = append(under, config.Layer{Label: config.LayerGlobal, Config: global})
	}
	// RemoteLayers folds in sorted record order, so the last one is the nearest
	// layer under the target.
	for i := len(remotes) - 1; i >= 0; i-- {
		under = append(under, remotes[i])
	}
	return under, nil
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

// pickerConfig is the extends-picker set: merged by default (a local profile may
// extend a global one), global-only under --global.
func pickerConfig(ws *workspace.Workspace, merged config.Config) (config.Config, error) {
	if ws.Global {
		return config.LoadFile(store.GlobalPath(ws.ConfigPath))
	}
	return merged, nil
}

// notFoundInTarget hints at --global when the profile lives in the other layer,
// and at the remedy remote content leaves when the profile lives only there: a
// patch copy for a writer, the removal of the record for a delete. Under --file
// there is no other user layer to point at, so only the remote hint remains.
func notFoundInTarget(ws *workspace.Workspace, name, target, verb string) error {
	if ws.File == "" {
		other := store.LocalPath()
		if target == other {
			other = store.GlobalPath(ws.ConfigPath)
		}
		if c, err := config.LoadFile(other); err == nil {
			if _, ok := c.Profiles[name]; ok {
				if ws.Global {
					return fmt.Errorf("profile %q not found in global config; it is local — run without --global", name)
				}
				return fmt.Errorf("profile %q not found in local .enver.yaml; it is global — pass --global (-g)", name)
			}
		}
	}
	// A merged load that fails here would only replace a message the caller
	// already knows is a miss, so the plain not-found answer stands.
	if merged, err := app.Load(ws.Opts); err == nil {
		if remote, ok := config.RemoteName(merged.ProfileLayer[name]); ok {
			return remoteOnlyRefusal(ws, name, remote, verb)
		}
	}
	return fmt.Errorf("profile %q not found", name)
}

// remoteOnlyRefusal names the remedy for a profile only remote content provides.
// A delete cannot patch anything, so it points at the pull that removes the
// content; every other verb points at the patch copy that claims the name.
func remoteOnlyRefusal(ws *workspace.Workspace, name, remote, verb string) error {
	switch verb {
	case "remove", "rename", "duplicate":
		return fmt.Errorf("profile %q comes from remote %q and has no copy here; remove the remote content with `%s`", name, remote, hint(ws, "pull", "--rm", topRecord(remote)))
	}
	return fmt.Errorf("profile %q comes from remote %q and has no copy here; add a patch copy first (`%s`)", name, remote, addCommandLine(ws, name))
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

func targetProfiles(cmd *cobra.Command, toComplete string) []string {
	if err := attachWorkspace(cmd); err != nil {
		return nil
	}
	cfg, err := completionTarget(cmd)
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
func completionTarget(cmd *cobra.Command) (config.Config, error) {
	return userProfiles(wsOf(cmd))
}

// osArgs is the seam completion tests use to fake the raw __complete line.
var osArgs = os.Args

// rawCompleteWords returns the raw words the shell passed to the __complete
// invocation (everything after the __complete/__completeNoDesc token,
// including the word being completed), or nil when this process is not a
// completion request. ValidArgsFunction sees cobra's post-parse argument
// view, where a typed `--` is invisible: the probe parse that runs before
// the real one leaves ArgsLenAtDash pointing past the typed line either way.
// The raw line is the only honest source for whether the cursor sits after
// the dash.
func rawCompleteWords() []string {
	for i, arg := range osArgs {
		if arg == "__complete" || arg == "__completeNoDesc" {
			return osArgs[i+1:]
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
func completeProfile(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if err := attachWorkspace(cmd); err != nil {
		return nil, cobra.ShellCompDirectiveError
	}
	raw := rawCompleteWords()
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
func completeProfileInTarget(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveDefault
	}
	return targetProfiles(cmd, toComplete), cobra.ShellCompDirectiveNoFileComp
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
func completeProfileInTargetOrRemote(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveDefault
	}
	out := targetProfiles(cmd, toComplete)
	g, _ := cmd.Flags().GetBool("global")
	var projected []string
	if target, err := completionTarget(cmd); err == nil {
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
