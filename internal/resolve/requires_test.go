package resolve

import (
	"slices"
	"testing"

	"github.com/neiromaster/enver/internal/model"
)

// A requirement follows the same chain as the env: the child's names come
// first, a name declared more than once keeps its first mention, and the
// topmost copy of a profile decides whether the name expects a secret.
func TestRequiresFollowsTheChain(t *testing.T) {
	t.Parallel()
	s := layers(t,
		"profiles: {dev: {requires: [R_TOKEN], env: {K: r}}}",
		"profiles: {base: {requires: [~A, ~B], env: {X: g}}, llm/dev: {extends: base, requires: [A]}}",
		"")
	r := resolve(t, s, "llm/dev")
	want := []Requirement{
		{Name: "A", Secret: false, Profile: "llm/dev"},
		{Name: "R_TOKEN", Secret: false, Profile: "llm/dev"},
		{Name: "B", Secret: true, Profile: "base"},
	}
	if !slices.Equal(r.Requires, want) {
		t.Fatalf("Requires = %+v, want %+v", r.Requires, want)
	}
	if flat := s.Flatten("llm/dev"); !slices.Equal(flat.Requires, []model.Requirement{{Name: "A"}, {Name: "R_TOKEN"}}) {
		t.Fatalf("Flatten requires = %+v", flat.Requires)
	}
}

// The topmost copy's mention of a name decides its secret mark even when a
// lower copy carried the mark.
func TestRequiresSecretMarkComesFromTheTopCopy(t *testing.T) {
	t.Parallel()
	s := layers(t, "profiles: {dev: {requires: [R_TOKEN]}}", "", "profiles: {llm/dev: {requires: [~R_TOKEN]}}")
	r := resolve(t, s, "llm/dev")
	want := []Requirement{{Name: "R_TOKEN", Secret: true, Profile: "llm/dev"}}
	if !slices.Equal(r.Requires, want) {
		t.Fatalf("Requires = %+v, want %+v", r.Requires, want)
	}
	if flat := s.Flatten("llm/dev"); !slices.Equal(flat.Requires, []model.Requirement{{Name: "R_TOKEN", Secret: true}}) {
		t.Fatalf("Flatten requires = %+v, want the top copy's single mention", flat.Requires)
	}
}

// A composition dedupes requirements across the profiles it names, keeping
// the first profile that mentions a name.
func TestRequiresInComposition(t *testing.T) {
	t.Parallel()
	s := layers(t, "", "profiles: {a: {requires: [X]}, b: {requires: [~X, ~Y]}}", "")
	r := resolve(t, s, "a", "b")
	want := []Requirement{
		{Name: "X", Secret: false, Profile: "a"},
		{Name: "Y", Secret: true, Profile: "b"},
	}
	if !slices.Equal(r.Requires, want) {
		t.Fatalf("Requires = %+v, want %+v", r.Requires, want)
	}
}
