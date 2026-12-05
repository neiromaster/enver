package resolve

import (
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/remote/project"
)

// layers decodes the YAML of each layer and stacks them bottom to top: the
// remote content of record "llm" (projected into its namespace), then global,
// then local. An empty string leaves the layer out.
func layers(t *testing.T, remote, global, local string) Stack {
	t.Helper()
	var s Stack
	if remote != "" {
		doc, err := model.DecodeRemote([]byte(remote), "remote")
		if err != nil {
			t.Fatal(err)
		}
		if doc, err = project.Document(doc, "llm"); err != nil {
			t.Fatal(err)
		}
		s = append(s, Layer{Kind: Remote, Record: "llm", Doc: doc})
	}
	for _, l := range []struct {
		kind LayerKind
		src  string
	}{{Global, global}, {Local, local}} {
		if l.src == "" {
			continue
		}
		doc, err := model.Decode([]byte(l.src), l.kind.String())
		if err != nil {
			t.Fatal(err)
		}
		s = append(s, Layer{Kind: l.kind, Doc: doc, Path: l.kind.String() + ".yaml"})
	}
	return s
}

// The table of layer-semantics examples: the value of K after resolving the
// call, "-" when K is absent. Each copy is searched top-down first; only when
// no copy mentions K do the parents count — the extends of every copy from the
// bottom copy up, a repeated name keeping its topmost place, later parents
// stronger, and one parent's unset never hiding a sibling's value.
func TestVectors(t *testing.T) {
	t.Parallel()
	cases := []struct {
		id                    string
		remote, global, local string
		call                  []model.ProfileName
		want                  string
	}{
		{"case 01", "", "profiles: {dev: {env: {K: g}}}", "profiles: {dev: {env: {K: l}}}", names("dev"), "l"},
		{"case 02", "", "profiles: {dev: {env: {K: g}}}", "profiles: {dev: {unset: [K]}}", names("dev"), "-"},
		{"case 03", "", "profiles: {base: {env: {K: b}}, dev: {extends: base, unset: [K]}}", "profiles: {dev: {env: {K: l}}}", names("dev"), "l"},
		{"case 04", "", "profiles: {base: {env: {K: b}}, dev: {extends: base}}", "profiles: {dev: {unset: [K]}}", names("dev"), "-"},
		{"case 05", "", "profiles: {base: {env: {K: b}}, dev: {unset: [K]}}", "profiles: {dev: {extends: [base]}}", names("dev"), "-"},
		{"case 06", "", "profiles: {mix: {env: {K: m}}, dev: {env: {K: g}}}", "profiles: {dev: {extends: [mix]}}", names("dev"), "g"},
		{"case 07", "", "profiles: {a: {env: {K: a}}, b: {unset: [K]}, dev: {extends: [a, b]}}", "", names("dev"), "a"},
		{"case 08", "", "profiles: {a: {unset: [K]}, b: {env: {K: b}}, dev: {extends: [a, b]}}", "", names("dev"), "b"},
		{"case 09", "", "profiles: {base: {env: {K: x}}, a: {extends: base, unset: [K]}, dev: {extends: [a]}}", "", names("dev"), "-"},
		{"case 10", "", "profiles: {base: {env: {K: x}}, dev: {extends: base, unset: [K]}}", "", names("dev"), "-"},
		// Case 11 (env and unset of K in one copy) is a decode error; see TestSetAndUnsetInOneCopy.
		{"case 12", "", "profiles: {a: {env: {K: a}}, b: {unset: [K]}}", "", names("a", "b"), "a"},
		{"case 13", "", "profiles: {dev: {env: {K: g}}}", "profiles: {dev: {env: {OTHER: o}}}", names("dev"), "g"},
		{"case 14", "", "profiles: {base: {env: {K: b}}, dev: {extends: base}}", "profiles: {base: {env: {K: lb}}}", names("dev"), "lb"},
		{"case 15", "profiles: {dev: {env: {K: r}}}", "profiles: {llm/dev: {env: {K: g}}}", "", names("llm/dev"), "g"},
		{"case 16", "profiles: {dev: {env: {K: r}}}", "profiles: {llm/dev: {env: {K: g}}}", "profiles: {llm/dev: {unset: [K]}}", names("llm/dev"), "-"},
		{"case 17", "profiles: {base: {env: {K: rb}}, dev: {extends: base}}", "profiles: {llm/dev: {unset: [K]}}", "", names("llm/dev"), "-"},
		{"case 18", "", "profiles: {a: {env: {K: a}}, b: {env: {K: b}}, dev: {extends: [a]}}", "profiles: {dev: {extends: [b]}}", names("dev"), "b"},
		{"case 19", "", "profiles: {a: {env: {K: a}}, b: {env: {K: b}}, dev: {extends: [a, b]}}", "profiles: {dev: {extends: [a]}}", names("dev"), "a"},
		{"case 20", "", "profiles: {dev: {unset: [K]}}", "profiles: {dev: {env: {K: l}}}", names("dev"), "l"},
		{"case 21", "", "profiles: {base: {env: {K: b}}, dev: {extends: base}}", "profiles: {base: {unset: [K]}}", names("dev"), "-"},
		{"case 22", "profiles: {dev: {unset: [K]}}", "profiles: {llm/dev: {env: {K: g}}}", "", names("llm/dev"), "g"},
	}
	for _, c := range cases {
		t.Run(c.id, func(t *testing.T) {
			t.Parallel()
			s := layers(t, c.remote, c.global, c.local)
			r, err := s.Resolve(c.call...)
			if err != nil {
				t.Fatalf("Resolve(%v): %v", c.call, err)
			}
			got := "-"
			if e, ok := r.Env.Get("K"); ok {
				got = e.Value
			}
			if got != c.want {
				t.Fatalf("K = %s, want %s", got, c.want)
			}
		})
	}
}

func TestSetAndUnsetInOneCopy(t *testing.T) {
	t.Parallel()
	_, err := model.Decode([]byte("profiles: {dev: {env: {K: v}, unset: [K]}}"), "global")
	if err == nil || !strings.Contains(err.Error(), "both sets and unsets") {
		t.Fatalf("Decode = %v, want a load error", err)
	}
}

func names(n ...model.ProfileName) []model.ProfileName { return n }
