package app

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/remote/source"
	"github.com/neiromaster/enver/internal/store"
)

// Seal writes the --file view to out as one self-contained config that loads
// without the remote store: every profile with its extends folded in, under a
// provenance header naming the file it froze and, per record, the source and
// commit its content came from. Nothing is decrypted or expanded — the document
// carries the view at rest, so ciphertext stays ciphertext. Every refusal
// precedes the write, so a refused run leaves out untouched: out cannot be the
// --file itself, since the sealed copy drops the remotes the view re-pulls
// through; an unpulled record would freeze a view missing its profiles; and an
// existing out may hold hand edits, which only --force discards. Returns the
// summary line the command prints.
func Seal(opts Options, out string, force bool) (string, error) {
	if opts.FilePath == "" {
		return "", apperr.New(apperr.Usage, "seal works on one config file; pass --file <path>")
	}
	if out == "" {
		return "", apperr.New(apperr.Usage, "--out is required: name the file to write")
	}
	view, err := LoadStack(opts)
	if err != nil {
		return "", err
	}
	unpulled := view.UnpulledRecords()
	out, err = store.ResolveLink(out, func(path string) error {
		return checkSealOutput(view, unpulled, opts.FilePath, path)
	})
	if err != nil {
		return "", err
	}
	if len(unpulled) > 0 {
		quoted := make([]string, len(unpulled))
		for i, name := range unpulled {
			quoted[i] = fmt.Sprintf("%q", name)
		}
		// The step is the pull of the file being sealed; the shell spells it with
		// the --file of the session, so the pull reaches this file's own store.
		return "", apperr.WithHint(fmt.Errorf("cannot seal %s: no pulled content for %s", opts.FilePath, strings.Join(quoted, ", ")),
			apperr.Hint{Run: &apperr.Command{Verb: "pull"}})
	}
	if info, err := os.Stat(out); err == nil {
		if info.IsDir() {
			return "", fmt.Errorf("%s is a directory; --out must name a file", out)
		}
		if !force {
			return "", apperr.WithHint(fmt.Errorf("%s exists", out),
				apperr.Hint{Text: "pass --force to overwrite it, which discards hand edits"})
		}
	}
	data, err := config.Seal(view, sealHeader(view, opts.FilePath))
	if err != nil {
		return "", fmt.Errorf("cannot seal %s: %w", opts.FilePath, err)
	}
	if err := store.Write(out, data, store.Config); err != nil {
		return "", err
	}
	return fmt.Sprintf("✓ sealed %d profiles from %s to %s\n", len(view.ProfileNames()), opts.FilePath, out), nil
}

func checkSealOutput(view config.StackView, unpulled []string, source, out string) error {
	absOut, err := filepath.Abs(out)
	if err != nil {
		return err
	}
	absFile, err := filepath.Abs(source)
	if err != nil {
		return err
	}
	if absOut == absFile || sameFile(out, source) {
		return fmt.Errorf("--out must differ from --file: the sealed file drops the remotes and cannot replace %s", source)
	}
	records := slices.Clone(unpulled)
	for _, layer := range view.Stack {
		if layer.Record != "" {
			records = append(records, layer.Record)
		}
	}
	for _, record := range records {
		for _, input := range []string{view.Store.ContentPath(record), view.Store.StatePath(record), view.Store.StatePath(record) + ".pending"} {
			abs, err := filepath.Abs(input)
			if err != nil {
				return err
			}
			sameEntry := strings.EqualFold(filepath.Base(absOut), filepath.Base(abs)) && sameFile(filepath.Dir(absOut), filepath.Dir(abs))
			if abs == absOut || sameFile(out, input) || sameEntry {
				return fmt.Errorf("--out must differ from the input cache")
			}
		}
	}
	return nil
}

// sameFile reports whether out and file are one file under two names — a case
// variant on a case-insensitive filesystem, a symlink, a hard link — none of
// which filepath.Abs can see. A path that does not stat is never the same file.
func sameFile(out, file string) bool {
	outInfo, err := os.Stat(out)
	if err != nil {
		return false
	}
	fileInfo, err := os.Stat(file)
	if err != nil {
		return false
	}
	return os.SameFile(outInfo, fileInfo)
}

// sealHeader is the provenance block a sealed file opens with: the file it was
// sealed from, then each record's source in name order, with the commit its
// content was fetched at when the sidecar pinned one.
func sealHeader(view config.StackView, file string) []string {
	header := []string{"sealed from " + filepath.Base(file)}
	records := view.Records()
	states := view.RemoteStates()
	for _, name := range slices.Sorted(maps.Keys(states)) {
		st := states[name]
		label, safe := config.RemoteSourceLabel(st.URL, st.Ref)
		if !safe {
			header = append(header, name+": "+label)
			continue
		}
		if rec, ok := records[name]; ok && !source.IsFile(rec.URL) {
			if url, ref, err := source.ResolveRecord(rec.URL, rec.Ref); err == nil && st.MatchesSource(rec.URL, url, ref) {
				label = sourceLabel(rec, ref)
			}
		}
		line := name + ": " + label
		if st.Commit != "" {
			line += " (commit " + st.Commit + ")"
		}
		header = append(header, line)
	}
	return header
}
