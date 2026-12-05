package envmap

import (
	"maps"
	"runtime"
	"slices"
	"testing"
)

var windows = runtime.GOOS == "windows"

func TestZeroValueIsEmpty(t *testing.T) {
	t.Parallel()
	var m Map[int]
	if m.Len() != 0 || m.Has("A") || len(m.Keys()) != 0 {
		t.Fatalf("zero Map is not empty: len=%d keys=%v", m.Len(), m.Keys())
	}
	if _, ok := m.Get("A"); ok {
		t.Fatal("Get on a zero Map found a value")
	}
	m.Delete("A") // must not panic
	for range m.All() {
		t.Fatal("All on a zero Map yielded an entry")
	}
}

func TestSetGetDelete(t *testing.T) {
	t.Parallel()
	var m Map[string]
	m.Set("B", "1")
	m.Set("A", "2")
	if v, ok := m.Get("B"); !ok || v != "1" {
		t.Fatalf("Get(B) = %q, %v", v, ok)
	}
	m.Set("B", "3")
	if v, _ := m.Get("B"); v != "3" || m.Len() != 2 {
		t.Fatalf("overwrite: Get(B) = %q, len = %d", v, m.Len())
	}
	m.Delete("B")
	if m.Has("B") || m.Len() != 1 {
		t.Fatalf("after Delete(B): has=%v len=%d", m.Has("B"), m.Len())
	}
	if v, ok := m.Get("A"); !ok || v != "2" {
		t.Fatalf("Delete(B) disturbed A: %q, %v", v, ok)
	}
}

// The name rule follows the platform: Windows treats environment names
// case-insensitively, so "Path" and "PATH" are one variable there and two
// elsewhere.
func TestCaseRule(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		set         []string // set in order, each to its index
		lookup      string
		wantHas     bool
		wantVal     int
		wantKeys    []string
		wantWinKeys []string
		wantWinVal  int
		wantWinHas  bool
	}{
		{"exact", []string{"PATH"}, "PATH", true, 0, []string{"PATH"}, []string{"PATH"}, 0, true},
		{"other case lookup", []string{"PATH"}, "path", false, 0, []string{"PATH"}, []string{"PATH"}, 0, true},
		{"later spelling replaces", []string{"PATH", "Path"}, "PATH", true, 0, []string{"PATH", "Path"}, []string{"Path"}, 1, true},
		{"three spellings", []string{"path", "PATH", "Path"}, "pAtH", false, 0, []string{"PATH", "Path", "path"}, []string{"Path"}, 2, true},
		{"unrelated names", []string{"PATH", "PATHEXT"}, "Pathext", false, 0, []string{"PATH", "PATHEXT"}, []string{"PATH", "PATHEXT"}, 1, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var m Map[int]
			for i, k := range c.set {
				m.Set(k, i)
			}
			wantHas, wantVal, wantKeys := c.wantHas, c.wantVal, c.wantKeys
			if windows {
				wantHas, wantVal, wantKeys = c.wantWinHas, c.wantWinVal, c.wantWinKeys
			}
			v, ok := m.Get(c.lookup)
			if ok != wantHas || m.Has(c.lookup) != wantHas || (ok && v != wantVal) {
				t.Fatalf("Get(%q) = %d, %v; want %d, %v", c.lookup, v, ok, wantVal, wantHas)
			}
			if got := m.Keys(); !slices.Equal(got, wantKeys) {
				t.Fatalf("Keys = %v, want %v", got, wantKeys)
			}
			if m.Len() != len(wantKeys) {
				t.Fatalf("Len = %d, want %d", m.Len(), len(wantKeys))
			}
		})
	}
}

func TestDeleteFoldsCaseOnWindows(t *testing.T) {
	t.Parallel()
	var m Map[int]
	m.Set("Path", 1)
	m.Delete("PATH")
	if got := m.Has("Path"); got == windows {
		t.Fatalf("after Delete(PATH): Has(Path) = %v on %s", got, runtime.GOOS)
	}
}

func TestAllKeepsInsertionOrder(t *testing.T) {
	t.Parallel()
	var m Map[int]
	for i, k := range []string{"C", "A", "B"} {
		m.Set(k, i)
	}
	m.Set("A", 9) // overwrite keeps the position
	m.Delete("C")
	m.Set("C", 7) // re-adding goes to the end
	var names []string
	var vals []int
	for k, v := range m.All() {
		names = append(names, k)
		vals = append(vals, v)
	}
	if !slices.Equal(names, []string{"A", "B", "C"}) || !slices.Equal(vals, []int{9, 2, 7}) {
		t.Fatalf("All = %v %v", names, vals)
	}
	if got := m.Keys(); !slices.Equal(got, []string{"A", "B", "C"}) {
		t.Fatalf("Keys = %v, want sorted", got)
	}
}

func TestAllStopsEarly(t *testing.T) {
	t.Parallel()
	var m Map[int]
	m.Set("A", 1)
	m.Set("B", 2)
	n := 0
	for range m.All() {
		n++
		break
	}
	if n != 1 {
		t.Fatalf("break after one entry yielded %d", n)
	}
}

func TestCloneIsIndependent(t *testing.T) {
	t.Parallel()
	var m Map[string]
	m.Set("A", "1")
	m.Set("B", "2")
	c := m.Clone()
	c.Set("A", "x")
	c.Delete("B")
	c.Set("C", "3")
	if v, _ := m.Get("A"); v != "1" || !m.Has("B") || m.Has("C") {
		t.Fatalf("editing the clone changed the original: %v", maps.Collect(m.All()))
	}
	if got := maps.Collect(c.All()); !maps.Equal(got, map[string]string{"A": "x", "C": "3"}) {
		t.Fatalf("clone = %v", got)
	}
	var zero Map[int]
	if zc := zero.Clone(); zc.Len() != 0 {
		t.Fatal("clone of a zero Map is not empty")
	}
}

func TestFromMap(t *testing.T) {
	t.Parallel()
	m := FromMap(map[string]int{"B": 2, "A": 1})
	var got []string
	for k := range m.All() {
		got = append(got, k)
	}
	if !slices.Equal(got, []string{"A", "B"}) {
		t.Fatalf("FromMap inserts in sorted order, got %v", got)
	}
}
