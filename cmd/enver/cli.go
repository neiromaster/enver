package main

import (
	"io"
	"os"
	"time"

	"github.com/neiromaster/enver/internal/keys"
	"github.com/neiromaster/enver/internal/remote/fetch"
	"github.com/neiromaster/enver/internal/remote/source"
	"github.com/neiromaster/enver/internal/ui"
	"github.com/neiromaster/enver/internal/update"
	"github.com/spf13/cobra"
)

// cli is one enver invocation's command tree and everything it reads that
// is not a constant: the parsed flags, the commands themselves, and the seams
// tests replace. newCLI builds a fresh one, so nothing lives in package state.
type cli struct {
	addCmd               *cobra.Command
	completionShell      string
	completionPrintPath  bool
	completionInstallCmd *cobra.Command
	zshFpath             func() ([]string, error)
	powerShellProfile    func() (string, error)
	dirWritable          func(dir string) bool
	keygenRandom         bool
	keygenForce          bool
	keygenWeak           bool
	uiConfirm            func(title string, defaultYes bool) (bool, error)
	keygenCmd            *cobra.Command
	encryptCmd           *cobra.Command
	decryptCmd           *cobra.Command
	defaultClear         bool
	defaultCmd           *cobra.Command
	dotenvOut            string
	dotenvNoHeader       bool
	dotenvForce          bool
	dotenvCmd            *cobra.Command
	duplicateCmd         *cobra.Command
	editCmd              *cobra.Command
	editEditor           bool
	// editIn answers the question after a refused edit; tests replace it.
	editIn io.Reader
	// runEditor starts the external editor of edit --editor; tests replace
	// it so no editor starts.
	runEditor     func(name string, args []string) error
	importReplace bool
	importForce   bool
	importExtends string
	importCmd     *cobra.Command
	// keychain is the system keychain the key chain reads; tests replace it
	// with an in-memory store.
	keychain     keys.Keychain
	keyCmd       *cobra.Command
	keyMoveCmd   *cobra.Command
	keyImportCmd *cobra.Command
	keyMoveTo    string
	keyForce     bool
	listFormat   string
	listCmd      *cobra.Command
	publishSet   bool
	publishClear bool
	publishCmd   *cobra.Command
	// pullFetch is the network seam: nil fetches through the default fetcher,
	// tests replace it so a pull runs hermetic.
	pullFetch func(rawURL string, ref string) ([]byte, string, error)
	// pullGistHead is the gist-revision seam, replaced by tests like pullFetch.
	pullGistHead func(rawURL string) (string, string)
	// pullTags and pullHeadCommit are the default-pin seams of a github source
	// registered without a ref, replaced by tests like pullFetch; nil asks the
	// default fetcher.
	pullTags       func(owner, repo string) ([]string, bool)
	pullHeadCommit func(owner, repo string) string
	pullResolveRef source.RefResolver
	// pullForce accepts a takeover without asking; remote add and the pull
	// alias share it, since both registers and updates can take over patches.
	pullForce bool
	// pullList and pullRm only catch the removed pull modes so the refusal can
	// name the command that replaced them.
	pullList bool
	pullRm   bool
	// pullAllowPrivate lets a remote fetch connect to loopback, link-local,
	// CGNAT and private addresses.
	pullAllowPrivate bool
	pullCmd          *cobra.Command
	// remoteCmd is the remote command group; its subcommands drive add, list,
	// update, diff, rm and pin.
	remoteCmd          *cobra.Command
	remoteAddCmd       *cobra.Command
	remoteListCmd      *cobra.Command
	remoteUpdateCmd    *cobra.Command
	remoteDiffCmd      *cobra.Command
	remoteRmCmd        *cobra.Command
	remotePinCmd       *cobra.Command
	remoteAs           string
	remoteNoPrefix     bool
	remoteYes          bool
	remoteDryRun       bool
	remoteUpdateDryRun bool
	remoteRefresh      bool
	// pullListNow is the clock the freshness listing ages a pull against; tests pin
	// it so the rendered age is stable.
	pullListNow func() time.Time
	removeYes   bool
	removeCmd   *cobra.Command
	renameCmd   *cobra.Command
	globalFlags globalOptions
	rootCmd     *cobra.Command
	// loadWarningsOut is where the advisories a merged load collects are printed:
	// stderr, so a command's stdout stays the machine-readable output it promises.
	// A var so tests can capture the stream.
	loadWarningsOut   io.Writer
	warnedLegacyCache bool
	// errorOut is where a refusal is printed before the process exits. A var so
	// tests can capture the stream.
	errorOut       io.Writer
	promptPassword func(prompt string) (string, error)
	interactive    func() bool
	// uiSelect is the single-choice prompt; tests replace it.
	uiSelect func(title string, options []ui.Option) (string, error)
	// osArgs is the seam completion tests use to fake the raw __complete line.
	osArgs          []string
	sealOut         string
	sealForce       bool
	sealCmd         *cobra.Command
	showCmd         *cobra.Command
	exportCmd       *cobra.Command
	showNoMask      bool
	showFormat      string
	showOnly        []string
	showKeysOnly    bool
	diffCmd         *cobra.Command
	diffFormat      string
	diffNoMask      bool
	exportFormat    string
	exportHook      string
	hookCmd         *cobra.Command
	currentCmd      *cobra.Command
	shimCmd         *cobra.Command
	shimAs          string
	shimDir         string
	shimForce       bool
	writerIsTTY     func(w io.Writer) bool
	updateCmd       *cobra.Command
	execPath        func() (string, error)
	delegate        func(name string, args []string) error
	newUpdateClient func() *update.Client
	updateSystem    func() update.System
	// validateStrict is the --strict flag: a warning is graded as a failure.
	validateStrict bool
	validateCmd    *cobra.Command
	doctorCmd      *cobra.Command
	xCmd           *cobra.Command
	// xLaunch starts the child of x; nil is the real launcher. Tests replace
	// it so nothing is started.
	xLaunch    func([]string, []string, []string, string, io.Writer) (int, error)
	allowCmd   *cobra.Command
	denyCmd    *cobra.Command
	trustCmd   *cobra.Command
	trustPrune bool
	// askable reports whether a question about a file can be asked: it is
	// asked only on a terminal. Tests replace it. trustIn and trustOut are
	// where the untrusted-file question is read and shown.
	askable  func() bool
	trustIn  io.Reader
	trustOut io.Writer
}

// newCLI builds the command tree with its defaults and flags.
// defaultKeychain makes the machine's keychain. Tests replace it so no
// in-process command reaches the real OS keychain.
var defaultKeychain = keys.DefaultKeychain

func newCLI() *cli {
	en := &cli{}
	en.addCmd = en.newAddCmd()
	en.completionInstallCmd = en.newCompletionInstallCmd()
	en.zshFpath = en.defaultZshFpath()
	en.powerShellProfile = en.defaultPowerShellProfile()
	en.dirWritable = en.defaultDirWritable()
	en.uiConfirm = ui.Confirm
	en.keygenCmd = en.newKeygenCmd()
	en.encryptCmd = en.newEncryptCmd()
	en.decryptCmd = en.newDecryptCmd()
	en.defaultCmd = en.newDefaultCmd()
	en.dotenvCmd = en.newDotenvCmd()
	en.duplicateCmd = en.newDuplicateCmd()
	en.editCmd = en.newEditCmd()
	en.editIn = os.Stdin
	en.runEditor = en.defaultRunEditor()
	en.importCmd = en.newImportCmd()
	en.keychain = defaultKeychain()
	en.keyCmd = en.newKeyCmd()
	en.listCmd = en.newListCmd()
	en.publishCmd = en.newPublishCmd()
	en.pullGistHead = fetch.GistHead
	en.pullCmd = en.newPullCmd()
	en.remoteCmd = en.newRemoteCmd()
	en.pullListNow = time.Now
	en.removeCmd = en.newRemoveCmd()
	en.renameCmd = en.newRenameCmd()
	en.rootCmd = en.newRootCmd()
	en.loadWarningsOut = os.Stderr
	en.errorOut = os.Stderr
	en.promptPassword = ui.Password
	en.interactive = ui.Interactive
	en.uiSelect = ui.Select
	en.osArgs = os.Args
	en.sealCmd = en.newSealCmd()
	en.showCmd = en.newShowCmd()
	en.diffCmd = en.newDiffCmd()
	en.exportCmd = en.newExportCmd()
	en.hookCmd = en.newHookCmd()
	en.currentCmd = en.newCurrentCmd()
	en.shimCmd = en.newShimCmd()
	en.writerIsTTY = en.defaultWriterIsTTY()
	en.updateCmd = en.newUpdateCmd()
	en.execPath = en.defaultExecPath()
	en.delegate = en.defaultDelegate()
	en.newUpdateClient = func() *update.Client { return update.NewClient(update.APIBase) }
	en.updateSystem = update.DefaultSystem
	en.validateCmd = en.newValidateCmd()
	en.doctorCmd = en.newDoctorCmd()
	en.xCmd = en.newXCmd()
	en.allowCmd = en.newAllowCmd()
	en.denyCmd = en.newDenyCmd()
	en.trustCmd = en.newTrustCmd()
	en.askable = askTerminal
	en.trustIn = os.Stdin
	en.trustOut = os.Stderr
	en.initCompletioninstall()
	en.initCryptcmd()
	en.initDefaultcmd()
	en.initDiff()
	en.initDotenvcmd()
	en.initEdit()
	en.initImportcmd()
	en.initKeycmd()
	en.initList()
	en.initPublishcmd()
	en.initPullcmd()
	en.initRemotecmd()
	en.initRemovecmd()
	en.initRoot()
	en.initSealcmd()
	en.initShimcmd()
	en.initShow()
	en.initUpdatecmd()
	en.initValidatecmd()
	return en
}

func main() { newCLI().main() }
