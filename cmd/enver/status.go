package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/keys"
	"github.com/neiromaster/enver/internal/render"
	"github.com/neiromaster/enver/internal/store"
	"github.com/neiromaster/enver/internal/version"
	"github.com/neiromaster/enver/internal/workspace"
	"github.com/spf13/cobra"
)

// statusLabelWidth is the width of the label column the status aligns on.
const statusLabelWidth = 9

// quietLoad is the options of a load that reports nothing on its own: the
// status and doctor say what the load found in their own rows, and neither
// asks about a local file it has not allowed.
func quietLoad(opts app.Options) app.Options {
	opts.TrustAsk = nil
	opts.Warn = nil
	opts.Notice = nil
	opts.NoticeWithHint = nil
	return opts
}

// runStatus prints the short status a bare enver shows on a terminal: the
// files it reads and the layers loaded, the default, the key, and the records
// whose content is not current. It reads local files and cached state only:
// no fetch and no prompt.
func (en *cli) runStatus(cmd *cobra.Command, w io.Writer) error {
	ws := en.wsOf(cmd)
	view, err := app.LoadStack(quietLoad(ws.Opts))
	if err != nil {
		return err
	}
	for _, warning := range view.Warnings {
		if warning.LegacyCache {
			en.renderWarnings(en.loadWarningsOut, warning)
		}
	}
	var dim, bold lipgloss.Style
	if en.colorEnabled(w) {
		dim, bold = dimStyle, boldStyle
	}
	session := sessionOf(ws)
	row := func(label, text string) {
		line := bold.Render(fmt.Sprintf("%-*s", statusLabelWidth, label)) + render.Text(text)
		_, _ = fmt.Fprintln(w, line)
	}
	hintLine := func(h apperr.Hint) {
		render.Fprintln(w, "  hint: "+render.Step(h, session))
	}

	render.Fprintln(w, "enver "+version.String())
	render.Fprintln(w, "")
	cfgPath := ws.GlobalPath()
	if ws.File != "" {
		cfgPath = ws.File
	}
	n, exists := fileCount(cfgPath, ws.File != "")
	if exists {
		row("config", displayPath(cfgPath)+" · "+profilesText(n))
	} else {
		row("config", displayPath(cfgPath)+" · not created yet")
	}
	if ws.File == "" && !ws.NoLocal {
		if state, ok := localTrustState(ws.LocalPath()); ok {
			if state == store.Trusted {
				n, _ := fileCount(ws.LocalPath(), false)
				row("local", localShown()+" · "+profilesText(n))
			} else {
				row("local", localShown()+" · not loaded: untrusted ("+trustWhy(state)+")")
				hintLine(apperr.Hint{Run: &apperr.Command{Verb: "allow"}})
			}
		}
	}
	for _, st := range app.RemoteStatuses(view) {
		row("remote", remoteLine(st))
		if remoteStateOf(st) != remoteCurrent {
			hintLine(remoteFix(st))
		}
	}
	def := view.Default()
	if def == "" {
		def = "none"
	}
	row("default", def)
	key := en.readKey(ws)
	row("key", key.text)
	if !key.hint.IsZero() {
		hintLine(key.hint)
	}
	render.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, dim.Render("enver --help for every command"))
	return nil
}

// localShown is the local file as every message spells it.
func localShown() string { return "./" + store.LocalFilename }

// trustWhy names why the trust record refuses the local file's bytes.
func trustWhy(state store.TrustState) string {
	if state == store.TrustChanged {
		return "changed since last allow"
	}
	return "never allowed"
}

// localTrustState reports the trust record's verdict on the local file, and
// false when there is no file to read.
func localTrustState(path string) (store.TrustState, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return store.TrustUnknown, false
	}
	state, err := store.DefaultTrust().Check(path, data)
	if err != nil {
		return store.TrustUnknown, true
	}
	return state, true
}

// fileCount is the profiles one config file declares itself, and whether the
// file exists at all.
func fileCount(path string, explicit bool) (int, bool) {
	if _, err := os.Stat(path); err != nil {
		return 0, false
	}
	cfg, err := config.LoadTarget(path, explicit)
	if err != nil {
		return 0, true
	}
	return len(cfg.Profiles), true
}

// profilesText counts profiles for a report line.
func profilesText(n int) string {
	switch n {
	case 0:
		return "no profiles"
	case 1:
		return "1 profile"
	}
	return fmt.Sprintf("%d profiles", n)
}

// remoteState is the pull state of one record as both reports word it.
type remoteState int

const (
	remoteCurrent remoteState = iota
	remoteNeverPulled
	remoteNoPullState
	remoteContentMissing
	remoteStale
	remoteUnknownRef
	remoteUpdate
)

// remoteStateOf grades what the stored state of a record says: content that
// is missing or came from another source comes first, then an update a
// refresh found.
func remoteStateOf(row app.RemoteStatus) remoteState {
	switch {
	case !row.Stored && !row.Pulled:
		return remoteNeverPulled
	case row.Stored && !row.Pulled:
		return remoteNoPullState
	case row.Pulled && !row.Stored:
		return remoteContentMissing
	case row.Stale:
		return remoteStale
	case !row.Pinned && !row.Floating():
		return remoteUnknownRef
	case row.Update != "":
		return remoteUpdate
	}
	return remoteCurrent
}

func (s remoteState) text(row app.RemoteStatus) string {
	switch s {
	case remoteNeverPulled:
		return "never pulled"
	case remoteNoPullState:
		return "no pull state"
	case remoteContentMissing:
		return "content missing"
	case remoteStale:
		return "stale (stored content came from " + row.StaleFrom + ")"
	case remoteUnknownRef:
		return "unknown ref type"
	case remoteUpdate:
		return "update available (" + row.Update + ")"
	}
	return "current"
}

// remoteLine is the row both reports print for one record: its name, the
// source it resolves to, unpinned when it floats, and its pull state.
func remoteLine(row app.RemoteStatus) string {
	parts := []string{row.Name, row.Source}
	if row.Floating() {
		parts = append(parts, "unpinned")
	}
	return joinParts(append(parts, remoteStateOf(row).text(row)))
}

// remoteFix is the next step for a record's state: the pull that refreshes
// content that is not current, else the pin that fixes a floating record.
func remoteFix(row app.RemoteStatus) apperr.Hint {
	state := remoteStateOf(row)
	if state == remoteUnknownRef {
		root, _, _ := strings.Cut(row.Name, "/")
		return apperr.Hint{Run: &apperr.Command{Verb: "remote update", Args: []string{root}}}
	}
	if state != remoteCurrent {
		return apperr.Hint{Run: &apperr.Command{Verb: "pull", Args: []string{row.Name}}}
	}
	if row.Floating() {
		return apperr.Hint{Run: &apperr.Command{Verb: "remote pin", Args: []string{row.Name}}}
	}
	return apperr.Hint{}
}

// joinParts joins the parts of a report line with the middle dot the
// freshness listing uses.
func joinParts(parts []string) string {
	out := parts[0]
	for _, p := range parts[1:] {
		out += " · " + p
	}
	return out
}

// keyReading is what both reports say about the key: where it comes from and
// whether it can encrypt, or that none is there while the config holds
// encrypted values.
type keyReading struct {
	text string
	bad  bool
	hint apperr.Hint
}

// readKey names the key a read resolves without a terminal, and whether it
// is missing while there is ciphertext to open.
func (en *cli) readKey(ws *workspace.Workspace) keyReading {
	k, err := app.KeyStatus(ws.Opts)
	if err != nil {
		h, _ := apperr.HintOf(err)
		return keyReading{text: oneLine(err.Error()), bad: true, hint: h}
	}
	if k.Source == keys.None {
		if en.hasCiphertext(ws) {
			return keyReading{
				text: "none — the config holds encrypted values",
				bad:  true,
				hint: apperr.Hint{Run: &apperr.Command{Verb: "keygen"}},
			}
		}
		return keyReading{text: "none — no encrypted values"}
	}
	ability := "decrypt only"
	if k.CanSeal() {
		ability = "can encrypt"
	}
	return keyReading{text: k.Source.String() + ", " + ability}
}

// hasCiphertext reports whether the configs this session reads hold any
// encrypted value.
func (en *cli) hasCiphertext(ws *workspace.Workspace) bool {
	scan, err := ws.CryptScan()
	return err == nil && scan.Sample.Name != ""
}
