// Package envmap holds environment variables in a map that compares names the
// way the platform does — byte-exact on POSIX, case-insensitive on Windows —
// and remembers the order names were first set.
package envmap

import (
	"iter"
	"maps"
	"slices"

	"github.com/neiromaster/enver/internal/envname"
)

// Map is an environment keyed by variable name. The zero value is an empty map
// ready to use. Names match under envname.Equal; setting a name that matches
// an existing one replaces the value and takes the new spelling, keeping the
// entry's position. Map has value semantics only through Clone: copying a Map
// shares its storage.
type Map[V any] struct {
	entries []entry[V]
	index   map[string]int // envname.Fold(name) -> position in entries
}

type entry[V any] struct {
	name string
	val  V
}

// FromMap builds a Map from a Go map, inserting names in sorted order so the
// result does not depend on map iteration.
func FromMap[V any](src map[string]V) Map[V] {
	var m Map[V]
	for _, k := range slices.Sorted(maps.Keys(src)) {
		m.Set(k, src[k])
	}
	return m
}

// Len is the number of variables.
func (m *Map[V]) Len() int { return len(m.entries) }

// Get returns the value of name and whether it is set.
func (m *Map[V]) Get(name string) (V, bool) {
	if i, ok := m.index[envname.Fold(name)]; ok {
		return m.entries[i].val, true
	}
	var zero V
	return zero, false
}

// Has reports whether name is set.
func (m *Map[V]) Has(name string) bool {
	_, ok := m.index[envname.Fold(name)]
	return ok
}

// Set assigns val to name. A name matching an existing entry replaces its
// value and spelling in place; a new name goes to the end.
func (m *Map[V]) Set(name string, val V) {
	key := envname.Fold(name)
	if i, ok := m.index[key]; ok {
		m.entries[i] = entry[V]{name, val}
		return
	}
	if m.index == nil {
		m.index = map[string]int{}
	}
	m.index[key] = len(m.entries)
	m.entries = append(m.entries, entry[V]{name, val})
}

// Delete removes name; deleting an unset name does nothing.
func (m *Map[V]) Delete(name string) {
	key := envname.Fold(name)
	i, ok := m.index[key]
	if !ok {
		return
	}
	delete(m.index, key)
	m.entries = slices.Delete(m.entries, i, i+1)
	for j := i; j < len(m.entries); j++ {
		m.index[envname.Fold(m.entries[j].name)] = j
	}
}

// Keys returns the names, sorted.
func (m *Map[V]) Keys() []string {
	out := make([]string, len(m.entries))
	for i, e := range m.entries {
		out[i] = e.name
	}
	slices.Sort(out)
	return out
}

// All yields the names and values in the order the names were first set.
func (m *Map[V]) All() iter.Seq2[string, V] {
	return func(yield func(string, V) bool) {
		for _, e := range m.entries {
			if !yield(e.name, e.val) {
				return
			}
		}
	}
}

// Clone returns a Map that shares no storage with m. Values are copied as is.
func (m *Map[V]) Clone() Map[V] {
	return Map[V]{entries: slices.Clone(m.entries), index: maps.Clone(m.index)}
}
