package config

// Comparison of the current resolver (Merge + ResolveProfiles) with the new
// one (model.Decode + resolve.Stack). Both read the same layers; every
// difference in the resolved env, its sources, its unsets or its marks must
// fall into one of the known classes of intended change, or the test fails.
//
// Known classes:
//   - set-and-unset: one copy both sets and unsets a key. The new decoder
//     refuses the document; the old resolver let the unset win.
//   - parent-order: several copies of a profile list the same parent. The old
//     fold kept the first place of a repeated name, the new rule keeps the
//     topmost. A difference counts only if it disappears when the new stack is
//     given the old parent order.
//   - fence-era: a copy's unset against a value its profile inherits from a
//     higher layer. The old fold let an unset hide only values from its own
//     layer and below; the new rule lets the first mention among the copies
//     decide, whatever layer the inherited value comes from. A difference
//     counts only if it disappears when the new stack drops exactly the
//     unsets the old rule silenced (with the old parent order applied too).
//   - profile-name: a profile name outside the profile-name rule, which the
//     new decoder refuses.
//
// Set ENVER_DIFF_REPORT to a file path to write the counts and examples.

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/neiromaster/enver/internal/envname"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/remote/project"
	"github.com/neiromaster/enver/internal/resolve"
	"gopkg.in/yaml.v3"
)

// stackFixture is one view: stored remote content by record path, and the
// global and local documents. Records are declared by global and local.
type stackFixture struct {
	Name    string            `yaml:"-"`
	Remotes map[string]string `yaml:"remotes"`
	Global  string            `yaml:"global"`
	Local   string            `yaml:"local"`
}

const (
	classSame       = "same"
	classSetUnset   = "set-and-unset"
	classOrder      = "parent-order"
	className       = "profile-name"
	classEra        = "fence-era"
	classUnexpected = "UNCLASSIFIED"
)

type diffCase struct {
	fixture string
	call    []string
	class   string
	detail  string
}

// oldView folds the layers the way LoadMerged does.
func (f stackFixture) oldView() (Config, error) {
	global, err := parseConfig("global", []byte(f.Global))
	if err != nil {
		return Config{}, err
	}
	local, err := parseConfig("local", []byte(f.Local))
	if err != nil {
		return Config{}, err
	}
	records := mergeRemotes(global.Remotes, local.Remotes)
	contentOf := func(path string) ([]byte, bool) {
		s, ok := f.Remotes[path]
		return []byte(s), ok
	}
	var layers []Layer
	for _, name := range slices.Sorted(maps.Keys(records)) {
		sub, _, err := ComposeTree(name, records[name].NoPrefix, contentOf)
		if err != nil {
			return Config{}, err
		}
		layers = append(layers, sub...)
	}
	base, label := Config{}, LayerGlobal
	if len(layers) > 0 {
		base = layers[0].Config
		for i := 1; i < len(layers); i++ {
			base = Merge(base, layers[i].Config, layers[i-1].Label, layers[i].Label)
		}
		label = layers[len(layers)-1].Label
	}
	cfg := Merge(base, global, label, LayerGlobal)
	return Merge(cfg, local, LayerGlobal, LayerLocal), nil
}

// newStack builds the same view for the new resolver.
func (f stackFixture) newStack() (resolve.Stack, error) {
	global, err := model.Decode([]byte(f.Global), "global")
	if err != nil {
		return nil, err
	}
	local, err := model.Decode([]byte(f.Local), "local")
	if err != nil {
		return nil, err
	}
	records := maps.Clone(global.Remotes)
	if records == nil {
		records = map[model.RecordName]model.Record{}
	}
	maps.Copy(records, local.Remotes)
	var s resolve.Stack
	var compose func(path, prefix string) error
	compose = func(path, prefix string) error {
		data, ok := f.Remotes[path]
		if !ok {
			return nil
		}
		doc, err := model.DecodeRemote([]byte(data), "remote "+path)
		if err != nil {
			return err
		}
		projected, err := project.Document(doc, prefix)
		if err != nil {
			return err
		}
		s = append(s, resolve.Layer{Kind: resolve.Remote, Record: path, Doc: projected})
		for _, child := range slices.Sorted(maps.Keys(doc.Remotes)) {
			childPrefix := prefix
			if !doc.Remotes[child].NoPrefix {
				childPrefix = string(child)
				if prefix != "" {
					childPrefix = prefix + "/" + string(child)
				}
			}
			if err := compose(path+"/"+string(child), childPrefix); err != nil {
				return err
			}
		}
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(records)) {
		prefix := string(name)
		if records[name].NoPrefix {
			prefix = ""
		}
		if err := compose(string(name), prefix); err != nil {
			return nil, err
		}
	}
	s = append(s, resolve.Layer{Kind: resolve.Global, Doc: global}, resolve.Layer{Kind: resolve.Local, Doc: local})
	return s, nil
}

func layerLabel(src resolve.Source) string {
	switch src.Layer {
	case resolve.Remote:
		return RemoteLayer(src.Record)
	case resolve.Local:
		return LayerLocal
	case resolve.File:
		return LayerFile
	}
	return LayerGlobal
}

// outcome is a resolve result in a comparable form.
type outcome struct {
	failed  bool
	env     map[string]string
	sources map[string]string
	unsets  map[string]string
	marked  map[string]bool
}

func (o outcome) String() string {
	if o.failed {
		return "error"
	}
	var parts []string
	for _, k := range slices.Sorted(maps.Keys(o.env)) {
		m := ""
		if o.marked[k] {
			m = "~"
		}
		parts = append(parts, fmt.Sprintf("%s%s=%s@%s", m, k, o.env[k], o.sources[k]))
	}
	for _, k := range slices.Sorted(maps.Keys(o.unsets)) {
		parts = append(parts, fmt.Sprintf("-%s@%s", k, o.unsets[k]))
	}
	return "{" + strings.Join(parts, " ") + "}"
}

func (o outcome) equal(p outcome) bool {
	if o.failed || p.failed {
		return o.failed == p.failed
	}
	return maps.Equal(o.env, p.env) && maps.Equal(o.sources, p.sources) && maps.Equal(o.unsets, p.unsets) && maps.Equal(o.marked, p.marked)
}

func oldOutcome(cfg Config, call []string) outcome {
	r, err := cfg.ResolveProfiles(call)
	if err != nil {
		return outcome{failed: true}
	}
	o := outcome{env: r.Env, sources: map[string]string{}, unsets: map[string]string{}, marked: map[string]bool{}}
	for k, s := range r.Sources {
		o.sources[k] = s.Profile + "@" + s.Layer
	}
	for k, s := range r.Unsets {
		o.unsets[k] = s.Profile + "@" + s.Layer
	}
	for k, m := range r.Marked {
		if m {
			o.marked[k] = true
		}
	}
	return o
}

func newOutcome(s resolve.Stack, call []string) outcome {
	names := make([]model.ProfileName, len(call))
	for i, n := range call {
		names[i] = model.ProfileName(n)
	}
	r, err := s.Resolve(names...)
	if err != nil {
		return outcome{failed: true}
	}
	o := outcome{env: map[string]string{}, sources: map[string]string{}, unsets: map[string]string{}, marked: map[string]bool{}}
	for k, e := range r.Env.All() {
		o.env[k] = e.Value
		if e.Marked {
			o.marked[k] = true
		}
	}
	for k, src := range r.Sources.All() {
		o.sources[k] = string(src.Profile) + "@" + layerLabel(src)
	}
	for k, src := range r.Unsets.All() {
		o.unsets[k] = string(src.Profile) + "@" + layerLabel(src)
	}
	return o
}

// withOldParentOrder gives every profile with several copies the parent list
// the old fold built — copies bottom to top, a repeated name keeping its
// first place — by moving the whole list to the top copy.
func withOldParentOrder(s resolve.Stack) resolve.Stack {
	out := slices.Clone(s)
	for i := range out {
		out[i].Doc.Profiles = maps.Clone(out[i].Doc.Profiles)
	}
	all := map[model.ProfileName]bool{}
	for _, l := range s {
		for n := range l.Doc.Profiles {
			all[n] = true
		}
	}
	for name := range all {
		var merged []model.ProfileName
		top := -1
		for i, l := range out {
			p, ok := l.Doc.Profiles[name]
			if !ok {
				continue
			}
			for _, e := range p.Extends {
				if !slices.Contains(merged, e) {
					merged = append(merged, e)
				}
			}
			if top >= 0 {
				tp := out[top].Doc.Profiles[name]
				tp.Extends = nil
				out[top].Doc.Profiles[name] = tp
			}
			top = i
		}
		if top >= 0 {
			tp := out[top].Doc.Profiles[name]
			tp.Extends = merged
			out[top].Doc.Profiles[name] = tp
		}
	}
	return out
}

func newLayerEra(l resolve.Layer) int {
	return LayerEra(layerLabel(resolve.Source{Layer: l.Kind, Record: l.Record}))
}

// withoutSilencedUnsets emulates the old layer rule for unsets: an unset in a
// copy of P whose key P still resolves, in the old view, to a value from a
// higher layer was silenced there, but kept hiding the values of its own layer
// and below. The emulation drops that unset and the key from P's copies at or
// below its layer.
func withoutSilencedUnsets(old Config, s resolve.Stack) resolve.Stack {
	out := slices.Clone(s)
	for i := range out {
		out[i].Doc.Profiles = maps.Clone(out[i].Doc.Profiles)
	}
	resolved := map[model.ProfileName]*Resolved{}
	for i, l := range out {
		for name, p := range l.Doc.Profiles {
			r, ok := resolved[name]
			if !ok {
				if res, err := old.ResolveProfile(string(name)); err == nil {
					r = &res
				}
				resolved[name] = r
			}
			if r == nil {
				continue
			}
			var silenced []string
			for _, k := range p.Unset {
				if src, live := envname.Get(r.Sources, k); live && LayerEra(src.Layer) > newLayerEra(l) {
					silenced = append(silenced, k)
				}
			}
			if len(silenced) == 0 {
				continue
			}
			p.Unset = slices.DeleteFunc(slices.Clone(p.Unset), func(k string) bool { return slices.Contains(silenced, k) })
			out[i].Doc.Profiles[name] = p
			for j := range out {
				if newLayerEra(out[j]) > newLayerEra(l) {
					continue
				}
				q, ok := out[j].Doc.Profiles[name]
				if !ok {
					continue
				}
				q.Env = q.Env.Clone()
				for _, k := range silenced {
					q.Env.Delete(k)
				}
				out[j].Doc.Profiles[name] = q
			}
		}
	}
	return out
}

// compare resolves every call both ways and classifies each difference. A
// fixture the old loader refuses is skipped: there is nothing to compare.
func compare(f stackFixture, calls func(Config) [][]string) []diffCase {
	old, err := f.oldView()
	if err != nil {
		return nil
	}
	s, err := f.newStack()
	if err != nil {
		class := classUnexpected
		switch {
		case strings.Contains(err.Error(), "both sets and unsets"):
			class = classSetUnset
		case strings.Contains(err.Error(), "invalid profile name"):
			class = className
		}
		return []diffCase{{fixture: f.Name, class: class, detail: err.Error()}}
	}
	var reordered, repaired resolve.Stack
	var out []diffCase
	for _, call := range calls(old) {
		o, n := oldOutcome(old, call), newOutcome(s, call)
		if o.equal(n) {
			out = append(out, diffCase{fixture: f.Name, call: call, class: classSame})
			continue
		}
		if reordered == nil {
			reordered = withOldParentOrder(s)
		}
		if repaired == nil {
			repaired = withoutSilencedUnsets(old, reordered)
		}
		class := classUnexpected
		switch {
		case o.equal(newOutcome(reordered, call)):
			class = classOrder
		case o.equal(newOutcome(repaired, call)):
			class = classEra
		}
		out = append(out, diffCase{fixture: f.Name, call: call, class: class, detail: fmt.Sprintf("old %s, new %s", o, n)})
	}
	return out
}

// everyProfile resolves each profile on its own and each neighbouring pair
// as a composition.
func everyProfile(cfg Config) [][]string {
	names := cfg.ProfileNames()
	var calls [][]string
	for i, n := range names {
		calls = append(calls, []string{n})
		if i > 0 {
			calls = append(calls, []string{names[i-1], n})
		}
	}
	return calls
}

// harvestFixtures collects the YAML documents the tests of config, app and
// the end-to-end suite spell out. Each document is a fixture of its own (as
// the global layer), and each pair of consecutive documents in one test
// function is a global and local pair.
func harvestFixtures(t *testing.T) []stackFixture {
	t.Helper()
	var out []stackFixture
	for _, dir := range []string{".", "../app", "../../cmd/enver", "../../test/e2e"} {
		files, err := filepath.Glob(filepath.Join(dir, "*_test.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			if strings.HasSuffix(file, "resolvediff_test.go") {
				continue
			}
			fset := token.NewFileSet()
			af, err := parser.ParseFile(fset, file, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			for _, decl := range af.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok {
					continue
				}
				var docs []string
				ast.Inspect(fn, func(n ast.Node) bool {
					lit, ok := n.(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						return true
					}
					s, err := strconv.Unquote(lit.Value)
					if err != nil || !strings.Contains(s, "profiles:") {
						return true
					}
					var probe map[string]any
					if yaml.Unmarshal([]byte(s), &probe) != nil {
						return true
					}
					docs = append(docs, s)
					return true
				})
				label := fmt.Sprintf("%s:%s", filepath.ToSlash(file), fn.Name.Name)
				for i, d := range docs {
					out = append(out, stackFixture{Name: fmt.Sprintf("%s#%d", label, i), Global: d})
					if i > 0 {
						out = append(out, stackFixture{Name: fmt.Sprintf("%s#%d+%d", label, i-1, i), Global: docs[i-1], Local: d})
					}
				}
			}
		}
	}
	return out
}

func loadStackFixtures(t *testing.T) []stackFixture {
	t.Helper()
	files, err := filepath.Glob("testdata/stacks/*.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var out []stackFixture
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var f stackFixture
		if err := yaml.Unmarshal(data, &f); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		f.Name = filepath.ToSlash(file)
		out = append(out, f)
	}
	return out
}

// randomStack builds a view of up to three layers (remote content of record
// "llm", global, local), up to five profiles and four keys, with random
// extends and unsets and no cycles: a profile only extends profiles that come
// before it in one global order. A copy never sets and unsets the same key.
func randomStack(r *rand.Rand, id int) stackFixture {
	keys := []string{"A", "B", "C", "D"}[:1+r.IntN(4)]
	nProfiles := 1 + r.IntN(5)
	type copyDoc struct {
		Extends []string          `yaml:"extends,omitempty"`
		Unset   []string          `yaml:"unset,omitempty"`
		Env     map[string]string `yaml:"env,omitempty"`
	}
	type doc struct {
		Remotes  map[string]map[string]string `yaml:"remotes,omitempty"`
		Profiles map[string]copyDoc           `yaml:"profiles,omitempty"`
	}
	useRemote := r.IntN(3) == 0
	// The global order: remote profiles (as seen from user layers) first.
	var order []string
	if useRemote {
		for i := range nProfiles {
			order = append(order, fmt.Sprintf("llm/p%d", i))
		}
	}
	for i := range nProfiles {
		order = append(order, fmt.Sprintf("p%d", i))
	}
	makeCopy := func(idx int, label string, allowed func(j int) (string, bool)) copyDoc {
		var c copyDoc
		for j := range idx {
			if name, ok := allowed(j); ok && r.IntN(3) == 0 {
				c.Extends = append(c.Extends, name)
			}
		}
		r.Shuffle(len(c.Extends), func(a, b int) { c.Extends[a], c.Extends[b] = c.Extends[b], c.Extends[a] })
		for _, k := range keys {
			switch r.IntN(4) {
			case 0:
				if c.Env == nil {
					c.Env = map[string]string{}
				}
				c.Env[k] = fmt.Sprintf("%s.%s", label, order[idx])
			case 1:
				c.Unset = append(c.Unset, k)
			}
		}
		return c
	}
	f := stackFixture{Name: fmt.Sprintf("random#%d", id)}
	if useRemote {
		rd := doc{Profiles: map[string]copyDoc{}}
		for i := range nProfiles {
			if r.IntN(4) == 0 {
				continue
			}
			c := makeCopy(i, "r", func(j int) (string, bool) { return fmt.Sprintf("p%d", j), true })
			rd.Profiles[fmt.Sprintf("p%d", i)] = c
		}
		// Remote extends must name profiles the remote defines.
		for n, c := range rd.Profiles {
			c.Extends = slices.DeleteFunc(c.Extends, func(e string) bool { _, ok := rd.Profiles[e]; return !ok })
			rd.Profiles[n] = c
		}
		data, _ := yaml.Marshal(rd)
		f.Remotes = map[string]string{"llm": string(data)}
	}
	for li, label := range []string{"g", "l"} {
		d := doc{Profiles: map[string]copyDoc{}}
		if li == 0 && useRemote {
			d.Remotes = map[string]map[string]string{"llm": {"url": "https://example.com/x.yaml"}}
		}
		for idx, name := range order {
			if r.IntN(3) == 0 {
				continue
			}
			d.Profiles[name] = makeCopy(idx, label, func(j int) (string, bool) { return order[j], true })
		}
		data, _ := yaml.Marshal(d)
		if li == 0 {
			f.Global = string(data)
		} else {
			f.Local = string(data)
		}
	}
	return f
}

func TestResolveDiff(t *testing.T) {
	var all []diffCase
	var mu sync.Mutex
	add := func(cs []diffCase) {
		mu.Lock()
		all = append(all, cs...)
		mu.Unlock()
	}
	for _, f := range loadStackFixtures(t) {
		if _, err := f.oldView(); err != nil {
			t.Errorf("%s does not load: %v", f.Name, err)
		}
		add(compare(f, everyProfile))
	}
	for _, f := range harvestFixtures(t) {
		add(compare(f, everyProfile))
	}
	r := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // a fixed seed makes the sweep reproducible
	// A few thousand stacks keep the regular run fast under -race; the report
	// run sweeps more.
	n := 3000
	if os.Getenv("ENVER_DIFF_REPORT") != "" {
		n = 20000
	}
	for i := range n {
		add(compare(randomStack(r, i), everyProfile))
	}

	counts := map[string]int{}
	byGroup := map[string]int{}
	examples := map[string][]diffCase{}
	fixtures := map[string]bool{}
	for _, c := range all {
		counts[c.class]++
		byGroup[fixtureGroup(c.fixture)+" "+c.class]++
		fixtures[c.fixture] = true
		if c.class != classSame && len(examples[c.class]) < exampleCap(c.class) {
			examples[c.class] = append(examples[c.class], c)
		}
	}
	t.Logf("fixtures %d, cases %d, by class %v", len(fixtures), len(all), counts)
	if path := os.Getenv("ENVER_DIFF_REPORT"); path != "" {
		writeDiffReport(t, path, len(fixtures), all, byGroup, examples)
	}
	if counts[classSame] == 0 {
		t.Fatal("no case resolved the same both ways; the comparison is not running")
	}
	for _, c := range examples[classUnexpected] {
		t.Errorf("unclassified difference in %s, call %v: %s", c.fixture, c.call, c.detail)
	}
}

// fixtureGroup says where a fixture came from: a stack file, a test of this
// repository, or the random generator.
func fixtureGroup(name string) string {
	switch {
	case strings.HasPrefix(name, "random#"):
		return "random"
	case strings.HasPrefix(name, "testdata/stacks/"):
		return "stacks"
	}
	return "tests"
}

func writeDiffReport(t *testing.T, path string, nFixtures int, all []diffCase, counts map[string]int, examples map[string][]diffCase) {
	t.Helper()
	var b strings.Builder
	fmt.Fprintf(&b, "fixtures: %d\ncases: %d\n\n", nFixtures, len(all))
	for _, class := range slices.Sorted(maps.Keys(counts)) {
		fmt.Fprintf(&b, "%s: %d\n", class, counts[class])
	}
	for _, class := range slices.Sorted(maps.Keys(examples)) {
		fmt.Fprintf(&b, "\n## %s\n", class)
		for _, c := range examples[class] {
			fmt.Fprintf(&b, "\n- %s %v\n  %s\n", c.fixture, c.call, c.detail)
		}
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil { //nolint:gosec // the developer names the report file
		t.Fatal(err)
	}
}

// FuzzResolveDiff feeds random stacks to both resolvers; a difference outside
// the known classes fails.
func FuzzResolveDiff(f *testing.F) {
	for i := range uint64(8) {
		f.Add(i, i*7+1)
	}
	f.Fuzz(func(t *testing.T, a, b uint64) {
		fx := randomStack(rand.New(rand.NewPCG(a, b)), 0) //nolint:gosec // the fuzzer picks the seed
		for _, c := range compare(fx, everyProfile) {
			if c.class == classUnexpected {
				t.Fatalf("unclassified difference, call %v: %s\nremote: %v\nglobal:\n%s\nlocal:\n%s", c.call, c.detail, fx.Remotes, fx.Global, fx.Local)
			}
		}
	})
}

func exampleCap(class string) int {
	if class == classUnexpected {
		return 1000
	}
	return 5
}
