package app

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"time"

	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/store"
)

// AllowSummary is what `enver allow` reports about the file it trusted, so
// the user sees what they just signed off: the profiles it defines, the
// default it sets, the profiles of the global config or a remote it patches
// (with the keys it overrides there), and the keys that can change what runs.
type AllowSummary struct {
	Path      string
	Profiles  []string
	Default   string
	Patches   map[string][]string
	Dangerous []string
	// Invalid is why the file does not parse, when it does not: it is
	// trusted all the same, so the load reports the error instead of
	// skipping the file in silence.
	Invalid error
}

// trustPath is the file a trust command acts on: path, or the working
// directory's ./.enver.yaml.
func trustPath(path string) string {
	if path == "" {
		return store.LocalPath()
	}
	return path
}

// Allow records the current bytes of the file at path (the local file when
// empty) as trusted. A file that does not parse is trusted too, with the
// error in the summary: trust is about bytes, and the load then says what is
// wrong instead of skipping the file.
func Allow(opts Options, path string) (AllowSummary, error) {
	path = trustPath(path)
	data, err := os.ReadFile(path)
	if err != nil {
		return AllowSummary{}, err
	}
	key, err := store.TrustKey(path)
	if err != nil {
		return AllowSummary{}, err
	}
	sum := AllowSummary{Path: key, Patches: map[string][]string{}}
	doc, err := model.Decode(data, path)
	if err != nil {
		sum.Invalid = err
		return sum, store.DefaultTrust().Allow(path, data)
	}
	sum.Default = string(doc.Default)
	// What the file would patch is judged against everything but itself.
	others := opts
	others.NoLocal, others.FilePath, others.Warn, others.TrustAsk = true, "", nil, nil
	base, err := LoadStack(others)
	if err != nil {
		return AllowSummary{}, err
	}
	defined := map[string]bool{}
	for _, n := range base.ProfileNames() {
		defined[n] = true
	}
	for _, name := range slices.Sorted(maps.Keys(doc.Profiles)) {
		n := string(name)
		sum.Profiles = append(sum.Profiles, n)
		keys := doc.Profiles[name].Env.Keys()
		slices.Sort(keys)
		if defined[n] && len(keys) > 0 {
			sum.Patches[n] = keys
		}
		for _, k := range keys {
			if config.DangerousKey(k) {
				sum.Dangerous = append(sum.Dangerous, n+"/"+k)
			}
		}
	}
	return sum, store.DefaultTrust().Allow(path, data)
}

// Deny removes the trust entry of the file at path (the local file when
// empty), returning the key it was recorded under and whether it had one.
func Deny(path string) (string, bool, error) {
	path = trustPath(path)
	key, err := store.TrustKey(path)
	if err != nil {
		return "", false, err
	}
	removed, err := store.DefaultTrust().Deny(path)
	return key, removed, err
}

// TrustedFile is one entry of the trust record as `enver trust list` shows
// it: where, when it was allowed, and whether the file still holds the
// allowed bytes ("trusted"), changed since ("changed"), or is gone
// ("missing").
type TrustedFile struct {
	Path  string
	At    time.Time
	State string
}

// TrustList returns the trust record, sorted by path.
func TrustList() ([]TrustedFile, error) {
	t := store.DefaultTrust()
	entries, err := t.Entries()
	if err != nil {
		return nil, err
	}
	var out []TrustedFile
	for _, p := range slices.Sorted(maps.Keys(entries)) {
		f := TrustedFile{Path: p, At: entries[p].At, State: "missing"}
		data, err := os.ReadFile(p)
		switch {
		case err == nil:
			st, err := t.Check(p, data)
			if err != nil {
				return nil, err
			}
			f.State = st.String()
		case !errors.Is(err, os.ErrNotExist):
			return nil, fmt.Errorf("read %s: %w", p, err)
		}
		out = append(out, f)
	}
	return out, nil
}

// TrustPrune removes the entries of files that no longer exist.
func TrustPrune() ([]string, error) {
	return store.DefaultTrust().Prune()
}
