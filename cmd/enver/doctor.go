package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/render"
	"github.com/neiromaster/enver/internal/store"
	"github.com/neiromaster/enver/internal/version"
	"github.com/neiromaster/enver/internal/workspace"
	"github.com/spf13/cobra"
)

// The markers a doctor row leads with: a check that passed, an advisory that
// did not fail the run, and a check that failed.
const (
	doctorOK   = "✓"
	doctorWarn = "!"
	doctorFail = "✗"
)

// doctorLabelWidth is the width of the label column the doctor rows align on.
const doctorLabelWidth = 11

// doctorRow is one line of the doctor report: the verdict marker, the check
// it answers, the fact, and the command that fixes what was flagged.
type doctorRow struct {
	marker string
	label  string
	text   string
	hint   *apperr.Hint
}

func (en *cli) newDoctorCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check the install, config files, key, remotes and completions",
		Long: `Check this machine's enver setup and print one row per check: the version and
how it was installed, the config files with their permissions and validity,
the key, each remote record's pull state, and whether the completion script
is installed. A local ./.enver.yaml that is not trusted is reported as not
loaded, and one that is loaded names the global profiles it overrides.

A check that finds something to fix is marked ! (an advisory) or ✗ (a failure)
and carries the command that resolves it. Nothing is fetched and nothing is
asked: the report reads local files and the cached state of earlier pulls
only. The run exits 1 when any check failed, 0 otherwise.`,
		Example: `  enver doctor
  enver doctor --file team.yaml`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return en.runDoctor(cmd, cmd.OutOrStdout())
		},
	}
}

// runDoctor prints the checks and fails the run when any of them failed.
func (en *cli) runDoctor(cmd *cobra.Command, w io.Writer) error {
	ws := en.wsOf(cmd)
	session := sessionOf(ws)
	view, loadErr := app.LoadStack(quietLoad(ws.Opts))

	var rows []doctorRow
	rows = append(rows, en.doctorVersionRow())
	rows = append(rows, en.doctorConfigRow(ws, view, loadErr))
	if ws.File == "" {
		rows = append(rows, en.doctorLocalRow(ws))
	}
	rows = append(rows, en.doctorKeyRow(ws))
	if loadErr == nil {
		rows = append(rows, doctorRemoteRows(view)...)
	}
	rows = append(rows, en.doctorCompletionsRow())

	failed := false
	for _, r := range rows {
		render.Fprintln(w, fmt.Sprintf("%s %-*s  %s", r.marker, doctorLabelWidth, r.label, r.text))
		if r.hint != nil && !r.hint.IsZero() {
			render.Fprintln(w, "  hint: "+render.Step(*r.hint, session))
		}
		if r.marker == doctorFail {
			failed = true
		}
	}
	if loadErr == nil {
		en.renderWarnings(en.loadWarningsOut, view.Warnings...)
	}
	if failed {
		return &codedError{err: errors.New("doctor found problems"), code: 1, silent: true}
	}
	return nil
}

// doctorVersionRow names the running version and how it was installed. The
// method comes from the executable's path only: asking a package manager would
// run it, and doctor stays offline.
func (en *cli) doctorVersionRow() doctorRow {
	text := version.String()
	if exe, err := en.execPath(); err == nil {
		text += " (" + en.updateSystem().MethodFromPath(exe).String() + " install)"
	}
	return doctorRow{marker: doctorOK, label: "version", text: text}
}

// doctorConfigRow reports the config the session reads — the global file, or
// the --file file — with its permissions, profile count and validity.
func (en *cli) doctorConfigRow(ws *workspace.Workspace, view config.StackView, loadErr error) doctorRow {
	path := ws.GlobalPath()
	if ws.File != "" {
		path = ws.File
	}
	shown := displayPath(path)
	if loadErr != nil {
		return doctorRow{
			marker: doctorFail,
			label:  "config",
			text:   shown + fileModePart(path) + " · " + oneLine(loadErr.Error()),
			hint:   hintOr(loadErr, &apperr.Command{Verb: "validate"}),
		}
	}
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return doctorRow{marker: doctorOK, label: "config", text: shown + " · not created yet"}
	}
	n, _ := fileCount(path, ws.File != "")
	prefix := shown + fileModePart(path) + " · " + profilesText(n)
	issues, err := doctorIssues(ws, view)
	if err != nil {
		return doctorRow{
			marker: doctorFail,
			label:  "config",
			text:   prefix + " · " + oneLine(err.Error()),
			hint:   hintOr(err, &apperr.Command{Verb: "validate"}),
		}
	}
	errs, warns := 0, 0
	for _, is := range issues {
		switch is.Severity {
		case config.SeverityError:
			errs++
		case config.SeverityWarning:
			warns++
		}
	}
	validate := &apperr.Hint{Run: &apperr.Command{Verb: "validate"}}
	switch {
	case errs > 0:
		return doctorRow{marker: doctorFail, label: "config", text: prefix + " · " + issueCounts(errs, warns), hint: validate}
	case warns > 0:
		return doctorRow{marker: doctorWarn, label: "config", text: prefix + " · " + issueCounts(errs, warns), hint: validate}
	}
	return doctorRow{marker: doctorOK, label: "config", text: prefix + " · valid"}
}

// hintOr is err's own next step, or fallback when it carries none.
func hintOr(err error, fallback *apperr.Command) *apperr.Hint {
	if h, ok := apperr.HintOf(err); ok && !h.IsZero() {
		return &h
	}
	return &apperr.Hint{Run: fallback}
}

// doctorIssues is the health of the merged config by the checks enver
// validate runs: the view's own, the global file against the local-only
// names it extends, and the files users other than the owner can read.
func doctorIssues(ws *workspace.Workspace, view config.StackView) ([]config.Issue, error) {
	issues := view.Validate()
	if ws.File != "" {
		cfg, err := config.LoadExplicitFile(ws.File)
		if err != nil {
			return nil, err
		}
		issues = append(issues, config.ValidateFileAccess(ws.File, "", cfg)...)
		return dedupIssues(issues), nil
	}
	globalIssues, err := config.ValidateGlobal(store.GlobalPath(ws.ConfigPath))
	if err != nil {
		return nil, err
	}
	accessIssues, err := fileAccessIssues(ws)
	if err != nil {
		return nil, err
	}
	issues = append(issues, globalIssues...)
	issues = append(issues, accessIssues...)
	return dedupIssues(issues), nil
}

// issueCounts counts the findings of the config health check.
func issueCounts(errs, warns int) string {
	var parts []string
	if errs > 0 {
		parts = append(parts, countNoun(errs, "error"))
	}
	if warns > 0 {
		parts = append(parts, countNoun(warns, "warning"))
	}
	return strings.Join(parts, ", ")
}

func countNoun(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// fileModePart is the permission fragment of a file row, empty on Windows
// where mode bits say nothing about access and for a file that is not there.
func fileModePart(path string) string {
	mode, _ := store.OthersCanRead(path)
	if mode == 0 {
		return ""
	}
	return fmt.Sprintf(" · mode %04o", uint32(mode))
}

// doctorLocalRow reports the local ./.enver.yaml: whether it is there,
// whether its bytes are trusted, how many profiles it holds, and the global
// profiles it overrides.
func (en *cli) doctorLocalRow(ws *workspace.Workspace) doctorRow {
	shown := localShown()
	if ws.NoLocal {
		return doctorRow{marker: doctorOK, label: "local", text: shown + " · skipped (--no-local)"}
	}
	path := ws.LocalPath()
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return doctorRow{marker: doctorOK, label: "local", text: shown + " · not present"}
	}
	state, ok := localTrustState(path)
	if !ok {
		return doctorRow{marker: doctorFail, label: "local", text: shown + " · cannot be read"}
	}
	if state != store.Trusted {
		return doctorRow{
			marker: doctorFail,
			label:  "local",
			text:   shown + fileModePart(path) + " · untrusted (" + trustWhy(state) + ") · not loaded",
			hint:   &apperr.Hint{Run: &apperr.Command{Verb: "allow"}},
		}
	}
	n, _ := fileCount(path, ws.File != "")
	text := shown + fileModePart(path) + " · " + profilesText(n) + " · trusted"
	if overrides := localOverrides(ws); len(overrides) > 0 {
		text += " · overrides global: " + strings.Join(overrides, ", ")
	}
	return doctorRow{marker: doctorOK, label: "local", text: text}
}

// localOverrides lists the profiles the local file declares that the global
// file declares too, sorted.
func localOverrides(ws *workspace.Workspace) []string {
	global, err := config.LoadFile(ws.GlobalPath())
	if err != nil {
		return nil
	}
	local, err := config.LoadFile(ws.LocalPath())
	if err != nil {
		return nil
	}
	var names []string
	for _, n := range local.ProfileNames() {
		if _, ok := global.Profiles[n]; ok {
			names = append(names, n)
		}
	}
	return names
}

// doctorKeyRow reports the key the session resolves.
func (en *cli) doctorKeyRow(ws *workspace.Workspace) doctorRow {
	k := en.readKey(ws)
	row := doctorRow{marker: doctorOK, label: "key", text: k.text}
	if k.bad {
		row.marker = doctorFail
	}
	if !k.hint.IsZero() {
		row.hint = &k.hint
	}
	return row
}

// doctorRemoteRows reports each record's pull state: content not current is
// a failure with the pull that refreshes it, a floating record and an update
// a refresh found are advisories.
func doctorRemoteRows(view config.StackView) []doctorRow {
	var rows []doctorRow
	for _, st := range app.RemoteStatuses(view) {
		row := doctorRow{marker: doctorOK, label: "remotes", text: remoteLine(st)}
		switch remoteStateOf(st) {
		case remoteNeverPulled, remoteNoPullState, remoteContentMissing, remoteStale:
			row.marker = doctorFail
		case remoteUpdate:
			row.marker = doctorWarn
		default:
			if !st.Pinned {
				row.marker = doctorWarn
			}
		}
		if h := remoteFix(st); !h.IsZero() {
			row.hint = &h
		}
		rows = append(rows, row)
	}
	return rows
}

// doctorCompletionsRow reports whether the completion script install would
// write for the user's shell is in place.
func (en *cli) doctorCompletionsRow() doctorRow {
	shell, err := detectShell()
	if err != nil {
		return doctorRow{marker: doctorWarn, label: "completions", text: oneLine(err.Error())}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return doctorRow{marker: doctorWarn, label: "completions", text: "cannot tell where the script goes: " + oneLine(err.Error())}
	}
	path, _, err := en.completionPath(shell, home)
	if err != nil {
		return doctorRow{marker: doctorFail, label: "completions", text: oneLine(err.Error())}
	}
	if completionInstalled(shell, path, en.powerShellProfile) {
		return doctorRow{marker: doctorOK, label: "completions", text: shell + " · " + displayPath(path)}
	}
	return doctorRow{
		marker: doctorWarn,
		label:  "completions",
		text:   "not installed for " + shell + " (" + displayPath(path) + ")",
		hint:   &apperr.Hint{Run: &apperr.Command{Verb: "completion install"}},
	}
}

// completionInstalled reports whether the script install would write is
// there, and for PowerShell whether the profile loads it.
func completionInstalled(shell, path string, powerShellProfile func() (string, error)) bool {
	if _, err := os.Stat(path); err != nil {
		return false
	}
	if shell != "powershell" {
		return true
	}
	profile, err := powerShellProfile()
	if err != nil {
		return true
	}
	data, err := os.ReadFile(profile)
	if err != nil {
		return false
	}
	return bytes.Contains(data, []byte(completionMarker)) || bytes.Contains(data, []byte(installMarker))
}
