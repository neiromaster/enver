package main

import (
	"fmt"
	"io"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/workspace"
	"github.com/spf13/cobra"
)

// runPullList is the read-only listing mode: it refuses every flag that changes
// something, then prints the records the merged view declares with the
// freshness of their stored content.
func (en *cli) runPullList(cmd *cobra.Command, args []string) error {
	ws := en.wsOf(cmd)
	switch {
	case en.pullAs != "":
		return apperr.New(apperr.Usage, "--list only reads the registry; --as names a record being registered")
	case en.pullNoPrefix:
		return apperr.New(apperr.Usage, "--list only reads the registry; --no-prefix sets how a registration stores its profiles")
	case en.pullRm:
		return apperr.New(apperr.Usage, "--list only reads the registry; --rm removes a record instead")
	case en.pullForce:
		return apperr.New(apperr.Usage, "--list only reads the registry; --force accepts a takeover instead")
	case en.pullAllowPrivate:
		return apperr.New(apperr.Usage, "--list only reads the registry; --allow-private allows a pull to connect to private addresses")
	case en.pullLocal || ws.Global:
		return apperr.New(apperr.Usage, "--list reads the merged view; -g/--local select the layer a registration writes")
	case len(args) > 0:
		return apperr.New(apperr.Usage, "--list takes no source or remote name")
	}
	view, err := app.LoadStack(ws.Opts)
	if err != nil {
		return err
	}
	return en.printRemoteStatuses(ws, cmd.OutOrStdout(), app.RemoteStatuses(view))
}

// printRemoteStatuses renders one line per record: the name as the key, its
// source plain so it copies cleanly, and the freshness of its stored content as
// a dim comment. A record declared by another record's stored content indents
// two spaces per level under its declarer, so the listing reads as the tree a
// pull stores. The color gate follows the writer, exactly as enver show does,
// so a redirect or NO_COLOR keeps the listing escape-free.
func (en *cli) printRemoteStatuses(ws *workspace.Workspace, w io.Writer, rows []app.RemoteStatus) error {
	var dim, bold lipgloss.Style
	if en.colorEnabled(w) {
		dim, bold = dimStyle, boldStyle
	}
	if len(rows) == 0 {
		_, err := fmt.Fprintln(w, dim.Render("# no remotes registered; register one with "+hint(ws, "pull", "<source>", "--as", "<name>")))
		return err
	}
	if _, err := fmt.Fprintln(w, dim.Render(fmt.Sprintf("# remotes: %d", len(rows)))); err != nil {
		return err
	}
	now := en.pullListNow()
	for _, row := range rows {
		indent := strings.Repeat("  ", max(row.Depth-1, 0))
		line := indent + bold.Render(row.Name) + "  " + row.Source + "  " + dim.Render("# "+freshnessNote(ws, row, now))
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	return nil
}

// freshnessNote is the dim comment after one record: its pin state and what the
// sidecar records about the last pull. An unpinned record leads with that,
// because the commit it was last pulled at is the only fixed point its content
// has.
func freshnessNote(ws *workspace.Workspace, row app.RemoteStatus, now time.Time) string {
	var parts []string
	if !row.Pinned {
		parts = append(parts, "unpinned")
	}
	switch {
	case row.Pulled:
		parts = append(parts, commitNote(row))
		parts = append(parts, pulledNote(row, now))
	case row.Stored:
		parts = append(parts, "no pull state; run "+hint(ws, "pull", row.Name))
	default:
		parts = append(parts, "never pulled")
	}
	if row.Stale {
		parts = append(parts, "stored content came from "+row.StaleFrom)
	}
	return strings.Join(parts, " · ")
}

// commitNote names the last pull's commit sha, labelled for a pinned record as
// the commit the content is and for an unpinned one as the commit it was last
// pulled at.
func commitNote(row app.RemoteStatus) string {
	switch {
	case row.Commit == "":
		return "commit not recorded"
	case row.Pinned:
		return "commit " + row.Commit
	default:
		return "last pulled commit " + row.Commit
	}
}

// pulledNote names when the last pull ran and how long ago that was.
func pulledNote(row app.RemoteStatus, now time.Time) string {
	if row.PulledAt.IsZero() {
		return "pull time not recorded"
	}
	return "pulled " + row.PulledAt.UTC().Format("2006-01-02 15:04 UTC") + " (" + pullAge(now.Sub(row.PulledAt)) + ")"
}

// pullAge renders a duration the way a freshness listing reads: coarse enough
// to scan, and never a precision the pull time does not have.
func pullAge(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}
