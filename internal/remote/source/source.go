// Package source resolves the source a remotes: record names into the URL and
// ref to fetch. It carries no config types — a record arrives as its URL and
// ref — so the config package can resolve a record without importing the
// network side of the remote package.
package source

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	GitHubAPI         = "https://api.github.com"
	githubRawURL      = "https://raw.githubusercontent.com"
	githubDefaultPath = "enver.yaml"
	githubDefaultRef  = "HEAD"
)

const (
	gistRawURL      = "https://gist.githubusercontent.com"
	gistDefaultFile = "enver.yaml"
)

var (
	// schemeRe matches an RFC 3986 scheme prefix, so a scheme the registry
	// does not know is told apart from a source that has none at all.
	schemeRe = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9+.-]*):`)
	// tokenRe matches one token that lands in the resolved URL's path without
	// escaping: a github owner, repo or path segment, and a ref, which is a
	// path segment of the raw URL a pinned github source resolves to.
	tokenRe = regexp.MustCompile(`^[A-Za-z0-9_.+~-]+$`)
	// gistRevisionRe is the only ref a gist can carry: a gist has no branches
	// or tags, and the raw endpoint resolves neither an abbreviated sha nor
	// HEAD.
	gistRevisionRe = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// ParseSource resolves a source into the URL to fetch and the ref it pins.
//
// A github: source takes owner/repo, an optional path (default enver.yaml at
// the repo root) and an optional @ref (default HEAD), and resolves to the
// raw.githubusercontent.com file URL. The returned ref is already in its path: append it
// nowhere.
//
// A gist: source takes owner/id, an optional file (default enver.yaml) and an
// optional @revision, and resolves to the gist.githubusercontent.com raw file
// URL, with the revision a segment of it as with a github ref. A gist has no
// branches or tags, and its raw endpoint resolves neither an abbreviated sha
// nor HEAD, so the only ref it can carry is the full 40-character lowercase
// revision sha; unpinned it serves whatever the gist holds now.
//
// An https source is fetched exactly as written with a trailing @ref split off.
// There the ref is a label: accepted and stored, compared by the divergence
// check, reported by pull, never applied to the URL — what such a source serves
// is whatever the address serves. Plain http is refused: a source may not
// arrive over a connection anyone can rewrite.
//
// A file: source names a local file: an absolute path read from disk, with no
// network and no ref. The record stores the path cleaned and with forward
// slashes; a relative spelling is kept by SplitRef for a caller that resolves
// it against its working directory before storing, and resolves nowhere.
func ParseSource(raw string) (string, string, error) {
	src, err := parseSource(raw)
	if err != nil {
		return "", "", err
	}
	return src.resolve("")
}

// ResolveRecord resolves a record's url and ref into the URL to fetch and the
// ref it pins. The record's ref wins over one spelled inline in its URL: pull
// splits an inline ref into the record when the remote is registered, but a
// hand-written config can still spell both. As in ParseSource, a github ref
// lands inside the returned URL while a plain https ref stays a label.
func ResolveRecord(raw, ref string) (string, string, error) {
	src, err := parseSource(raw)
	if err != nil {
		return "", "", err
	}
	return src.resolve(ref)
}

// Unpinned recognizes an absent ref or HEAD. A named GitHub ref additionally
// needs its resolved kind to distinguish a branch from a tag.
func Unpinned(ref string) bool {
	return ref == "" || ref == githubDefaultRef
}

// SplitRef separates a source spelling into the part a record stores and the ref
// spelled inline in it. The stored part keeps the form the user wrote — a
// github record reads github:owner/repo, not the resolved raw URL — so editing
// the record's ref re-targets the fetch instead of leaving one ref frozen inside
// a URL. Splitting and re-resolving yields the same fetch as parsing the
// original spelling.
func SplitRef(raw string) (body, ref string, err error) {
	src, err := parseSource(raw)
	if err != nil {
		return "", "", err
	}
	return src.stored, src.ref, nil
}

// IsGist reports whether the spelling names a gist rather than a repo or a URL.
func IsGist(raw string) bool {
	scheme, _, ok := splitScheme(raw)
	return ok && scheme == "gist"
}

// IsFile reports whether the spelling names a local file.
func IsFile(raw string) bool {
	scheme, _, ok := splitScheme(raw)
	return ok && scheme == "file"
}

// FilePath reports the local path a file: source names, in the form the
// operating system opens. ok is false when raw is not a file: source.
func FilePath(raw string) (path string, ok bool) {
	scheme, rest, found := splitScheme(raw)
	if !found || scheme != "file" {
		return "", false
	}
	return filepath.FromSlash(rest), true
}

// FileSource spells a local file source from an absolute path: `file:` and the
// path with forward slashes. A record stores the absolute path, since a
// relative one breaks when the working directory changes.
func FileSource(abs string) string { return fileURL(abs) }

func fileURL(path string) string { return "file:" + filepath.ToSlash(path) }

// sourceKind is the form a source was written in. The zero value is no form, so
// a source that was never parsed cannot resolve into a github URL.
type sourceKind int

const (
	githubSource sourceKind = iota + 1
	gistSource
	urlSource
	fileSource
)

// source is a parsed source before its defaults are filled: the parts the
// form contributes, plus the ref spelled inline, if any.
type source struct {
	raw       string
	kind      sourceKind
	base      string   // urlSource: the URL with the inline ref peeled off
	owner     string   // githubSource
	repo      string   // githubSource
	path      []string // githubSource: the file path inside the repo
	gistOwner string   // gistSource
	gistID    string   // gistSource
	gistFile  string   // gistSource: the file inside the gist
	ref       string   // spelled inline in raw, "" when absent
	// abs marks a fileSource whose path is absolute, which is the only form a
	// record may hold.
	abs bool
	// stored is the spelling a record keeps: the source as written with only the
	// inline ref peeled off, never the resolved URL.
	stored string
}

func parseSource(raw string) (source, error) {
	scheme, rest, ok := splitScheme(raw)
	if !ok {
		return source{}, fmt.Errorf("source %q has no scheme; want the github:owner/repo, gist:owner/id, https:// or file: form", raw)
	}
	switch scheme {
	case "github":
		return parseGitHubSource(raw, rest)
	case "gist":
		return parseGistSource(raw, rest)
	case "https":
		return parseURLSource(raw)
	case "file":
		return parseFileSource(raw, rest)
	case "http":
		return source{}, fmt.Errorf("source %q is plain http; enver fetches sources over https only", raw)
	default:
		return source{}, fmt.Errorf("source %q uses scheme %q, which enver does not resolve; want the github:owner/repo, gist:owner/id, https:// or file: form", raw, scheme)
	}
}

// parseFileSource reads the path a file: source names. The rest is the path
// whole — an @ in it is a character of a file name, never a ref. An absolute
// path is cleaned and stored with forward slashes; a relative one is kept as
// typed for registration to resolve, and refuses to resolve on its own.
func parseFileSource(raw, rest string) (source, error) {
	if rest == "" {
		return source{}, fmt.Errorf("source %q names no file", raw)
	}
	path := filepath.FromSlash(rest)
	if !filepath.IsAbs(path) {
		return source{raw: raw, kind: fileSource, stored: "file:" + rest}, nil
	}
	cleaned := fileURL(filepath.Clean(path))
	return source{raw: raw, kind: fileSource, base: cleaned, stored: cleaned, abs: true}, nil
}

func parseGitHubSource(raw, rest string) (source, error) {
	body, ref, _, err := splitRef(raw, rest)
	if err != nil {
		return source{}, err
	}
	segments := strings.Split(body, "/")
	if len(segments) < 2 {
		return source{}, fmt.Errorf("source %q is not github:owner/repo[/path][@ref]", raw)
	}
	for _, segment := range segments {
		if segment == "." || segment == ".." {
			return source{}, fmt.Errorf("source %q has a %q segment; a source names one file in the repo, it does not move around it", raw, segment)
		}
		if !tokenRe.MatchString(segment) {
			return source{}, fmt.Errorf("source %q has an unusable segment %q; an owner, repo and path take letters, digits, . _ + ~ -", raw, segment)
		}
	}
	path := segments[2:]
	if len(path) == 0 {
		path = []string{githubDefaultPath}
	}
	return source{raw: raw, kind: githubSource, owner: segments[0], repo: segments[1], path: path, ref: ref, stored: "github:" + body}, nil
}

func validateGistSegments(raw string, segments ...string) error {
	for _, segment := range segments {
		if segment == "." || segment == ".." {
			return fmt.Errorf("source %q has a %q segment; a source names one file in the gist, it does not move around it", raw, segment)
		}
		if !tokenRe.MatchString(segment) {
			return fmt.Errorf("source %q has an unusable segment %q; an owner, id and file take letters, digits, . _ + ~ -", raw, segment)
		}
	}
	return nil
}

func parseGistSource(raw, rest string) (source, error) {
	body, ref, _, err := splitRef(raw, rest)
	if err != nil {
		return source{}, err
	}
	segments := strings.Split(body, "/")
	if len(segments) < 2 {
		return source{}, fmt.Errorf("source %q is not gist:owner/id[/file][@revision]", raw)
	}
	if len(segments) > 3 {
		return source{}, fmt.Errorf("source %q names more than one file; a gist has no directories", raw)
	}
	if err := validateGistSegments(raw, segments...); err != nil {
		return source{}, err
	}
	file := gistDefaultFile
	if len(segments) == 3 {
		file = segments[2]
	}
	return source{raw: raw, kind: gistSource, gistOwner: segments[0], gistID: segments[1], gistFile: file, ref: ref, stored: "gist:" + body}, nil
}

func parseURLSource(raw string) (source, error) {
	base, ref, _, err := splitPathRef(raw)
	if err != nil {
		return source{}, err
	}
	u, err := url.Parse(base)
	if err != nil {
		return source{}, fmt.Errorf("source %q is not a URL enver can fetch: %w", raw, err)
	}
	if u.Host == "" {
		return source{}, fmt.Errorf("source %q has no host", raw)
	}
	return source{raw: raw, kind: urlSource, base: base, ref: ref, stored: base}, nil
}

// resolve fills the defaults and returns the URL to fetch with the ref it
// pins. override is the record's ref, which wins over one spelled inline.
func (s source) resolve(override string) (string, string, error) {
	ref := s.ref
	if override != "" {
		if err := validateRef(s.raw, override); err != nil {
			return "", "", err
		}
		ref = override
	}
	switch s.kind {
	case urlSource:
		return s.base, ref, nil
	case fileSource:
		if !s.abs {
			return "", "", fmt.Errorf("source %q is a relative path; a file: source takes an absolute path", s.raw)
		}
		if ref != "" {
			return "", "", fmt.Errorf("source %q pins ref %q; a file: source has no refs", s.raw, ref)
		}
		return s.base, "", nil
	case githubSource:
		if ref == "" {
			ref = githubDefaultRef
		}
		return strings.Join(append([]string{githubRawURL, s.owner, s.repo, ref}, s.path...), "/"), ref, nil
	case gistSource:
		if ref != "" && !gistRevisionRe.MatchString(ref) {
			return "", "", fmt.Errorf("source %q pins ref %q; a gist has no branches or tags, pin the full 40-character revision sha", s.raw, ref)
		}
		base := strings.Join([]string{gistRawURL, s.gistOwner, s.gistID, "raw"}, "/")
		if ref != "" {
			return base + "/" + ref + "/" + s.gistFile, ref, nil
		}
		return base + "/" + s.gistFile, "", nil
	default:
		return "", "", fmt.Errorf("source %q has no form", s.raw)
	}
}

// Form distinguishes declarations that share a resolved URL but fetch it differently.
func Form(raw string) string {
	scheme, _, _ := splitScheme(raw)
	return scheme
}

// MatchesForm accepts older sidecars without a form unless their ref kind
// proves they came from a GitHub declaration.
func MatchesForm(form string, kind RefKind, raw string) bool {
	if form != "" {
		return form == Form(raw)
	}
	return kind == "" || IsGitHub(raw)
}

// ChangeLabels makes a form switch visible even when both labels use the
// same resolved URL. Never display arbitrary text from a sidecar's form.
func ChangeLabels(form string, kind RefKind, raw, stored, declared string) (string, string) {
	if MatchesForm(form, kind, raw) {
		return stored, declared
	}
	if form == "" && kind != "" {
		form = "github"
	}
	label := func(form string) string {
		switch form {
		case "github", "https", "gist", "file":
			return " [" + form + "]"
		default:
			return " [unknown]"
		}
	}
	return stored + label(form), declared + label(Form(raw))
}

type RefKind string

const (
	RefBranch RefKind = "branch"
	RefTag    RefKind = "tag"
	RefCommit RefKind = "commit"
	RefHead   RefKind = "head"
)

type RefResolver func(owner, repo, ref string) (RefKind, string, error)

var commitRE = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)

func IsCommit(ref string) bool { return commitRE.MatchString(ref) }

func IsGitHubRaw(url string) bool { return strings.HasPrefix(url, githubRawURL+"/") }

// CouldBeGist identifies old URL/ref pairs shared by gist: and literal HTTPS.
func CouldBeGist(url, ref string) bool {
	path, ok := strings.CutPrefix(url, gistRawURL+"/")
	if !ok {
		return false
	}
	parts := strings.Split(path, "/")
	if ref == "" {
		if len(parts) != 4 {
			return false
		}
	} else if len(parts) != 5 || parts[3] != ref || !gistRevisionRe.MatchString(ref) {
		return false
	}
	return parts[2] == "raw" && validateGistSegments(url, parts[0], parts[1], parts[len(parts)-1]) == nil
}

// GitHubKind only trusts a saved type for the matching declaration.
func GitHubKind(ref string, saved RefKind) RefKind {
	switch {
	case Unpinned(ref):
		return RefHead
	case IsCommit(ref):
		return RefCommit
	case strings.HasPrefix(ref, "refs/heads/"):
		return RefBranch
	case strings.HasPrefix(ref, "refs/tags/"):
		return RefTag
	case saved == RefBranch || saved == RefTag:
		return saved
	default:
		return ""
	}
}

func (k RefKind) Qualified(ref string) string {
	if k == RefBranch && !strings.HasPrefix(ref, "refs/heads/") {
		return "refs/heads/" + ref
	}
	if k == RefTag && !strings.HasPrefix(ref, "refs/tags/") {
		return "refs/tags/" + ref
	}
	return ref
}

func validateRef(raw, ref string) error {
	if ref == "" {
		return fmt.Errorf("source %q has an empty ref", raw)
	}
	if IsGitHub(raw) && strings.Contains(ref, "/") {
		for segment := range strings.SplitSeq(ref, "/") {
			if !tokenRe.MatchString(segment) || segment == "." || segment == ".." {
				return fmt.Errorf("source %q pins ref %q with an invalid path segment", raw, ref)
			}
		}
		return nil
	}
	if ref == "." || ref == ".." {
		return fmt.Errorf("source %q pins ref %q; path segment %q is not allowed", raw, ref, ref)
	}
	if !tokenRe.MatchString(ref) {
		return fmt.Errorf("source %q pins ref %q, which a source cannot carry; a ref takes letters, digits, . _ + ~ -", raw, ref)
	}
	return nil
}

func splitScheme(raw string) (scheme, rest string, ok bool) {
	m := schemeRe.FindStringSubmatch(raw)
	if m == nil {
		return "", "", false
	}
	return strings.ToLower(m[1]), raw[len(m[0]):], true
}

// splitRef peels an inline @ref off the end of s. The ref is whatever follows
// the last @, unless that @ opens a segment: a path can hold @types or a
// directory named after an address, and the head before an @ inside a segment
// is read as such a directory. Only GitHub accepts slashes inside a ref.
func splitRef(raw, s string) (head, ref string, has bool, err error) {
	i := strings.LastIndexByte(s, '@')
	if i <= 0 || s[i-1] == '/' {
		return s, "", false, nil
	}
	ref = s[i+1:]
	if err = validateRef(raw, ref); err != nil {
		return "", "", false, err
	}
	return s[:i], ref, true, nil
}

// splitPathRef splits an inline ref off a URL path. Only the path can hold a
// ref: an @ in the userinfo, the query or the fragment belongs to the address,
// so those sources pass through whole.
func splitPathRef(raw string) (head, ref string, has bool, err error) {
	_, rest, ok := strings.Cut(raw, "://")
	if !ok {
		return raw, "", false, nil
	}
	i := strings.IndexAny(rest, "/?#")
	if i < 0 || rest[i] != '/' {
		return raw, "", false, nil
	}
	start := len(raw) - len(rest) + i
	path := rest[i:]
	if j := strings.IndexAny(path, "?#"); j >= 0 {
		path = path[:j]
	}
	head, ref, has, err = splitRef(raw, path)
	if err != nil || !has {
		return raw, "", false, err
	}
	return raw[:start+len(head)] + raw[start+len(path):], ref, true, nil
}

// TagSelections keeps root snapshots comparable, including when a shared
// cache has pending short tags for several declarations.
type TagSelections struct {
	TagURL string `yaml:"tag_url,omitempty"`
	TagRef string `yaml:"tag_ref,omitempty"`
	extra  string
}

type TagSelection struct {
	URL string `yaml:"url"`
	Ref string `yaml:"ref"`
}

func (s TagSelections) AdditionalTags() []TagSelection {
	var tags []TagSelection
	if s.extra != "" {
		_ = json.Unmarshal([]byte(s.extra), &tags)
	}
	return tags
}

func (s TagSelections) SelectsTagFor(raw, url, ref string) bool {
	return IsGitHub(raw) && s.TagSelected(url, ref)
}

func (s TagSelections) TagSelected(url, ref string) bool {
	return url != "" && ref != "" && (s.TagURL == url && s.TagRef == ref || slices.Contains(s.AdditionalTags(), TagSelection{url, ref}))
}

// A displaced download may be the only evidence that another layer's
// short ref names a tag, even after this layer pins a commit.
func (s TagSelections) RetainPublishedTag(form string, kind RefKind, url, ref string) TagSelections {
	if kind == RefTag && (form == "github" || form == "") && GitHubKind(ref, "") == "" {
		return s.WithTags(TagSelection{URL: url, Ref: ref})
	}
	return s
}

func (s TagSelections) WithTags(tags ...TagSelection) TagSelections {
	all := append(s.AdditionalTags(), tags...)
	all = slices.DeleteFunc(all, func(tag TagSelection) bool { return tag.URL == "" || tag.Ref == "" })
	if s.TagURL != "" && s.TagRef != "" {
		all = append(all, TagSelection{s.TagURL, s.TagRef})
	}
	slices.SortFunc(all, func(a, b TagSelection) int { return cmp.Or(cmp.Compare(a.URL, b.URL), cmp.Compare(a.Ref, b.Ref)) })
	return selections(slices.Compact(all))
}

func (s TagSelections) WithoutTag(url, ref string) TagSelections {
	if s.TagURL == "" {
		return s
	}
	all := append([]TagSelection{{s.TagURL, s.TagRef}}, s.AdditionalTags()...)
	i := slices.Index(all, TagSelection{url, ref})
	if i < 0 {
		return s
	}
	return selections(slices.Delete(all, i, i+1))
}

func selections(tags []TagSelection) TagSelections {
	var s TagSelections
	if len(tags) > 0 {
		s.TagURL, s.TagRef = tags[0].URL, tags[0].Ref
	}
	if len(tags) > 1 {
		data, _ := json.Marshal(tags[1:])
		s.extra = string(data)
	}
	return s
}
