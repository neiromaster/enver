package main

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/app/profiles"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/tui"
	"github.com/neiromaster/enver/internal/ui"
	"github.com/neiromaster/enver/internal/workspace"
	"github.com/spf13/cobra"
)

var profileNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*(/[A-Za-z0-9][A-Za-z0-9_-]*)?$`)

func validateProfileName(name string) error {
	if !profileNameRe.MatchString(name) {
		return fmt.Errorf("invalid profile name %q", name)
	}
	return nil
}

// promptProfileName reads a profile name interactively under the given title,
// re-prompting on invalid input. It returns the trimmed name and ok=true, or
// ok=false when the input prompt fails (for example EOF), in which case the
// caller aborts silently.
func promptProfileName(title string, input func(string) (string, error)) (string, bool) {
	for {
		n, err := input(title)
		if err != nil {
			return "", false
		}
		n = strings.TrimSpace(n)
		if err := validateProfileName(n); err != nil {
			fmt.Println(`  invalid: use letters, digits, '-' or '_', with at most one '/' splitting remote-name/profile; each segment must start with a letter or digit`)
			continue
		}
		return n, true
	}
}

// addPlacement decides what adding name into the target file means for the layers
// around it. A name the target already declares is the profile's own copy. A name
// it does not declare is either a new profile, or a patch: remote content
// providing the profile is the bootstrap case — the copy overrides that content
// per key while the remote's own copy stays where a re-pull expects it — and the
// patchRemote answer is the record it patches. A name the other user layer
// declares is neither: writing it here would shadow the user's own profile
// rather than patch anything, so the scope hint sends the user to the layer that
// owns it. A global patch additionally needs the global file to declare the
// record the view resolves the name through, since that is the file every
// other directory reads the copy against.
func addPlacement(ws *workspace.Workspace, view config.StackView, target config.Config, path, name string) (patchRemote string, err error) {
	if _, ok := target.Profiles[name]; ok {
		return "", nil
	}
	layer := view.Layer(name)
	if layer == "" {
		return "", nil
	}
	if remote, isRemote := config.RemoteName(layer); isRemote {
		if ws.Global && !view.RecordVisible(target, name) {
			return "", patchRecordRefusal(name, remote)
		}
		return remote, nil
	}
	return "", notFoundInTarget(ws, name, path, "add")
}

// addReportRemote names the remote the closing summary reports. A placement's
// answer wins outright — the collector has already based the session's backdrop
// on it — so it passes through untouched. Otherwise only an existing copy asks
// the view under it: holding the target's own copy out shows the remote content
// the copy overrides. A name the target does not declare reports nothing.
func addReportRemote(ws *workspace.Workspace, st stage, targetCfg config.Config, name, placementRemote string) (string, error) {
	if placementRemote != "" {
		return placementRemote, nil
	}
	if _, ok := targetCfg.Profiles[name]; !ok {
		return "", nil
	}
	return patchRemoteFor(ws, st.under(name), targetCfg, name, false)
}

// patchRecordRefusal reports a global patch bootstrap the global file cannot see:
// the name resolves through a record only another layer declares, so the copy
// would mean something different wherever the global file is the whole story.
// The global file can declare top-level records only, so the remedy names the
// record a nested one hangs off rather than the full record path.
func patchRecordRefusal(name, remote string) error {
	return fmt.Errorf("profile %q comes from remote %q not declared by the global config; a global patch would resolve differently outside this directory — re-run without -g", name, topRecord(remote))
}

// addSummary renders add's closing report before the encrypt offer: where the
// profile landed, the remote whose content it patches, and whether it became
// the default. The line on how to run it closes the report after the offer.
func addSummary(name, cfgPath, patchRemote string, setDefault bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\n✓ wrote profile %q to %s\n", name, displayPath(cfgPath))
	if patchRemote != "" {
		fmt.Fprintf(&b, "→ patches remote %q: its content stays the base, these keys override it\n", patchRemote)
	}
	if setDefault {
		b.WriteString("✓ set as default\n")
	}
	return b.String()
}

func (en *cli) newAddCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "add [name]",
		Short:             "Interactively add a profile",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: en.completeProfileInTargetOrRemote,
		RunE:              en.doAdd,
	}
}

func (en *cli) doAdd(cmd *cobra.Command, args []string) error {
	ws := en.wsOf(cmd)
	if err := en.interactiveOnly("add"); err != nil {
		return err
	}
	name := ""
	if len(args) > 0 {
		name = args[0]
	}
	if name == "" {
		n, ok := promptProfileName("Profile name", ui.Input)
		if !ok {
			return nil
		}
		name = n
	} else if err := validateProfileName(name); err != nil {
		return err
	}
	ws, cfgPath, targetCfg, err := en.loadTargetFor(ws, name)
	if err != nil {
		return err
	}
	// Resolution spans every layer, so the full view answers the extends
	// judgments and the marks alike; the picker narrows to the global file under
	// --global, where a local parent is not the user's to compose with.
	view, err := app.LoadStack(ws.Opts)
	if err != nil {
		return err
	}
	st := stageFor(ws, view)
	pick, err := pickerFor(ws, view)
	if err != nil {
		return err
	}
	patchRemote, err := addPlacement(ws, view, targetCfg, cfgPath, name)
	if err != nil {
		return err
	}
	reportRemote, err := addReportRemote(ws, st, targetCfg, name, patchRemote)
	if err != nil {
		return err
	}
	opened, err := profiles.Open(ws, name, profiles.Options{})
	if err != nil {
		return err
	}
	before := markedPlaintextBefore(opened.Path, name, ws.File != "")
	res, err := tui.Add(tui.AddSession{
		WS:          ws,
		View:        view,
		Opened:      opened,
		Extends:     profileOptions(pick, name),
		Pick:        len(pick.names) > 0,
		Remote:      patchRemote,
		DefaultName: targetCfg.Default,
	})
	if err != nil {
		return err
	}
	if res.Outcome == tui.Unchanged {
		fmt.Printf("\nno changes to profile %q\n", name)
	}
	if res.Outcome != tui.Saved {
		return nil
	}
	fmt.Print(addSummary(name, cfgPath, reportRemote, res.SetDefault))
	if err := en.offerEncryptSaved(cmd, ws, opened.Path, name, before); err != nil {
		return fmt.Errorf("profile %q saved, but encrypting its secret candidates failed: %w", name, err)
	}
	fmt.Printf("\nUse it: %s -- <command>\n", hint(ws, "x", name))
	return nil
}
