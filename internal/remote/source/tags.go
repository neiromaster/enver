package source

import (
	"regexp"
	"strconv"
	"strings"
)

// semverTagRe matches the tag shapes enver pins to: an optional v, three
// numeric parts and an optional -prerelease suffix. Build metadata (+…) is
// not a shape enver ranks, and a tag without three parts is not a version.
var semverTagRe = regexp.MustCompile(`^v?([0-9]+)\.([0-9]+)\.([0-9]+)(?:-([0-9A-Za-z.-]+))?$`)

// semver is a tag split into the parts its precedence compares: the three
// numbers and the dot-separated prerelease identifiers, empty for a release.
type semver struct {
	major, minor, patch int
	pre                 []string
}

func parseSemver(tag string) (semver, bool) {
	m := semverTagRe.FindStringSubmatch(tag)
	if m == nil {
		return semver{}, false
	}
	var v semver
	var err error
	if v.major, err = strconv.Atoi(m[1]); err != nil {
		return semver{}, false
	}
	if v.minor, err = strconv.Atoi(m[2]); err != nil {
		return semver{}, false
	}
	if v.patch, err = strconv.Atoi(m[3]); err != nil {
		return semver{}, false
	}
	if m[4] != "" {
		v.pre = strings.Split(m[4], ".")
		for _, id := range v.pre {
			if id == "" {
				return semver{}, false
			}
		}
	}
	return v, true
}

// compare returns -1, 0 or 1 as v's precedence stands against o's: the numbers
// first, then a release over a prerelease, then the identifiers field by
// field, a numeric field below an alphanumeric one.
func (v semver) compare(o semver) int {
	if c := cmpInt(v.major, o.major); c != 0 {
		return c
	}
	if c := cmpInt(v.minor, o.minor); c != 0 {
		return c
	}
	if c := cmpInt(v.patch, o.patch); c != 0 {
		return c
	}
	switch {
	case len(v.pre) == 0 && len(o.pre) == 0:
		return 0
	case len(v.pre) == 0:
		return 1
	case len(o.pre) == 0:
		return -1
	}
	for i := 0; i < len(v.pre) && i < len(o.pre); i++ {
		if c := cmpPre(v.pre[i], o.pre[i]); c != 0 {
			return c
		}
	}
	return cmpInt(len(v.pre), len(o.pre))
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func cmpPre(a, b string) int {
	an, aNum := preNumber(a)
	bn, bNum := preNumber(b)
	switch {
	case aNum && bNum:
		return cmpInt(an, bn)
	case aNum:
		return -1
	case bNum:
		return 1
	}
	return strings.Compare(a, b)
}

// preNumber reads a prerelease identifier made of digits only; a leading zero
// still reads as the number it spells.
func preNumber(id string) (int, bool) {
	for i := 0; i < len(id); i++ {
		if id[i] < '0' || id[i] > '9' {
			return 0, false
		}
	}
	if id == "" {
		return 0, false
	}
	n, err := strconv.Atoi(id)
	if err != nil {
		return 0, false
	}
	return n, true
}

// LatestTag picks the tag of highest semver precedence among names. Tags of
// any other shape are ignored, and ok is false when none has the shape. Two
// spellings of one version (v1.2.0 and 1.2.0) tie on precedence; the
// lexicographically greater spelling wins, so the choice does not depend on
// the order the API listed them.
func LatestTag(names []string) (tag string, ok bool) {
	var best semver
	for _, name := range names {
		v, valid := parseSemver(name)
		if !valid {
			continue
		}
		if !ok {
			best, tag, ok = v, name, true
			continue
		}
		if c := v.compare(best); c > 0 || (c == 0 && name > tag) {
			best, tag = v, name
		}
	}
	return tag, ok
}

// GitHubRepo returns the owner and repository a github: source names, for the
// API lookups default pinning makes.
func GitHubRepo(raw string) (owner, repo string, ok bool) {
	src, err := parseSource(raw)
	if err != nil || src.kind != githubSource {
		return "", "", false
	}
	return src.owner, src.repo, true
}

// IsGitHub reports whether the spelling names a github repository file.
func IsGitHub(raw string) bool {
	scheme, _, ok := splitScheme(raw)
	return ok && scheme == "github"
}

// IsHTTPS reports whether the spelling is a plain https source, which carries
// no ref of its own to pin.
func IsHTTPS(raw string) bool {
	scheme, _, ok := splitScheme(raw)
	return ok && scheme == "https"
}

// IsVersionTag reports whether ref has the semver tag shape pinning ranks, so
// an update check knows a tagged record can be compared with the tag list.
func IsVersionTag(ref string) bool {
	_, ok := parseSemver(ref)
	return ok
}

// NewerTag picks the highest tag in names that ranks above the ref a record is
// currently pinned to. A current ref that is not a version tag has no newer
// tag to compare against; ok is false in that case and when nothing ranks
// above it.
func NewerTag(current string, names []string) (tag string, ok bool) {
	cur, valid := parseSemver(current)
	if !valid {
		return "", false
	}
	var best semver
	for _, name := range names {
		v, valid := parseSemver(name)
		if !valid || v.compare(cur) <= 0 {
			continue
		}
		if !ok || v.compare(best) > 0 || (v.compare(best) == 0 && name > tag) {
			best, tag, ok = v, name, true
		}
	}
	return tag, ok
}

// DefaultName derives the record name a source registers under when the user
// named none: a github source takes its repository name, a gist takes gist-
// and its id. A source whose name the spelling cannot supply — https and file
// — reports ok=false, as does an unparseable source.
func DefaultName(raw string) (name string, ok bool) {
	src, err := parseSource(raw)
	if err != nil {
		return "", false
	}
	switch src.kind {
	case githubSource:
		return src.repo, true
	case gistSource:
		return "gist-" + src.gistID, true
	}
	return "", false
}
