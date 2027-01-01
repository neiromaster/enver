package main

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/remote/gate"
	"github.com/neiromaster/enver/internal/render"
	"github.com/neiromaster/enver/internal/store"
	"github.com/neiromaster/enver/internal/workspace"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

func (en *cli) newValidateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "validate [files...]",
		Short: "Check config health, or named files by their own rules",
		Long: `Check the health of the merged config, or named files by the rules their
own content declares.

With no files, the merged config of the current directory is checked: dangling
extends and extends cycles, empty profiles, ~-marked keys left in plaintext, a
global profile that extends a name only a local or remote layer defines, a
default naming no profile, and profiles older releases resolved differently
(layer-semantics-changed: one copy that sets and unsets a key, several copies
listing the same parent, an unset now hiding a value from a higher layer). Exits
non-zero on an error, and on a warning under --strict.

With file arguments, every named file is checked offline: no store is read, no
network is touched, no key is needed. The file's own content picks the rules.

A file marked sealed: 1 is checked as a standalone snapshot. Validation checks
ciphertext structure without decrypting values or verifying a key.

A file marked publish: true is checked by the rules a consumer's pull applies —
own profile names must be bare, extends only inside the file's own namespace or
the records it declares, no in-file cycles, usable record declarations,
current-era ciphertext — plus the health checks. A file with an enver section
(profiles, remotes, default) and no mark is checked as a local config, where a
profile may be named llm/ollama. A file with neither is skipped and reported as
such; it never fails the run, so one hook over *.yaml leaves the repository's
other YAML alone.

Each finding is one line prefixed with the path as given — <file>: error: ...,
<file>: warning: ..., <file>: note: ... A finding whose next step is one
command gets a second line under it, starting with "  hint: ", with that
command ready to copy. A clean file prints "<file>: ✓ valid for publication",
"<file>: ✓ valid as a sealed snapshot" or "<file>: ✓ valid as a local config".
The summary is the command's error: N of M files failed. Notes never fail.
--strict makes warnings fail, in this mode and the merged one — a ~-marked key
left in plaintext is a warning, so --strict stops a commit on a forgotten
encrypt. A file named by --file joins the same list; a file named more than
once is checked once.

Whether a declared source is reachable is not validate's job: the full
rehearsal is enver pull --file <file>, which fetches the tree and gates every
file the way a consumer's pull will.`,
		Args:          cobra.ArbitraryArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			ws := en.wsOf(cmd)
			var paths []string
			if ws.File != "" {
				paths = append(paths, ws.File)
			}
			paths = append(paths, args...)
			if len(paths) == 0 {
				return en.validateMerged(ws, cmd.OutOrStdout(), cmd.ErrOrStderr())
			}
			return runFileValidate(cmd.OutOrStdout(), paths, en.validateStrict, sessionOf(ws))
		},
	}
}

func (en *cli) initValidatecmd() {
	en.validateCmd.Flags().BoolVar(&en.validateStrict, "strict", false, "warnings fail the check")
}

// validateMerged is the no-files mode: the health of the merged config of the
// current directory. The checks are the merged view's own, so an extends edge
// that crosses layers is judged where it resolves. A user file the loader
// refuses because one copy sets and unsets a key is explained first, so the
// user upgrading from a release that ignored the unset learns what to fix.
func (en *cli) validateMerged(ws *workspace.Workspace, w, errW io.Writer) error {
	session := sessionOf(ws)
	view, err := app.LoadStack(ws.Opts)
	if err != nil {
		for _, is := range setAndUnsetIssues(ws) {
			if printErr := printIssue(w, is, session); printErr != nil {
				return printErr
			}
		}
		return err
	}
	// Isolated-global catches a global profile extending a local-only name.
	globalIssues, err := config.ValidateGlobal(store.GlobalPath(ws.ConfigPath))
	if err != nil {
		return err
	}
	accessIssues, err := fileAccessIssues(ws)
	if err != nil {
		return err
	}
	issues := dedupIssues(slices.Concat(
		view.Validate(),
		globalIssues,
		accessIssues,
	))
	hasErr, hasWarn := false, false
	for _, is := range issues {
		switch is.Severity {
		case config.SeverityError:
			hasErr = true
		case config.SeverityWarning:
			hasWarn = true
		}
		if err := printIssue(w, is, session); err != nil {
			return err
		}
	}
	if len(issues) == 0 {
		if _, err := fmt.Fprintln(w, "✓ config is valid"); err != nil {
			return err
		}
	}
	if hint := markedPlaintextHint(ws, view); hint.Text != "" {
		render.Warning(errW, hint.Text, sessionOf(ws), &hint.Hint)
	}
	// What validate found is by definition a problem in the configuration.
	if hasErr {
		return apperr.New(apperr.Config, "config has errors")
	}
	if en.validateStrict && hasWarn {
		return apperr.New(apperr.Config, "config has warnings treated as errors (--strict)")
	}
	return nil
}

// printIssue states one finding of the merged report on stdout, and the step
// of it on the line after the fact when the step is a command. A sentence
// step is part of the fact's line. The label of the finding goes on the line
// of the fact alone: the step belongs to the finding, and under a label it
// would read as a finding of its own.
func printIssue(w io.Writer, is config.Issue, session render.Session) error {
	label := string(is.Severity)
	if is.File != "" {
		label = is.File + ": " + label
	}
	lines := issueLines(is, session)
	if _, err := fmt.Fprintln(w, label+": "+lines[0]); err != nil {
		return err
	}
	for _, line := range lines[1:] {
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	return nil
}

// userFiles lists the files the merged view reads that the user writes, each
// with the label findings name it by.
func userFiles(ws *workspace.Workspace) []struct{ path, label string } {
	files := []struct{ path, label string }{{store.GlobalPath(ws.ConfigPath), "global"}}
	if !ws.NoLocal {
		files = append(files, struct{ path, label string }{store.LocalPath(), "local"})
	}
	return files
}

// setAndUnsetIssues reads each user file the lenient way the loader no longer
// does and reports the copies that set and unset one key. A file that cannot
// be read at all reports nothing here; the load error names it.
func setAndUnsetIssues(ws *workspace.Workspace) []config.Issue {
	var issues []config.Issue
	for _, f := range userFiles(ws) {
		cfg, err := config.LoadTarget(f.path, ws.File != "")
		if err != nil {
			continue
		}
		for _, is := range config.SetAndUnset(cfg) {
			is.File = f.label
			issues = append(issues, is)
		}
	}
	return issues
}

// fileAccessIssues checks the global and local files the merged view reads
// for plaintext secrets others can read. Each file is judged by what it
// declares itself, not by what it inherits.
func fileAccessIssues(ws *workspace.Workspace) ([]config.Issue, error) {
	var issues []config.Issue
	for _, f := range userFiles(ws) {
		cfg, err := config.LoadTarget(f.path, ws.File != "")
		if err != nil {
			return nil, err
		}
		issues = append(issues, config.ValidateFileAccess(f.path, f.label, cfg)...)
	}
	return issues, nil
}

// fileVerdict is one named file's full outcome: the lines to print for it, and
// how it counts toward the run's summary.
type fileVerdict struct {
	lines  []string
	failed bool
	// skipped marks a file that is not an enver config: it counts toward
	// neither the checked nor the failed total.
	skipped bool
	// strictOnly marks a file whose worst findings are warnings, so only
	// --strict fails it. The summary names the flag as the cause through these
	// files alone.
	strictOnly bool
	// warned marks a file with a warning among its findings, whatever else
	// it has. A caller that says what to do about warnings asks here and not
	// of the lines: the path opens every line, so a word in the path would
	// read as a finding.
	warned bool
}

// checkFile is one file's bytes by the rules its own content declares: the
// lines to print for it, and whether it failed — an error, or a warning under
// strict. The report is read, not copied after a failure, so it carries no
// flags of a session.
func checkFile(path string, data []byte, strict bool) (lines []string, failed bool) {
	v := checkFileVerdict(path, data, strict, render.Session{})
	return v.lines, v.failed
}

// checkFileVerdict is the full per-file check. The content picks its rule set:
// a publish mark is judged as the content a pull would fetch, an unmarked file
// with an enver section as its own local config, and a file that is neither is
// skipped. Findings render under the path, ordered errors, warnings, notes. A
// finding whose next step is a command states it on the line after the fact,
// with the flags of the session: the command is about the file the finding is
// about, which a flag of the session may name another one than.
func checkFileVerdict(path string, data []byte, strict bool, session render.Session) fileVerdict {
	kind, unknownKeys, err := config.InspectFile(data)
	if err != nil {
		return fileVerdict{failed: true, lines: []string{fmt.Sprintf("%s: error: %s", path, checkErrLine(err))}}
	}
	if kind == config.FileNotEnver {
		return fileVerdict{skipped: true, lines: []string{path + ": skipped: not an enver config"}}
	}
	mode := gate.Local
	if kind == config.FilePublish {
		mode = gate.Publish
	}
	var (
		errs, warns, notes []string
		hadErr, hadWarn    bool
	)
	// emit states one finding under the path. fact carries a sentence step
	// after the fact already; a step that is a command goes on the line after
	// the fact, under no label: it belongs to the finding, and the label would
	// read as a finding of its own. Both lines go to the list of the finding's
	// severity together, so the step stays under its fact.
	emit := func(sev config.Severity, fact string, step apperr.Hint) {
		line := fmt.Sprintf("%s: %s: %s", path, sev, oneLine(fact))
		var hintLine string
		if step.Run != nil {
			hintLine = "  hint: " + render.Step(step, session)
		}
		var to *[]string
		switch sev {
		case config.SeverityError:
			to, hadErr = &errs, true
		case config.SeverityWarning:
			to, hadWarn = &warns, true
		default:
			to = &notes
		}
		*to = append(*to, line)
		if hintLine != "" {
			*to = append(*to, hintLine)
		}
	}
	for _, key := range unknownKeys {
		emit(config.SeverityError, fmt.Sprintf("unknown top-level key %q", key), apperr.Hint{})
	}
	var doc model.Document
	var findings []gate.Finding
	if kind == config.FileSealed {
		doc, err = model.DecodeFile(data, path)
	} else {
		doc, findings, err = gate.Check(data, mode, "")
	}
	cfg := config.FromModel(doc)
	if err != nil {
		emit(config.SeverityError, checkErrLine(err), apperr.Hint{})
	} else {
		// Publish mode adds one rule of its own: the pull refuses an extends
		// target naming a declared no-prefix record one stage later, with its
		// own message, so Gate stays silent on the shape and validate names it
		// where the author can act on it.
		if mode == gate.Publish {
			findings = append(findings, gate.NoPrefixExtendsFindings(doc)...)
		}
		refused := false
		for _, f := range findings {
			refused = refused || f.Severity == config.SeverityError
			fact := f.Text
			step, _ := f.NextStep()
			if step.Text != "" {
				fact += "; " + step.Text
			}
			emit(f.Severity, fact, step)
		}
		if cfg.Sealed {
			for _, is := range config.Validate(cfg) {
				emit(is.Severity, is.String(), is.Step)
			}
		} else {
			for _, is := range config.ValidateOwn(cfg) {
				// A value this build cannot read was refused above, in the words
				// the pull uses for the same file.
				if is.Kind == config.KindUnreadableValue {
					continue
				}
				emit(config.SeverityWarning, is.String(), is.Step)
			}
		}
		for _, is := range config.ValidateFileAccess(path, "", cfg) {
			emit(is.Severity, is.String(), is.Step)
		}
		// A default governs the commands that fall back to it, so only a local
		// config is judged by it: Project drops a remote's default, so a publish
		// file's default has no effect.
		if kind == config.FileLocal {
			for _, is := range config.ValidateDefault(cfg) {
				emit(is.Severity, is.String(), is.Step)
			}
		}
		// A parse the check refused decodes to an empty view, which would read
		// as declaring nothing; only a completed check may say that.
		if kind == config.FilePublish && !refused && len(cfg.Profiles) == 0 && len(cfg.Remotes) == 0 {
			marked := config.Issue{Kind: config.KindMarkedEmpty, Severity: config.SeverityWarning}
			emit(config.SeverityWarning, marked.Reason(), apperr.Hint{})
		}
	}
	lines := slices.Concat(errs, warns, notes)
	if len(lines) == 0 {
		label := "valid as a local config"
		switch kind {
		case config.FilePublish:
			label = "valid for publication"
		case config.FileSealed:
			label = "valid as a sealed snapshot"
		}
		lines = []string{path + ": ✓ " + label}
	}
	return fileVerdict{
		lines:      lines,
		failed:     hadErr || (strict && hadWarn),
		strictOnly: strict && hadWarn && !hadErr,
		warned:     hadWarn,
	}
}

// indentRun matches a newline with the indentation that follows it, the shape
// multi-line error texts leave behind.
var indentRun = regexp.MustCompile(`\n[ \t]*`)

// oneLine renders one message on one line: each newline run, with the
// indentation that follows it, becomes a single space. Every line validate
// prints is one finding, so no source of text may fold onto two.
func oneLine(msg string) string {
	return indentRun.ReplaceAllString(msg, " ")
}

// checkErrLine renders an error from the check on one line. A *yaml.TypeError
// reports each decode fault it carries joined with "; ", which keeps a file
// with several bad values to one line that names all of them.
func checkErrLine(err error) string {
	var typeErr *yaml.TypeError
	if errors.As(err, &typeErr) {
		return strings.Join(typeErr.Errors, "; ")
	}
	return oneLine(err.Error())
}

// dedupPaths drops repeated paths, keyed by filepath.Clean so two spellings of
// one file count once. The first spelling is kept and input order preserved:
// the path as given is the label a finding prints under.
func dedupPaths(paths []string) []string {
	seen := make(map[string]bool, len(paths))
	var out []string
	for _, p := range paths {
		key := filepath.Clean(p)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, p)
	}
	return out
}

// runFileValidate checks the named paths in order and prints each file's lines
// under the previous one's. A file named more than once is checked once. A path
// nothing can be read from counts as checked and failed; a skipped file counts
// toward neither total. The returned error is the run's summary, so main exits
// 1 with it on stderr.
func runFileValidate(w io.Writer, paths []string, strict bool, session render.Session) error {
	paths = dedupPaths(paths)
	checked, failed := 0, 0
	warnFailed := false
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			// The path is already the line's label, so the message names only
			// the fault: a *fs.PathError would repeat it.
			var pathErr *fs.PathError
			if errors.As(err, &pathErr) {
				err = pathErr.Err
			}
			line := fmt.Sprintf("%s: error: cannot read: %v", path, err)
			if errors.Is(err, fs.ErrNotExist) {
				line = fmt.Sprintf("%s: error: config file does not exist", path)
			}
			if _, err := fmt.Fprintln(w, line); err != nil {
				return err
			}
			checked++
			failed++
			continue
		}
		v := checkFileVerdict(path, data, strict, session)
		for _, line := range v.lines {
			if _, err := fmt.Fprintln(w, line); err != nil {
				return err
			}
		}
		if v.skipped {
			continue
		}
		checked++
		if v.failed {
			failed++
		}
		warnFailed = warnFailed || v.strictOnly
	}
	if failed == 0 {
		return nil
	}
	summary := fmt.Sprintf("%d of %d files failed", failed, checked)
	if warnFailed {
		summary += " (warnings treated as errors)"
	}
	return apperr.New(apperr.Config, summary)
}

// dedupIssues collapses findings both passes report, preferring the file-scoped
// variant; sorted by file then profile.
func dedupIssues(issues []config.Issue) []config.Issue {
	type key struct {
		profile string
		kind    config.IssueKind
		target  string
	}
	best := map[key]config.Issue{}
	for _, is := range issues {
		k := key{is.Profile, is.Kind, is.Target}
		cur, ok := best[k]
		if !ok || (is.File != "" && cur.File == "") {
			best[k] = is
		}
	}
	out := make([]config.Issue, 0, len(best))
	for _, is := range best {
		out = append(out, is)
	}
	slices.SortFunc(out, func(a, b config.Issue) int {
		return cmp.Or(
			cmp.Compare(a.File, b.File),
			cmp.Compare(a.Profile, b.Profile),
			cmp.Compare(a.Kind, b.Kind),
		)
	})
	return out
}
