package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"unicode"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/app/profiles"
	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/render"
	"github.com/neiromaster/enver/internal/tui"
	"github.com/spf13/cobra"
)

// editRefused is what the editor says when something the user asked for
// could not be done — a save it refused, a choice it rejected: the reason on
// one line, set off the screen the editor has just left by an empty line
// before it and one after. No name of the program stands in front of it and
// there is no next step: the user is still in the editor, a key away from
// the menu, and the reason is all there is to say. The editor stays open.
func (en *cli) editRefused(err error) {
	render.Fprintln(en.errorOut, "")
	render.Fprintln(en.errorOut, err.Error())
	render.Fprintln(en.errorOut, "")
}

func (en *cli) newEditCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "edit [profile]",
		Short:             "Interactively edit a profile",
		Args:              cobra.MaximumNArgs(1),
		SilenceUsage:      true,
		SilenceErrors:     true,
		ValidArgsFunction: en.completeProfileInTargetOrRemote,
		RunE:              en.doEdit,
	}
}

func (en *cli) doEdit(cmd *cobra.Command, args []string) error {
	if en.editEditor {
		return en.doEditEditor(cmd, args)
	}
	ws := en.wsOf(cmd)
	if err := en.interactiveOnly("edit"); err != nil {
		return err
	}
	view, err := app.LoadStack(ws.Opts)
	if err != nil {
		return err
	}
	name := ""
	if len(args) > 0 {
		name = args[0]
	}
	if name == "" {
		offered, err := userProfiles(ws)
		if err != nil {
			return err
		}
		picked, err := pickProfile(offered, "Profile to edit", "")
		if err != nil || picked == "" {
			return nil
		}
		name = picked
	}
	ws, _, targetCfg, err := en.loadTargetFor(ws, name)
	if err != nil {
		return err
	}
	st := stageFor(ws, view)
	pick, err := pickerFor(ws, view)
	if err != nil {
		return err
	}
	opened, err := profiles.Open(ws, name, profiles.Options{})
	if err != nil {
		return err
	}
	// A name only remote content provides is not a miss: the remote's content is
	// the base of the patch the session writes, so the menu opens on it exactly
	// as add's collector does. Every other miss — a name the other user layer
	// owns, or one nothing declares — stays notFoundInTarget's answer. Once the
	// copy exists the view under it shows the remote, and the session opens
	// on that base again without the bootstrap's refusal — patchRemoteFor owns
	// that refusal, so the block checks RemoteName only to tell a plain miss
	// from a patch.
	bootstrap := opened.Created
	base := underViewFor(st, name, bootstrap)
	patchRemote, err := patchRemoteFor(ws, base, targetCfg, name, bootstrap)
	if err != nil {
		return err
	}
	if bootstrap && patchRemote == "" {
		return notFoundInTarget(ws, name, opened.Path, "edit")
	}
	before := markedPlaintextBefore(opened.Path, name, ws.File != "")
	res, err := tui.Edit(tui.Session{
		WS:      ws,
		View:    view,
		Opened:  opened,
		Extends: profileOptions(pick, name),
		Remote:  patchRemote,
		Refuse:  en.editRefused,
		// Deleting a profile is the editor's question of the stack, not the
		// command's: a local child can depend on a global parent, which the
		// document of the file being written cannot see.
		Removable: func() error { return guardRemovable(view, name, "remove") },
	})
	if err != nil {
		return err
	}
	if res.Removed {
		fmt.Printf("\n✓ removed profile %q from %s\n", name, displayPath(opened.Path))
		return nil
	}
	fmt.Printf("\n✓ updated profile %q in %s\n", name, displayPath(opened.Path))
	if patchRemote != "" {
		fmt.Printf("→ patches remote %q: its content stays the base, these keys override it\n", patchRemote)
	}
	if res.EncryptNow {
		if err := tui.EncryptMarked(ws, opened.Path, name); err != nil {
			return fmt.Errorf("profile %q saved, but encrypting its secret candidates failed: %w", name, err)
		}
		return nil
	}
	if err := en.offerEncryptSaved(cmd, ws, opened.Path, name, before); err != nil {
		return fmt.Errorf("profile %q saved, but encrypting its secret candidates failed: %w", name, err)
	}
	return nil
}

func (en *cli) initEdit() {
	en.editCmd.Flags().BoolVar(&en.editEditor, "editor", false, "open the profile's file in $EDITOR instead of the interactive menu")
}

// editorHint is the next step of every refusal about EDITOR.
var editorHint = apperr.Hint{Text: "set EDITOR to the editor to open the file with, e.g. export EDITOR=vi"}

// editorCommand reads EDITOR as the program to open the file with and its
// arguments, split by splitEditor.
func editorCommand() (string, []string, error) {
	raw := strings.TrimSpace(os.Getenv("EDITOR"))
	if raw == "" {
		return "", nil, apperr.New(apperr.Usage, "EDITOR is not set").WithHint(editorHint)
	}
	words, err := splitEditor(raw)
	if err != nil {
		return "", nil, apperr.New(apperr.Usage, fmt.Sprintf("cannot read EDITOR: %v", err)).WithHint(editorHint)
	}
	if len(words) == 0 || words[0] == "" {
		return "", nil, apperr.New(apperr.Usage, "EDITOR names no program").WithHint(editorHint)
	}
	return words[0], words[1:], nil
}

// splitEditor splits the value of EDITOR into words: white space separates
// them, single and double quotes hold a word together and are dropped, and a
// backslash is an ordinary character, so a Windows path can be written
// between quotes as it is. An unterminated quote is an error.
func splitEditor(s string) ([]string, error) {
	var words []string
	var word strings.Builder
	inWord := false
	var quote rune
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				word.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote, inWord = r, true
		case unicode.IsSpace(r):
			if inWord {
				words = append(words, word.String())
				word.Reset()
				inWord = false
			}
		default:
			word.WriteRune(r)
			inWord = true
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("unterminated %c quote", quote)
	}
	if inWord {
		words = append(words, word.String())
	}
	return words, nil
}

// doEditEditor is edit --editor: the file a write to the named profile goes
// to — the user config when no profile is named — opens in $EDITOR, like
// crontab -e. The saved document must pass the check a load gives the file,
// and still define a profile named on the command line, before it replaces
// the file. A refused document is shown with the offer to edit again or to
// cancel on a terminal; without one there is nobody to ask, so the run ends
// with the file as it was.
func (en *cli) doEditEditor(cmd *cobra.Command, args []string) error {
	name := firstArg(args)
	program, flags, err := editorCommand()
	if err != nil {
		return err
	}
	ws, err := en.target(en.wsOf(cmd), name)
	if err != nil {
		return err
	}
	path := ws.WriteTarget()
	if err := config.CheckWritable(path); err != nil {
		return err
	}
	orig, err := readTargetFile(path)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp("", "enver-edit-*.yaml")
	if err != nil {
		return apperr.Wrap(err, apperr.General, fmt.Sprintf("create a temporary copy of %s: %v", displayPath(path), err))
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(orig); err != nil {
		_ = tmp.Close()
		return apperr.Wrap(err, apperr.General, fmt.Sprintf("write the temporary copy of %s: %v", displayPath(path), err))
	}
	if err := tmp.Close(); err != nil {
		return apperr.Wrap(err, apperr.General, fmt.Sprintf("write the temporary copy of %s: %v", displayPath(path), err))
	}
	out := cmd.OutOrStdout()
	in := bufio.NewReader(en.editIn)
	for {
		if err := en.runEditor(program, append(slices.Clone(flags), tmp.Name())); err != nil {
			return editorFailed(program, err)
		}
		edited, err := os.ReadFile(tmp.Name())
		if err != nil {
			return apperr.Wrap(err, apperr.General, fmt.Sprintf("read the edited copy of %s: %v", displayPath(path), err))
		}
		if bytes.Equal(edited, orig) {
			_, _ = fmt.Fprintf(out, "no changes were made to %s\n", displayPath(path))
			return nil
		}
		refusal := checkEdited(path, name, edited, ws.File != "")
		if refusal == nil {
			if err := config.WriteDocument(path, edited); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(out, "✓ saved %s\n", displayPath(path))
			return nil
		}
		en.fail(refusal, cmd)
		if !en.askable() {
			return unchanged(refusal, path)
		}
		again, err := askEditAgain(in, en.errorOut)
		if err != nil {
			return err
		}
		if !again {
			return unchanged(refusal, path)
		}
	}
}

// checkEdited is the check an edited document passes before it may replace
// the file: the decode a load gives a user file and, when the command named
// a profile, that the profile is still defined. Removing a profile by hand
// is an editing error: enver remove and enver rename say what they do.
func checkEdited(path, name string, data []byte, explicit bool) error {
	decode := model.Decode
	if explicit {
		decode = model.DecodeFile
	}
	doc, err := decode(data, path)
	if err != nil {
		return err
	}
	if name == "" {
		return nil
	}
	if _, ok := doc.Profiles[model.ProfileName(name)]; !ok {
		return apperr.New(apperr.Config, fmt.Sprintf("profile %q is missing from the edited file", name)).
			WithHint(apperr.Hint{Text: "to delete or rename a profile, run enver remove or enver rename"})
	}
	return nil
}

// unchanged is the outcome of a refused edit nobody fixed: the file keeps
// its bytes and the run leaves with the class of the refusal.
func unchanged(refusal error, path string) error {
	return apperr.New(apperr.CodeOf(refusal), fmt.Sprintf("%s is unchanged; nothing was saved", displayPath(path)))
}

// askEditAgain asks, after a refused edit on a terminal, whether to reopen
// the editor on the edited copy. y edits again; anything else, or the end of
// input, cancels. One reader serves the whole session, so answers written
// ahead of their question are not lost between rounds.
func askEditAgain(in *bufio.Reader, out io.Writer) (bool, error) {
	_, _ = fmt.Fprint(out, "Edit again? [y/N] ")
	line, err := in.ReadString('\n')
	if err != nil && line == "" {
		if errors.Is(err, io.EOF) {
			_, _ = fmt.Fprintln(out)
			return false, nil
		}
		return false, err
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true, nil
	}
	return false, nil
}

// readTargetFile reads the bytes the editor starts from: a file that does
// not exist yet starts empty, as a load reads it.
func readTargetFile(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		return data, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return nil, apperr.Wrap(err, apperr.Config, fmt.Sprintf("read %s", path))
}

// editorFailed tells an editor that could not start — a mistake in the
// EDITOR setting — from one that ran and failed.
func editorFailed(program string, err error) error {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return apperr.New(apperr.General, fmt.Sprintf("editor %q failed (%v); nothing was saved", program, exit))
	}
	return apperr.New(apperr.Usage, fmt.Sprintf("cannot start editor %q: %v", program, err)).WithHint(editorHint)
}

// defaultRunEditor is the external editor of edit --editor, connected to the
// user's terminal. Tests replace it so no editor starts.
func (en *cli) defaultRunEditor() func(name string, args []string) error {
	return func(name string, args []string) error {
		c := exec.Command(name, args...)
		c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
		return c.Run()
	}
}
