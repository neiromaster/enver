// Package varsubst resolves $VAR-style references in enver profile values. It is
// the in-process interpolation engine: no shell, no command substitution.
package varsubst

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// expandValue expands $VAR and ${VAR} (with the :-, -, :+, + operators) in s. $$
// is a literal $. A $ that does not start a reference ($(…), $5, trailing $) is
// left literal. lookup returns the value and whether the name is set. Operands of
// braced operators are themselves expanded.
func expandValue(s string, lookup func(name string) (string, bool)) string {
	var b strings.Builder
	i := 0
	for i < len(s) {
		if s[i] != '$' {
			b.WriteByte(s[i])
			i++
			continue
		}
		if i+1 < len(s) && s[i+1] == '$' {
			b.WriteByte('$')
			i += 2
			continue
		}
		if i+1 < len(s) && s[i+1] == '{' {
			end := closingBrace(s[i+2:])
			if end < 0 {
				// Unmatched ${: the remainder is literal, not a mix of literal
				// text and any well-formed reference nested inside it.
				b.WriteString(s[i:])
				return b.String()
			}
			b.WriteString(evalBraced(s[i+2:i+2+end], lookup))
			i += 2 + end + 1
			continue
		}
		name, n := readName(s[i+1:])
		if n == 0 {
			b.WriteByte('$')
			i++
			continue
		}
		v, _ := lookup(name)
		b.WriteString(v)
		i += 1 + n
	}
	return b.String()
}

// closingBrace returns the index of the `}` that closes a braced expression
// whose content starts at s[0], counting nesting depth so operand references
// like ${A:-${B}} end at their own brace. -1 when unmatched.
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

// readName reads an identifier ([A-Za-z_][A-Za-z0-9_]*) from the start of s,
// returning the name and its byte length (0 if s does not start with one).
func readName(s string) (string, int) {
	if len(s) == 0 || !isNameStart(s[0]) {
		return "", 0
	}
	n := 1
	for n < len(s) && isNamePart(s[n]) {
		n++
	}
	return s[:n], n
}

func isNameStart(c byte) bool {
	return c == '_' || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
}

func isNamePart(c byte) bool {
	return isNameStart(c) || (c >= '0' && c <= '9')
}

// evalBraced evaluates the inside of ${...}: a name plus an optional operator
// (:-, -, :+, +) and operand. An invalid name or unknown operator is returned
// literally as ${expr}.
func evalBraced(expr string, lookup func(name string) (string, bool)) string {
	name, n := readName(expr)
	if n == 0 {
		return "${" + expr + "}"
	}
	rest := expr[n:]
	v, ok := lookup(name)
	switch {
	case rest == "":
		if ok {
			return v
		}
		return ""
	case strings.HasPrefix(rest, ":-"):
		if ok && v != "" {
			return v
		}
		return expandValue(rest[2:], lookup)
	case strings.HasPrefix(rest, "-"):
		if ok {
			return v
		}
		return expandValue(rest[1:], lookup)
	case strings.HasPrefix(rest, ":+"):
		if ok && v != "" {
			return expandValue(rest[2:], lookup)
		}
		return ""
	case strings.HasPrefix(rest, "+"):
		if ok {
			return expandValue(rest[1:], lookup)
		}
		return ""
	default:
		return "${" + expr + "}"
	}
}

// Rules narrows what a value may refer to. A nil func answers false for
// every key.
type Rules struct {
	// Restricted reports a key whose value may not read the process
	// environment and may not reach a Secret key, directly or through the
	// values it refers to.
	Restricted func(key string) bool
	// Secret reports a key a restricted value must not reach.
	Secret func(key string) bool
}

// SecretRefError is a restricted value whose expansion reached a secret: Key
// is the restricted key, Ref the secret it reached.
type SecretRefError struct {
	Key, Ref string
}

func (e *SecretRefError) Error() string {
	return fmt.Sprintf("%s references secret %s", e.Key, e.Ref)
}

// Expand resolves references across env. Each value is expanded depth-first
// against the profile's own values first, then osEnv; osEnv values are leaves
// (not re-expanded). A value that refers to its own key reads that name from
// osEnv instead, so PATH: "/x:$PATH" extends the process PATH. Any other
// reference that forms a cycle is treated as unset and so resolves to empty.
// The result is a new map; env and osEnv are not mutated.
func Expand(env, osEnv map[string]string) map[string]string {
	out, _ := ExpandRules(env, osEnv, Rules{})
	return out
}

// ExpandRules is Expand under rules. A restricted value reads profile keys
// only: a name the profile does not define resolves to empty instead of
// falling through to osEnv. Every key referred to expands by its own rules,
// so a plain key of the user's still reads osEnv, but once a restricted value
// is being expanded, reaching a secret anywhere down the chain is an error.
// Keys are expanded in name order and the first violation is returned, so the
// same input always reports the same key; the map is nil then.
func ExpandRules(env, osEnv map[string]string, rules Rules) (map[string]string, error) {
	restricted := func(k string) bool { return rules.Restricted != nil && rules.Restricted(k) }
	secret := func(k string) bool { return rules.Secret != nil && rules.Secret(k) }
	var failure *SecretRefError
	// origin is the restricted key whose expansion is under way, "" outside
	// one; owner is the key whose value is being read.
	var resolve func(s, owner, origin string, visited map[string]bool) string
	lookup := func(name, owner, origin string, visited map[string]bool) (string, bool) {
		v, ok := env[name]
		// A value naming its own key (PATH: "/x:$PATH") extends what the
		// process has, so the lookup falls through to osEnv.
		if ok && visited[name] && name != owner {
			return "", false // a cycle through other keys: act as unset
		}
		if ok && !visited[name] {
			if origin != "" && secret(name) {
				if failure == nil {
					failure = &SecretRefError{Key: origin, Ref: name}
				}
				return "", true
			}
			if origin == "" && restricted(name) {
				origin = name
			}
			visited[name] = true
			r := resolve(v, name, origin, visited)
			delete(visited, name)
			return r, true
		}
		if restricted(owner) {
			return "", false
		}
		if v, ok := osEnv[name]; ok {
			return v, true
		}
		return "", false
	}
	resolve = func(s, owner, origin string, visited map[string]bool) string {
		return expandValue(s, func(name string) (string, bool) {
			return lookup(name, owner, origin, visited)
		})
	}
	out := make(map[string]string, len(env))
	for _, k := range slices.Sorted(maps.Keys(env)) {
		origin := ""
		if restricted(k) {
			origin = k
		}
		out[k] = resolve(env[k], k, origin, map[string]bool{k: true})
		if failure != nil {
			return nil, failure
		}
	}
	return out, nil
}
