// Package dotenv renders enver profiles as .env documents and parses such
// documents back. The format aims for broad compatibility with common dotenv
// consumers while round-tripping cleanly through enver itself.
package dotenv

import (
	"fmt"
	"strings"

	"github.com/neiromaster/enver/internal/envname"
)

// needsQuote reports whether v must be quoted in a .env file. A value is
// safe bare only when it is non-empty and free of whitespace, comment/start/hash
// metacharacters, quotes, backslashes, dollar signs, and control characters.
func needsQuote(v string) bool {
	if v == "" {
		return true
	}
	for _, r := range v {
		if r < 0x20 || r == 0x7f { // control chars: \t \n \r DEL, etc.
			return true
		}
		switch r {
		case ' ', '#', '=', '\'', '"', '\\', '`', '$':
			return true
		}
	}
	return false
}

// formatExpandable emits a value containing $ as a dotenvx double-quoted string:
// \, " and ` are escaped, and only the reference forms enver itself expands —
// $NAME, ${NAME}, and ${NAME} with the :-, -, :+, + operators — stay raw so the
// consumer expands them. Every other $ is written as \$: $$ (enver's literal
// $), $(…), and the forms bash evaluates as arithmetic ($[…], $((…)),
// ${X:off}, ${X[i]}), where an array subscript runs any command substitution
// found in a variable's value. A bare $NAME directly before [ or a non-ASCII
// byte is written as ${NAME}: zsh subscripts "$NAME[…]" the same way, and may
// read non-ASCII letters as part of the name. A shell sourcing the file ("set -a; . .env")
// therefore resolves references and nothing else. This is the reverse of
// Parse's double-quote bridge, making dotenv output round-trip through import.
func formatExpandable(v string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(v); i++ {
		c := v[i]
		switch c {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '`':
			b.WriteString("\\`")
		case '$':
			if n := referenceHead(v[i+1:]); n > 0 {
				if v[i+1] != '{' && i+1+n < len(v) && (v[i+1+n] == '[' || v[i+1+n] >= 0x80) {
					// zsh reads "$A[i]" as a subscript and evaluates i as
					// arithmetic, and in a UTF-8 locale it takes non-ASCII
					// letters into the name; braces end the name here.
					b.WriteString("${" + v[i+1:i+1+n] + "}")
				} else {
					b.WriteString(v[i : i+1+n])
				}
				i += n
				continue
			}
			b.WriteString(`\$`)
			if i+1 < len(v) && v[i+1] == '$' {
				i++
			}
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// referenceHead reports how many bytes after a $ belong to the head of a
// reference that may stay raw: NAME for $NAME, or {NAME plus its operator for
// a well-formed ${…} whose closing brace exists. The operand, if any, is not
// part of the head — formatExpandable scans it with the same rules. 0 means
// the $ does not start an allowed reference and must be escaped.
func referenceHead(s string) int {
	if n := nameLen(s); n > 0 {
		return n
	}
	if len(s) == 0 || s[0] != '{' {
		return 0
	}
	end := closingBrace(s[1:])
	if end < 0 {
		return 0
	}
	inner := s[1 : 1+end]
	n := nameLen(inner)
	if n == 0 {
		return 0
	}
	rest := inner[n:]
	switch {
	case rest == "":
		return 1 + n
	case strings.HasPrefix(rest, ":-"), strings.HasPrefix(rest, ":+"):
		return 1 + n + 2
	case strings.HasPrefix(rest, "-"), strings.HasPrefix(rest, "+"):
		return 1 + n + 1
	}
	return 0
}

// nameLen returns the length of the identifier at the start of s, 0 if none.
func nameLen(s string) int {
	n := 0
	for n < len(s) && (s[n] == '_' || (s[n] >= 'A' && s[n] <= 'Z') || (s[n] >= 'a' && s[n] <= 'z') || (n > 0 && s[n] >= '0' && s[n] <= '9')) {
		n++
	}
	return n
}

// closingBrace returns the index of the } that closes a ${ whose content
// starts at s[0], counting nesting the way enver's interpolation does; -1 when
// unmatched.
func closingBrace(s string) int {
	depth := 1
	for j := 0; j < len(s); j++ {
		switch s[j] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return j
			}
		}
	}
	return -1
}

// Options controls .env rendering.
type Options struct {
	Header  bool     // emit the 2-line origin/secrets header
	Profile string   // profile name, for the header
	Chain   []string // resolved extends chain (name → … → root), for the header
}

// tombstoneRow renders one unset tombstone: the commented-out assignment naming
// the profile that unset the key. parseTombstone recognizes exactly this shape,
// so a rendered document re-imports without the rows landing as comments on the
// next key.
func tombstoneRow(key, by string) string {
	return fmt.Sprintf("# %s=  # unset by %q\n", key, by)
}

// parseTombstone reports whether line is a tombstone row Format emitted and
// returns the key it fences. The match is exact — valid key, `=`, two spaces,
// `# unset by `, quoted profile — so ordinary comments never qualify.
func parseTombstone(line string) (string, bool) {
	s := strings.TrimPrefix(line, "#")
	s = strings.TrimPrefix(s, " ")
	key, rest, ok := strings.Cut(s, "=")
	if !ok || !validKey(key) {
		return "", false
	}
	const attribution = `  # unset by "`
	if len(rest) < len(attribution)+1 ||
		!strings.HasPrefix(rest, attribution) ||
		!strings.HasSuffix(rest, `"`) {
		return "", false
	}
	return key, true
}

// Format renders env as a .env document. Keys are sorted for stable output.
// When opts.Header is set, a 2-line header precedes the variables. For each key
// present in comments, the comment is emitted as "# "-prefixed line(s) above the
// variable; keys without a comment produce no comment line. Values are bare when
// safe and double-quoted dotenvx-style when unsafe, including values carrying
// $ references the consumer should expand. Keys in unsets — mapping each
// key to the profile that unset it — render as commented-out assignments
// (`# KEY=  # unset by "profile"`) interleaved in the same sort, so the file
// also documents the variables deliberately absent from the profile. Format
// performs no I/O.
func Format(env map[string]string, comments map[string]string, unsets map[string]string, opts Options) []byte {
	var b strings.Builder
	if opts.Header {
		fmt.Fprintf(&b, "# Generated by enver from profile %q\n", opts.Profile)
		fmt.Fprintf(&b, "# Chain: %s. Values decrypted — do not commit this file.\n\n",
			strings.Join(opts.Chain, " → "))
	}
	for _, k := range envname.SortedUnion(env, unsets) {
		v, live := env[k]
		if !live {
			b.WriteString(tombstoneRow(k, unsets[k]))
			continue
		}
		b.WriteString(formatComment(comments[k]))
		if needsQuote(v) {
			v = formatExpandable(v)
		}
		fmt.Fprintf(&b, "%s=%s\n", k, v)
	}
	return []byte(b.String())
}

// formatComment normalizes a stored comment into "# "-prefixed line(s). Each line
// has any leading "#" (and surrounding spaces) stripped before re-prefixing, so
// output is uniform regardless of how the YAML node tree stored the prefixes —
// notably the multi-line case where stripCommentPrefix strips only the first line
// at extraction and formatComment normalizes the remaining lines.
// Returns "" when the comment is empty, so callers can always append the result.
func formatComment(c string) string {
	c = strings.TrimSpace(c)
	if c == "" {
		return ""
	}
	var b strings.Builder
	for line := range strings.SplitSeq(c, "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "#"))
		if line == "" {
			b.WriteString("#\n")
			continue
		}
		fmt.Fprintf(&b, "# %s\n", line)
	}
	return b.String()
}
