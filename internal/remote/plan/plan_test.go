package plan_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/remote/fetch"
	"github.com/neiromaster/enver/internal/remote/plan"
	"github.com/neiromaster/enver/internal/remote/source"
)

// leafDoc is a valid remote file with one profile and no nested records.
const leafDoc = "profiles:\n  p:\n    env:\n      K: v\n"

func admit([]byte, plan.GateOpts) ([]string, error) { return nil, nil }

type fakeNet struct {
	files map[string]string
	calls []string
}

func newNet() *fakeNet                     { return &fakeNet{files: map[string]string{}} }
func (n *fakeNet) add(url, content string) { n.files[url] = content }
func (n *fakeNet) fetch(url string, exact bool) ([]byte, error) {
	n.calls = append(n.calls, url)
	content, ok := n.files[url]
	if !ok {
		return nil, fmt.Errorf("unexpected fetch of %s", url)
	}
	return []byte(content), nil
}
func (n *fakeNet) called(url string) int {
	count := 0
	for _, c := range n.calls {
		if c == url {
			count++
		}
	}
	return count
}

type memEntry struct {
	content    []byte
	state      plan.State
	hasContent bool
}

// memStored stands for the saved side of the store: what earlier pulls left.
type memStored struct {
	entries map[string]memEntry
}

func newMemStored() *memStored { return &memStored{entries: map[string]memEntry{}} }

func (m *memStored) State(path string) (plan.State, bool) {
	e, ok := m.entries[path]
	return e.state, ok && e.state.URL != ""
}

func (m *memStored) Content(path, checksum string) ([]byte, bool) {
	e, ok := m.entries[path]
	return e.content, ok && e.hasContent && checksum == fmt.Sprintf("%x", sha256.Sum256(e.content))
}

func (m *memStored) Spelling(path string) (bool, string) {
	_, ok := m.entries[path]
	return ok, ""
}

func (m *memStored) Paths(root string) []string {
	var out []string
	for p := range m.entries {
		if p == root || strings.HasPrefix(p, root+"/") {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

func (m *memStored) Hosts() []string {
	set := map[string]bool{}
	for _, e := range m.entries {
		if u, err := url.Parse(e.state.URL); err == nil && u.Hostname() != "" {
			set[u.Hostname()] = true
		}
	}
	var out []string
	for h := range set {
		out = append(out, h)
	}
	slices.Sort(out)
	return out
}

// applyPlan does what applying a plan will do, so a second build sees the
// first one's result on the saved side.
func applyPlan(t *testing.T, st *memStored, p plan.Plan) {
	t.Helper()
	for _, s := range p.Steps {
		switch s.Kind {
		case plan.Fetch:
			u, ref, err := source.ResolveRecord(s.Record.URL, s.Record.Ref)
			if err != nil {
				t.Fatalf("resolve %+v: %v", s.Record, err)
			}
			if s.RenamedFrom != "" {
				removeUnder(st, s.RenamedFrom)
			}
			st.entries[s.Path] = memEntry{
				content:    append([]byte(nil), s.Content...),
				state:      plan.State{SourceForm: source.Form(s.Record.URL), RefKind: s.RefKind, URL: u, Ref: ref, Commit: s.Commit, SHA256: fmt.Sprintf("%x", sha256.Sum256(s.Content))},
				hasContent: true,
			}
		case plan.Keep:
		case plan.Sweep:
			removeUnder(st, s.Path)
		}
	}
}

func removeUnder(st *memStored, path string) {
	for p := range st.entries {
		if p == path || strings.HasPrefix(p, path+"/") {
			delete(st.entries, p)
		}
	}
}

func options(n *fakeNet, st plan.Stored) plan.Options {
	return plan.Options{Stored: st, Fetch: n.fetch, Gate: admit, ResolveGitHubRef: func(_, _, ref string) (source.RefKind, string, error) {
		if ref == "HEAD" {
			return source.RefHead, pinSHA, nil
		}
		return source.RefTag, pinSHA, nil
	}}
}

func sameRecord(a, b model.Record) bool {
	return a.URL == b.URL && a.Ref == b.Ref && a.NoPrefix == b.NoPrefix && slices.Equal(a.AllowKeys, b.AllowKeys)
}

func stepAt(t *testing.T, p plan.Plan, path string) plan.Step {
	t.Helper()
	for _, s := range p.Steps {
		if s.Path == path {
			return s
		}
	}
	t.Fatalf("plan has no step for %q: %+v", path, p.Steps)
	return plan.Step{}
}

func rootOnlyTree(childURL string) string {
	return "profiles:\n  p:\n    env:\n      K: v\nremotes:\n  b:\n    url: " + childURL + "\n"
}

// R-01: a root with no nested records is one Fetch step to its host, and the
// root's own host is never reported as new.
func TestPlanRootOnly(t *testing.T) {
	const rootURL = "https://raw.githubusercontent.com/owner/repo/main/presets.yaml"
	n := newNet()
	n.add(rootURL, "profiles:\n  base:\n    env:\n      A: one\n")
	rec := model.Record{URL: rootURL}

	p, err := plan.Build("presets", rec, options(n, nil))
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if p.Root != "presets" {
		t.Errorf("Root = %q, want presets", p.Root)
	}
	if len(p.Steps) != 1 {
		t.Fatalf("Steps = %+v, want one", p.Steps)
	}
	s := p.Steps[0]
	if s.Path != "presets" || s.Kind != plan.Fetch || !sameRecord(s.Record, rec) {
		t.Errorf("step = %+v, want a Fetch of presets", s)
	}
	if s.Commit != "" {
		t.Errorf("Commit = %q, want no revision for literal HTTPS", s.Commit)
	}
	if s.Change != "new" {
		t.Errorf("Change = %q, want new", s.Change)
	}
	if !slices.Equal(p.Hosts, []string{"raw.githubusercontent.com"}) {
		t.Errorf("Hosts = %v, want [raw.githubusercontent.com]", p.Hosts)
	}
	if len(p.NewHosts) != 0 {
		t.Errorf("NewHosts = %v, want empty", p.NewHosts)
	}
	if len(p.Warnings) != 0 {
		t.Errorf("Warnings = %v, want empty", p.Warnings)
	}
}

// R-02: two children naming one source fetch it once and share the bytes.
func TestPlanDedupSharedSource(t *testing.T) {
	const rootURL = "https://example.com/tree.yaml"
	const sharedURL = "https://example.com/shared.yaml"
	rootDoc := `profiles:
  base:
    env:
      A: one
remotes:
  two:
    url: https://example.com/shared.yaml
  one:
    url: https://example.com/shared.yaml
`
	n := newNet()
	n.add(rootURL, rootDoc)
	n.add(sharedURL, leafDoc)

	p, err := plan.Build("tree", model.Record{URL: rootURL}, options(n, newMemStored()))
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(n.calls) != 2 || n.called(sharedURL) != 1 {
		t.Errorf("fetches = %v, want the root and the shared source once", n.calls)
	}
	if len(p.Steps) != 3 {
		t.Fatalf("Steps = %+v, want root and two children", p.Steps)
	}
	one, two := stepAt(t, p, "tree/one"), stepAt(t, p, "tree/two")
	if one.Kind != plan.Fetch || two.Kind != plan.Fetch {
		t.Errorf("children kinds = %v, %v, want Fetch", one.Kind, two.Kind)
	}
	if !bytes.Equal(one.Content, []byte(leafDoc)) || !bytes.Equal(two.Content, []byte(leafDoc)) {
		t.Errorf("children content differs from the shared source")
	}
	if len(one.Content) == 0 || &one.Content[0] != &two.Content[0] {
		t.Error("steps on one source do not share the fetched bytes")
	}
	if one.Commit != "" || two.Commit != "" {
		t.Errorf("commits = %q, %q, want no revision for literal HTTPS", one.Commit, two.Commit)
	}
	if one.Change != "new" || two.Change != "new" {
		t.Errorf("changes = %q, %q, want new", one.Change, two.Change)
	}
	if !slices.Equal(p.Hosts, []string{"example.com"}) {
		t.Errorf("Hosts = %v, want [example.com]", p.Hosts)
	}
	if len(p.NewHosts) != 0 {
		t.Errorf("NewHosts = %v, want empty", p.NewHosts)
	}
}

// R-03: a tree of 65 unique sources is refused at the 65th, before it is fetched.
func TestPlanRecordLimit(t *testing.T) {
	const rootURL = "https://example.com/a.yaml"
	n := newNet()
	var doc strings.Builder
	doc.WriteString("profiles:\n  base:\n    env:\n      A: one\nremotes:\n")
	for i := 1; i <= 64; i++ {
		fmt.Fprintf(&doc, "  c%02d:\n    url: https://example.com/c%02d.yaml\n", i, i)
		n.add(fmt.Sprintf("https://example.com/c%02d.yaml", i), leafDoc)
	}
	n.add(rootURL, doc.String())

	_, err := plan.Build("a", model.Record{URL: rootURL}, options(n, newMemStored()))
	if err == nil {
		t.Fatal("Build succeeded, want the record limit refusal")
	}
	if want := "remote tree exceeds the 64 record limit (65)"; err.Error() != want {
		t.Errorf("err = %q, want %q", err.Error(), want)
	}
	if apperr.CodeOf(err) != apperr.Remote {
		t.Errorf("code = %d, want Remote", apperr.CodeOf(err))
	}
	if len(n.calls) != 64 {
		t.Errorf("fetches = %d, want root plus 63 children", len(n.calls))
	}
}

// R-04: unique content past 16 MiB is refused during the walk.
func TestPlanByteLimit(t *testing.T) {
	const rootURL = "https://example.com/a.yaml"
	n := newNet()
	rootDoc := `profiles:
  base:
    env:
      A: one
remotes:
  x:
    url: https://example.com/x.yaml
  y:
    url: https://example.com/y.yaml
  z:
    url: https://example.com/z.yaml
`
	big := string(bytes.Repeat([]byte(" "), 6<<20))
	n.add(rootURL, rootDoc)
	for _, c := range []string{"x", "y", "z"} {
		n.add("https://example.com/"+c+".yaml", big)
	}

	_, err := plan.Build("a", model.Record{URL: rootURL}, options(n, newMemStored()))
	if err == nil {
		t.Fatal("Build succeeded, want the byte limit refusal")
	}
	if want := "remote tree exceeds the 16 MiB limit"; err.Error() != want {
		t.Errorf("err = %q, want %q", err.Error(), want)
	}
	if apperr.CodeOf(err) != apperr.Remote {
		t.Errorf("code = %d, want Remote", apperr.CodeOf(err))
	}
	if len(n.calls) != 4 {
		t.Errorf("fetches = %d, want root and three children", len(n.calls))
	}
}

// R-05: a declaration chain of 9 records exceeds the depth limit of 8 and
// names the chain.
func TestPlanDepthLimit(t *testing.T) {
	names := []string{"a", "b", "c", "d", "e", "f", "g", "h", "i"}
	n := newNet()
	for i, name := range names[:len(names)-1] {
		next := names[i+1]
		doc := fmt.Sprintf("profiles:\n  p:\n    env:\n      K: v\nremotes:\n  %s:\n    url: https://example.com/%s.yaml\n", next, next)
		n.add("https://example.com/"+name+".yaml", doc)
	}

	_, err := plan.Build("a", model.Record{URL: "https://example.com/a.yaml"}, options(n, newMemStored()))
	if err == nil {
		t.Fatal("Build succeeded, want the depth limit refusal")
	}
	want := "remote tree exceeds the depth limit of 8: a -> b -> c -> d -> e -> f -> g -> h -> i"
	if err.Error() != want {
		t.Errorf("err = %q, want %q", err.Error(), want)
	}
	if apperr.CodeOf(err) != apperr.Remote {
		t.Errorf("code = %d, want Remote", apperr.CodeOf(err))
	}
	if len(n.calls) != 8 {
		t.Errorf("fetches = %d, want a through h", len(n.calls))
	}
}

// R-06: a declaration tree that loops back to a source already being fetched
// is refused.
func TestPlanCycle(t *testing.T) {
	const aURL = "https://example.com/a.yaml"
	const bURL = "https://example.com/b.yaml"
	n := newNet()
	n.add(aURL, "profiles:\n  p:\n    env:\n      K: v\nremotes:\n  b:\n    url: "+bURL+"\n")
	n.add(bURL, "profiles:\n  q:\n    env:\n      K: v\nremotes:\n  a:\n    url: "+aURL+"\n")

	_, err := plan.Build("a", model.Record{URL: aURL}, options(n, newMemStored()))
	if err == nil {
		t.Fatal("Build succeeded, want the cycle refusal")
	}
	want := `remote "a/b/a": its declaration tree loops back to a source this pull is already fetching: a -> b -> a`
	if err.Error() != want {
		t.Errorf("err = %q, want %q", err.Error(), want)
	}
	if apperr.CodeOf(err) != apperr.Remote {
		t.Errorf("code = %d, want Remote", apperr.CodeOf(err))
	}
	if len(n.calls) != 2 {
		t.Errorf("fetches = %d, want a and b", len(n.calls))
	}
}

type newHostPolicy struct{ allowed map[string]bool }

func (p newHostPolicy) Check(host string) error {
	if p.allowed[host] {
		return nil
	}
	return fmt.Errorf("declares a new host %s", host)
}

// R-07: a nested record on a host no saved record knows lands in NewHosts, and
// a policy that refuses new hosts stops the build before that host is contacted.
func TestPlanNewHost(t *testing.T) {
	const rootURL = "https://example.com/a.yaml"
	const childURL = "https://cdn.example.net/x.yaml"
	setup := func() *fakeNet {
		n := newNet()
		n.add(rootURL, rootOnlyTree(childURL))
		n.add(childURL, leafDoc)
		return n
	}

	n := setup()
	p, err := plan.Build("a", model.Record{URL: rootURL}, options(n, newMemStored()))
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if !slices.Equal(p.Hosts, []string{"cdn.example.net", "example.com"}) {
		t.Errorf("Hosts = %v, want [cdn.example.net example.com]", p.Hosts)
	}
	if !slices.Equal(p.NewHosts, []string{"cdn.example.net"}) {
		t.Errorf("NewHosts = %v, want [cdn.example.net]", p.NewHosts)
	}

	refused := setup()
	opts := options(refused, newMemStored())
	opts.Policy = newHostPolicy{allowed: map[string]bool{"example.com": true}}
	_, err = plan.Build("a", model.Record{URL: rootURL}, opts)
	if err == nil {
		t.Fatal("Build succeeded, want the new-host policy refusal")
	}
	if want := `remote "b" declares a new host cdn.example.net`; err.Error() != want {
		t.Errorf("err = %q, want %q", err.Error(), want)
	}
	if apperr.CodeOf(err) != apperr.Remote {
		t.Errorf("code = %d, want Remote", apperr.CodeOf(err))
	}
	if len(refused.calls) != 1 || refused.called(rootURL) != 1 {
		t.Errorf("fetches = %v, want only the root", refused.calls)
	}
}

type privatePolicy struct{ allow bool }

func (p privatePolicy) Check(host string) error {
	ip := net.ParseIP(host)
	if ip != nil && ip.IsPrivate() && !p.allow {
		return fmt.Errorf("points at a private address (%s); pass --allow-private", host)
	}
	return nil
}

func privateTree() *fakeNet {
	const rootURL = "https://example.com/a.yaml"
	const childURL = "https://10.0.0.5/x.yaml"
	n := newNet()
	n.add(rootURL, rootOnlyTree(childURL))
	n.add(childURL, leafDoc)
	return n
}

// R-08: a nested record on a private address is refused before that address is
// contacted.
func TestPlanPrivateAddressRefused(t *testing.T) {
	const rootURL = "https://example.com/a.yaml"
	n := privateTree()
	opts := options(n, newMemStored())
	opts.Policy = privatePolicy{}

	_, err := plan.Build("a", model.Record{URL: rootURL}, opts)
	if err == nil {
		t.Fatal("Build succeeded, want the private address refusal")
	}
	if want := `remote "b" points at a private address (10.0.0.5); pass --allow-private`; err.Error() != want {
		t.Errorf("err = %q, want %q", err.Error(), want)
	}
	if apperr.CodeOf(err) != apperr.Remote {
		t.Errorf("code = %d, want Remote", apperr.CodeOf(err))
	}
	if len(n.calls) != 1 || n.called(rootURL) != 1 {
		t.Errorf("fetches = %v, want only the root", n.calls)
	}
}

// R-09: allowing private addresses lets the same tree build.
func TestPlanPrivateAddressAllowed(t *testing.T) {
	const rootURL = "https://example.com/a.yaml"
	n := privateTree()
	opts := options(n, newMemStored())
	opts.Policy = privatePolicy{allow: true}

	p, err := plan.Build("a", model.Record{URL: rootURL}, opts)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(p.Steps) != 2 || stepAt(t, p, "a").Kind != plan.Fetch || stepAt(t, p, "a/b").Kind != plan.Fetch {
		t.Errorf("Steps = %+v, want two Fetch steps", p.Steps)
	}
	if !slices.Equal(p.Hosts, []string{"10.0.0.5", "example.com"}) {
		t.Errorf("Hosts = %v, want [10.0.0.5 example.com]", p.Hosts)
	}
	if !slices.Equal(p.NewHosts, []string{"10.0.0.5"}) {
		t.Errorf("NewHosts = %v, want [10.0.0.5]", p.NewHosts)
	}
	if len(n.calls) != 2 {
		t.Errorf("fetches = %v, want both records", n.calls)
	}
}

// R-10: a repeated update keeps a child whose stored copy the sidecar vouches
// for and fetches only the root.
func TestPlanKeepsStoredChild(t *testing.T) {
	const rootURL = "https://example.com/a.yaml"
	const childURL = "https://cdn.example.com/b.yaml"
	childRec := model.Record{URL: childURL}
	n := newNet()
	n.add(rootURL, rootOnlyTree(childURL))
	n.add(childURL, leafDoc)
	st := newMemStored()

	first, err := plan.Build("a", model.Record{URL: rootURL}, options(n, st))
	if err != nil {
		t.Fatalf("first Build: %v", err)
	}
	applyPlan(t, st, first)

	n.calls = nil
	second, err := plan.Build("a", model.Record{URL: rootURL}, options(n, st))
	if err != nil {
		t.Fatalf("second Build: %v", err)
	}
	if len(n.calls) != 1 || n.calls[0] != rootURL {
		t.Errorf("second build fetched %v, want only the root", n.calls)
	}
	root := stepAt(t, second, "a")
	if root.Kind != plan.Fetch || root.Change != "" {
		t.Errorf("root = %+v, want a silent Fetch", root)
	}
	child := stepAt(t, second, "a/b")
	if child.Kind != plan.Keep {
		t.Errorf("child kind = %v, want Keep", child.Kind)
	}
	if !bytes.Equal(child.Content, []byte(leafDoc)) {
		t.Errorf("child content = %q, want the stored bytes", child.Content)
	}
	if child.Commit != "" {
		t.Errorf("child commit = %q, want no revision for literal HTTPS", child.Commit)
	}
	if child.Change != "" {
		t.Errorf("child change = %q, want empty", child.Change)
	}
	if !sameRecord(child.Record, childRec) {
		t.Errorf("child record = %+v, want %+v", child.Record, childRec)
	}
	if !slices.Equal(second.Hosts, []string{"example.com"}) {
		t.Errorf("Hosts = %v, want only the root host", second.Hosts)
	}
	if len(second.NewHosts) != 0 {
		t.Errorf("NewHosts = %v, want empty: the child host is saved", second.NewHosts)
	}
}

// R-11: a child the root stopped declaring is a Sweep step.
func TestPlanSweepsDroppedChild(t *testing.T) {
	const rootURL = "https://example.com/a.yaml"
	const bURL = "https://example.com/b.yaml"
	const cURL = "https://cdn.example.com/c.yaml"
	withC := "profiles:\n  base:\n    env:\n      A: one\nremotes:\n  b:\n    url: " + bURL + "\n  c:\n    url: " + cURL + "\n"
	withoutC := "profiles:\n  base:\n    env:\n      A: one\nremotes:\n  b:\n    url: " + bURL + "\n"
	n := newNet()
	n.add(rootURL, withC)
	n.add(bURL, leafDoc)
	n.add(cURL, leafDoc)
	st := newMemStored()

	first, err := plan.Build("a", model.Record{URL: rootURL}, options(n, st))
	if err != nil {
		t.Fatalf("first Build: %v", err)
	}
	applyPlan(t, st, first)

	n.files[rootURL] = withoutC
	n.calls = nil
	second, err := plan.Build("a", model.Record{URL: rootURL}, options(n, st))
	if err != nil {
		t.Fatalf("second Build: %v", err)
	}
	sweep := stepAt(t, second, "a/c")
	if sweep.Kind != plan.Sweep {
		t.Errorf("step a/c kind = %v, want Sweep", sweep.Kind)
	}
	if last := second.Steps[len(second.Steps)-1]; last.Path != "a/c" || last.Kind != plan.Sweep {
		t.Errorf("last step = %+v, want the Sweep of a/c after the walk steps", last)
	}
	if stepAt(t, second, "a/b").Kind != plan.Keep {
		t.Errorf("step a/b is not Keep")
	}
	if len(n.calls) != 1 || n.calls[0] != rootURL {
		t.Errorf("second build fetched %v, want only the root", n.calls)
	}
}

// R-12: a record pinned to a tag and unchanged is kept whole, network untouched.
func TestPlanPinnedTreeKeepsEverything(t *testing.T) {
	const rootURL = "https://raw.githubusercontent.com/owner/repo/" + pinSHA + "/enver.yaml"
	const childURL = "https://cdn.example.com/c.yaml"
	rootRec := model.Record{URL: "github:owner/repo", Ref: "v1.2.0"}
	n := newNet()
	n.add(rootURL, rootOnlyTree(childURL))
	n.add(childURL, leafDoc)
	st := newMemStored()

	first, err := plan.Build("presets", rootRec, options(n, st))
	if err != nil {
		t.Fatalf("first Build: %v", err)
	}
	applyPlan(t, st, first)

	n.calls = nil
	second, err := plan.Build("presets", rootRec, options(n, st))
	if err != nil {
		t.Fatalf("second Build: %v", err)
	}
	if len(n.calls) != 0 {
		t.Errorf("second build fetched %v, want no network", n.calls)
	}
	if len(second.Steps) != 2 {
		t.Fatalf("Steps = %+v, want root and child", second.Steps)
	}
	for _, s := range second.Steps {
		if s.Kind != plan.Keep {
			t.Errorf("step %q kind = %v, want Keep", s.Path, s.Kind)
		}
	}
	root := stepAt(t, second, "presets")
	if root.Commit != pinSHA || !bytes.Equal(root.Content, []byte(rootOnlyTree(childURL))) {
		t.Error("root step lost the stored bytes or commit")
	}
	child := stepAt(t, second, "presets/b")
	if child.Commit != "" || !bytes.Equal(child.Content, []byte(leafDoc)) {
		t.Errorf("child step = %+v, want the stored bytes and commit", child)
	}
	if len(second.Hosts) != 0 || len(second.NewHosts) != 0 {
		t.Errorf("Hosts = %v, NewHosts = %v, want both empty", second.Hosts, second.NewHosts)
	}
}

// The fold's duplicate-name advisory rides along in Warnings.
func TestPlanDuplicateNameWarning(t *testing.T) {
	const rootURL = "https://example.com/team.yaml"
	const childURL = "https://example.com/child.yaml"
	n := newNet()
	n.add(rootURL, "profiles:\n  base:\n    env:\n      A: one\nremotes:\n  child:\n    url: "+childURL+"\n    no_prefix: true\n")
	n.add(childURL, "profiles:\n  base:\n    env:\n      B: two\n")

	p, err := plan.Build("team", model.Record{URL: rootURL}, options(n, newMemStored()))
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	want := `remote "team/child": its profile "team/base" collides with the same profile name already loaded from remote "team"; the fold runs parent-first then in sorted record order, so "team/child" wins`
	if !slices.Contains(p.Warnings, want) {
		t.Errorf("Warnings = %q, want %q", p.Warnings, want)
	}
}

// A projected target the pulled subtree does not define is refused.
func TestPlanDanglingExtends(t *testing.T) {
	const rootURL = "https://example.com/team.yaml"
	const childURL = "https://example.com/child.yaml"
	n := newNet()
	n.add(rootURL, "profiles:\n  base:\n    extends: [c/x]\n    env:\n      A: one\nremotes:\n  c:\n    url: "+childURL+"\n")
	n.add(childURL, "profiles:\n  y:\n    env:\n      B: two\n")

	_, err := plan.Build("team", model.Record{URL: rootURL}, options(n, newMemStored()))
	if err == nil {
		t.Fatal("Build succeeded, want the dangling extends refusal")
	}
	want := `remote "team": profile "team/base" extends "team/c/x", which no profile in the pulled subtree defines; the file declares record "c", but no profile of it lands at that name`
	if err.Error() != want {
		t.Errorf("err = %q, want %q", err.Error(), want)
	}
	if apperr.CodeOf(err) != apperr.Remote {
		t.Errorf("code = %d, want Remote", apperr.CodeOf(err))
	}
}

// A gate refusal passes through with the remote class, and gate advisories land
// in Warnings.
func TestPlanGate(t *testing.T) {
	const rootURL = "https://example.com/a.yaml"
	n := newNet()
	n.add(rootURL, leafDoc)

	opts := options(n, newMemStored())
	opts.Gate = func([]byte, plan.GateOpts) ([]string, error) {
		return nil, errors.New(`remote "a": content refused`)
	}
	_, err := plan.Build("a", model.Record{URL: rootURL}, opts)
	if err == nil || err.Error() != `remote "a": content refused` {
		t.Fatalf("err = %v, want the gate refusal", err)
	}
	if apperr.CodeOf(err) != apperr.Remote {
		t.Errorf("code = %d, want Remote", apperr.CodeOf(err))
	}

	opts.Gate = func([]byte, plan.GateOpts) ([]string, error) {
		return []string{"advisory"}, nil
	}
	p, err := plan.Build("a", model.Record{URL: rootURL}, opts)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if !slices.Equal(p.Warnings, []string{"advisory"}) {
		t.Errorf("Warnings = %v, want [advisory]", p.Warnings)
	}
}

// An unpinned gist is fetched at the revision the head lookup reports, and the
// revision becomes the step's commit.
func TestPlanGistRevision(t *testing.T) {
	const rawURL = "https://gist.githubusercontent.com/owner/id/raw/enver.yaml"
	const pinnedURL = "https://gist.githubusercontent.com/owner/id/raw/0123456789abcdef0123456789abcdef01234567/enver.yaml"
	const rev = "0123456789abcdef0123456789abcdef01234567"
	n := newNet()
	n.add(pinnedURL, leafDoc)
	opts := options(n, newMemStored())
	opts.GistHead = func(raw string) (string, string) {
		if raw != rawURL {
			t.Errorf("GistHead(%q), want %q", raw, rawURL)
		}
		return pinnedURL, rev
	}

	p, err := plan.Build("presets", model.Record{URL: "gist:owner/id"}, opts)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(n.calls) != 1 || n.calls[0] != pinnedURL {
		t.Errorf("fetches = %v, want the pinned gist URL", n.calls)
	}
	if s := stepAt(t, p, "presets"); s.Commit != rev {
		t.Errorf("Commit = %q, want the head revision %q", s.Commit, rev)
	}
}

// spellingStored answers Spelling from an old-spelling map for the paths it
// names, so a case-only rename can be exercised on any filesystem.
type spellingStored struct {
	*memStored
	old map[string]string
}

func (s spellingStored) Spelling(path string) (bool, string) {
	if exact, old := s.memStored.Spelling(path); exact {
		return exact, old
	}
	if old, ok := s.old[path]; ok {
		return false, old
	}
	return false, ""
}

// A child whose sidecar names another source is re-pointed and fetched.
func TestPlanRepointChild(t *testing.T) {
	const rootURL = "https://example.com/a.yaml"
	const oldURL = "https://cdn.example.com/old.yaml"
	const newURL = "https://cdn.example.com/new.yaml"
	n := newNet()
	n.add(rootURL, rootOnlyTree(oldURL))
	n.add(oldURL, leafDoc)
	n.add(newURL, leafDoc)
	st := newMemStored()

	first, err := plan.Build("a", model.Record{URL: rootURL}, options(n, st))
	if err != nil {
		t.Fatalf("first Build: %v", err)
	}
	applyPlan(t, st, first)

	n.files[rootURL] = rootOnlyTree(newURL)
	n.calls = nil
	second, err := plan.Build("a", model.Record{URL: rootURL}, options(n, st))
	if err != nil {
		t.Fatalf("second Build: %v", err)
	}
	child := stepAt(t, second, "a/b")
	if child.Kind != plan.Fetch {
		t.Errorf("child kind = %v, want Fetch", child.Kind)
	}
	want := "re-pointed from https://cdn.example.com/old.yaml to https://cdn.example.com/new.yaml"
	if child.Change != want {
		t.Errorf("child change = %q, want %q", child.Change, want)
	}
	if len(n.calls) != 2 {
		t.Errorf("fetches = %v, want the root and the re-pointed child", n.calls)
	}
}

// A saved child under another spelling is a rename: fetched fresh, the old
// spelling carried for the write, and the old entry not also swept.
func TestPlanRenamedChild(t *testing.T) {
	const rootURL = "https://example.com/a.yaml"
	const childURL = "https://cdn.example.com/b.yaml"
	n := newNet()
	n.add(rootURL, rootOnlyTree(childURL))
	n.add(childURL, leafDoc)
	st := newMemStored()
	st.entries["a"] = memEntry{content: []byte(rootOnlyTree(childURL)), state: plan.State{URL: rootURL}, hasContent: true}
	st.entries["a/B"] = memEntry{content: []byte(leafDoc), state: plan.State{URL: childURL}, hasContent: true}
	ss := spellingStored{memStored: st, old: map[string]string{"a/b": "a/B"}}

	p, err := plan.Build("a", model.Record{URL: rootURL}, options(n, ss))
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	child := stepAt(t, p, "a/b")
	if child.Kind != plan.Fetch || child.Change != `renamed from "a/B"` || child.RenamedFrom != "a/B" {
		t.Errorf("child step = %+v, want a Fetch renamed from a/B", child)
	}
	for _, s := range p.Steps {
		if s.Kind == plan.Sweep {
			t.Errorf("the renamed-away spelling must not also be swept: %+v", s)
		}
	}
}

// A host some other saved record already named is not new.
func TestPlanKnownHostNotNew(t *testing.T) {
	const rootURL = "https://example.com/a.yaml"
	const childURL = "https://cdn.example.com/b.yaml"
	n := newNet()
	n.add(rootURL, rootOnlyTree(childURL))
	n.add(childURL, leafDoc)
	st := newMemStored()
	st.entries["other/old"] = memEntry{
		content:    []byte(leafDoc),
		state:      plan.State{URL: "https://cdn.example.com/old.yaml", Ref: "v1", Commit: "c"},
		hasContent: true,
	}

	p, err := plan.Build("a", model.Record{URL: rootURL}, options(n, st))
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if !slices.Equal(p.Hosts, []string{"cdn.example.com", "example.com"}) {
		t.Errorf("Hosts = %v, want both hosts", p.Hosts)
	}
	if len(p.NewHosts) != 0 {
		t.Errorf("NewHosts = %v, want empty: cdn.example.com is saved", p.NewHosts)
	}
}

type gateCall struct {
	record   string
	noPrefix bool
	existing map[string]bool
	allow    []string
}

// The gate sees each record's path, prefix mode, the names already taken and
// the top-level record's allow list; Build leaves the caller's names alone.
func TestPlanGateOpts(t *testing.T) {
	const rootURL = "https://example.com/team.yaml"
	const childURL = "https://example.com/child.yaml"
	n := newNet()
	n.add(rootURL, "profiles:\n  base:\n    env:\n      A: one\nremotes:\n  child:\n    url: "+childURL+"\n")
	n.add(childURL, "profiles:\n  p:\n    env:\n      K: v\n")
	existing := map[string]bool{"mine": true}
	var calls []gateCall
	opts := options(n, newMemStored())
	opts.Existing = existing
	opts.Gate = func(_ []byte, o plan.GateOpts) ([]string, error) {
		snapshot := map[string]bool{}
		for k, v := range o.Existing {
			snapshot[k] = v
		}
		calls = append(calls, gateCall{record: o.Record, noPrefix: o.NoPrefix, existing: snapshot, allow: slices.Clone(o.AllowKeys)})
		return nil, nil
	}
	rec := model.Record{URL: rootURL, NoPrefix: true, AllowKeys: []string{"PATH"}}

	if _, err := plan.Build("team", rec, opts); err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(calls) != 2 {
		t.Fatalf("gate calls = %+v, want root and child", calls)
	}
	root := calls[0]
	if root.record != "team" || !root.noPrefix || !slices.Equal(root.allow, []string{"PATH"}) {
		t.Errorf("root gate call = %+v", root)
	}
	if len(root.existing) != 1 || !root.existing["mine"] {
		t.Errorf("root gate existing = %v, want only mine", root.existing)
	}
	child := calls[1]
	if child.record != "team/child" || child.noPrefix || !slices.Equal(child.allow, []string{"PATH"}) {
		t.Errorf("child gate call = %+v", child)
	}
	if len(child.existing) != 2 || !child.existing["mine"] || !child.existing["base"] {
		t.Errorf("child gate existing = %v, want mine and base", child.existing)
	}
	if len(existing) != 1 || !existing["mine"] {
		t.Errorf("caller's Existing = %v, want it unchanged", existing)
	}
}

// A source first met through its kept copy and then fetched fresh is charged
// once, at the fetched size.
func TestPlanChargeReplacesKeptSize(t *testing.T) {
	const rootURL = "https://example.com/a.yaml"
	const sharedURL = "https://cdn.example.com/shared.yaml"
	const otherURL = "https://example.com/c.yaml"
	rootDoc := "profiles:\n  base:\n    env:\n      A: one\nremotes:\n  a:\n    url: " + sharedURL + "\n  b:\n    url: " + sharedURL + "\n  c:\n    url: " + otherURL + "\n"
	storedContent := "profiles:\n  p:\n    env:\n      K: v\n  q:\n    env:\n      Z: z\n  r:\n    env:\n      W: w\n"
	n := newNet()
	n.add(rootURL, rootDoc)
	n.add(sharedURL, leafDoc)
	n.add(otherURL, leafDoc)
	st := newMemStored()
	st.entries["a"] = memEntry{content: []byte(rootDoc), state: plan.State{URL: rootURL}, hasContent: true}
	st.entries["a/a"] = memEntry{content: []byte(storedContent), state: plan.State{URL: sharedURL, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(storedContent)))}, hasContent: true}

	opts := options(n, st)
	opts.Limits = plan.Limits{Bytes: len(rootDoc) + len(storedContent) + 2}
	p, err := plan.Build("a", model.Record{URL: rootURL}, opts)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if kept := stepAt(t, p, "a/a"); kept.Kind != plan.Keep {
		t.Errorf("step a/a kind = %v, want Keep", kept.Kind)
	}
	if fetched := stepAt(t, p, "a/b"); fetched.Kind != plan.Fetch {
		t.Errorf("step a/b kind = %v, want Fetch", fetched.Kind)
	}
	if fetched := stepAt(t, p, "a/c"); fetched.Kind != plan.Fetch {
		t.Errorf("step a/c kind = %v, want Fetch", fetched.Kind)
	}
}

// A nested record on a private address — spelled as an IP literal or as a name
// that resolves to one — is refused where the connection would be made, and
// the plan reports the refusal under the record's name as a policy refusal:
// the sentence follows the name and carries the refused address, and no
// connection was opened.
func TestPlanPrivateAddressRefusedAtConnection(t *testing.T) {
	const rootURL = "https://example.com/a.yaml"
	tests := []struct{ name, childURL string }{
		{"literal", "https://10.0.0.5/x.yaml"},
		{"name resolves to a private address", "https://internal.corp/x.yaml"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			n := newNet()
			n.add(rootURL, rootOnlyTree(tc.childURL))
			f := fetch.DefaultFetcher()
			f.Lookup = func(_ context.Context, host string) ([]netip.Addr, error) {
				if host == "internal.corp" {
					return []netip.Addr{netip.MustParseAddr("10.0.0.5")}, nil
				}
				return nil, fmt.Errorf("lookup %s: no such host", host)
			}
			var dials atomic.Int32
			f.Dial = func(context.Context, string, string) (net.Conn, error) {
				dials.Add(1)
				return nil, errors.New("dialed a refused address")
			}
			opts := options(n, newMemStored())
			opts.Fetch = func(url string, exact bool) ([]byte, error) {
				if url == tc.childURL {
					return f.Fetch(url, exact)
				}
				return n.fetch(url, exact)
			}
			_, err := plan.Build("a", model.Record{URL: rootURL}, opts)
			if err == nil {
				t.Fatal("Build succeeded, want the private address refusal")
			}
			if want := `remote "b" points at a private address (10.0.0.5); pass --allow-private`; err.Error() != want {
				t.Errorf("err = %q, want %q", err.Error(), want)
			}
			if apperr.CodeOf(err) != apperr.Remote {
				t.Errorf("code = %d, want Remote", apperr.CodeOf(err))
			}
			if got := dials.Load(); got != 0 {
				t.Errorf("dialer called %d times, want none", got)
			}
		})
	}
}

const pinSHA = "0123456789abcdef0123456789abcdef01234567"

func TestPlanMixedGitHubSources(t *testing.T) {
	t.Run("literal followed by pinned same endpoint", func(t *testing.T) {
		const root = "https://example.org/root"
		const url = "https://raw.githubusercontent.com/team/repo/" + pinSHA + "/enver.yaml"
		const doc = "remotes:\n  a: {url: " + url + ", ref: " + pinSHA + "}\n  b: {url: github:team/repo, ref: " + pinSHA + "}\n"
		o := plan.Options{Gate: admit, Fetch: func(u string, exact bool) ([]byte, error) {
			if u == root {
				return []byte(doc), nil
			}
			if u != url {
				t.Fatalf("unexpected URL %s", u)
			}
			if exact {
				return []byte(leafDoc), nil
			}
			return []byte("# redirected\n" + leafDoc), nil
		}}
		build := func() (plan.Plan, error) { return plan.Build("root", model.Record{URL: root}, o) }
		p, err := build()
		if err != nil {
			t.Fatal(err)
		}
		a, b := stepAt(t, p, "root/a"), stepAt(t, p, "root/b")
		if a.Commit != "" || b.Commit != pinSHA || string(a.Content) != "# redirected\n"+leafDoc || string(b.Content) != leafDoc {
			t.Fatal("literal response reused as pinned revision")
		}
		o.Limits.Records = 2
		if _, err := build(); err == nil || !strings.Contains(err.Error(), "limit") {
			t.Fatal("forms charged only once")
		}
	})
	const literal = "https://raw.githubusercontent.com/team/repo/stable/enver.yaml"
	const github = "github:team/repo"
	const sha = "1111111111111111111111111111111111111111"
	const root = "https://example.com/tree.yaml"
	for _, first := range []string{literal, github} {
		t.Run(first, func(t *testing.T) {
			second := github
			if first == github {
				second = literal
			}
			doc := fmt.Sprintf("remotes:\n  a:\n    url: %s\n    ref: stable\n  b:\n    url: %s\n    ref: stable\n", first, second)
			n := newNet()
			n.add(root, doc)
			n.add(literal, leafDoc)
			n.add(strings.Replace(literal, "stable", sha, 1), "# resolved\n"+leafDoc)
			opts := options(n, nil)
			build := func() (plan.Plan, error) { return plan.Build("root", model.Record{URL: root}, opts) }
			for _, msg := range []string{"ambiguous", "API failed"} {
				opts.ResolveGitHubRef = func(string, string, string) (source.RefKind, string, error) { return "", "", errors.New(msg) }
				if _, err := build(); err == nil || !strings.Contains(err.Error(), msg) {
					t.Errorf("missed %s: %v", msg, err)
				}
			}
			opts.ResolveGitHubRef = func(string, string, string) (source.RefKind, string, error) { return source.RefBranch, sha, nil }
			p, err := build()
			if err != nil {
				t.Fatal(err)
			}
			raw, resolved := stepAt(t, p, "root/a"), stepAt(t, p, "root/b")
			if first == github {
				raw, resolved = resolved, raw
			}
			if raw.RefKind != "" || raw.Commit != "" || string(raw.Content) != leafDoc {
				t.Error("literal source inherited GitHub resolution")
			}
			if resolved.RefKind != source.RefBranch || resolved.Commit != sha || string(resolved.Content) != "# resolved\n"+leafDoc {
				t.Error("GitHub source reused literal response")
			}
			for _, limits := range []plan.Limits{{Records: 2}, {Bytes: len(doc) + 2*len(leafDoc)}} {
				opts.Limits = limits
				if _, err := build(); err == nil || !strings.Contains(err.Error(), "limit") {
					t.Errorf("mixed sources charged once: %v", err)
				}
			}
		})
	}
}

func TestPlanSavedSourceForm(t *testing.T) {
	const literal = "https://raw.githubusercontent.com/team/repo/stable/enver.yaml"
	const github = "github:team/repo"
	root := model.Record{URL: "https://example.com/tree.yaml"}
	for _, first := range []string{literal, github} {
		t.Run(first, func(t *testing.T) {
			st := newMemStored()
			n := newNet()
			n.add(literal, leafDoc)
			n.add(strings.Replace(literal, "stable", pinSHA, 1), "# resolved\n"+leafDoc)
			opts := options(n, st)
			build := func(child string) (plan.Plan, error) {
				n.add(root.URL, rootOnlyTree(child)+"    ref: stable\n")
				return plan.Build("root", root, opts)
			}
			p, err := build(first)
			if err != nil {
				t.Fatal(err)
			}
			applyPlan(t, st, p)
			opts.ResolveGitHubRef = func(string, string, string) (source.RefKind, string, error) {
				t.Fatal("lookup for unchanged child")
				return "", "", nil
			}
			n.calls = nil
			p, err = build(first)
			if len(n.calls) != 1 || n.called(root.URL) != 1 {
				t.Fatal("download for unchanged child")
			}
			opts = options(n, st)
			if err != nil {
				t.Fatal(err)
			}
			if stepAt(t, p, "root/b").Kind != plan.Keep {
				t.Fatal("unchanged child refetched")
			}
			second := literal
			if first == literal {
				second = github
				for _, msg := range []string{"ambiguous", "API failed"} {
					opts.ResolveGitHubRef = func(string, string, string) (source.RefKind, string, error) { return "", "", errors.New(msg) }
					if _, err := build(second); err == nil || !strings.Contains(err.Error(), msg) {
						t.Errorf("missed %s: %v", msg, err)
					}
				}
				opts = options(n, st)
			}
			p, err = build(second)
			if err != nil {
				t.Fatal(err)
			}
			child := stepAt(t, p, "root/b")
			if !strings.Contains(child.Change, "[https]") || !strings.Contains(child.Change, "[github]") {
				t.Error("repoint summary hides form change")
			}
			if child.Kind != plan.Fetch {
				t.Fatal("kept child across source forms")
			}
			if second == literal && (child.Commit != "" || child.RefKind != "" || string(child.Content) != leafDoc) {
				t.Error("literal inherited GitHub snapshot")
			}
			if second == github && (child.Commit != pinSHA || child.RefKind != source.RefTag || string(child.Content) != "# resolved\n"+leafDoc) {
				t.Error("missing resolved snapshot")
			}
		})
	}
}

func TestPlanSavedSourceFormLegacyGist(t *testing.T) {
	const raw = "https://gist.githubusercontent.com/someone/abc123/raw/" + pinSHA + "/enver.yaml"
	const gist = "gist:someone/abc123"
	for _, tc := range []struct {
		name, target, oldCommit, wantCommit string
		exact                               bool
	}{
		{"literal to pinned", gist, "", pinSHA, true},
		{"pinned to literal", raw, pinSHA, "", false},
		{"old pinned needs exact download", gist, pinSHA, pinSHA, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := newMemStored()
			st.entries["root"] = memEntry{content: []byte(leafDoc), hasContent: true, state: plan.State{
				URL: raw, Ref: pinSHA, Commit: tc.oldCommit, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(leafDoc))),
			}}
			calls := 0
			o := plan.Options{Stored: st, Gate: admit, GistHead: func(string) (string, string) {
				t.Fatal("unexpected gist lookup")
				return "", ""
			}, Fetch: func(u string, exact bool) ([]byte, error) {
				calls++
				if u != raw || exact != tc.exact {
					t.Fatal("wrong endpoint or redirect policy")
				}
				return []byte("# fresh\n" + leafDoc), nil
			}}
			for _, want := range []plan.StepKind{plan.Fetch, plan.Keep} {
				p, err := plan.Build("root", model.Record{URL: tc.target, Ref: pinSHA}, o)
				if err != nil {
					t.Fatal(err)
				}
				s := stepAt(t, p, "root")
				if s.Kind != want || calls != 1 || s.Commit != tc.wantCommit || string(s.Content) != "# fresh\n"+leafDoc {
					t.Fatalf("expected one migration fetch then Keep, got %v after %d downloads", s.Kind, calls)
				}
				applyPlan(t, st, p)
			}
		})
	}
}

func TestPlanSavedSourceFormLegacyLiteralGistHost(t *testing.T) {
	for _, tc := range []struct {
		name, path, ref string
		want            plan.StepKind
	}{
		{"query", "someone/abc/raw/enver.yaml?version=1", "", plan.Keep},
		{"escaped owner", "some%20one/abc/raw/enver.yaml", "", plan.Keep},
		{"dot id", "someone/../raw/enver.yaml", "", plan.Keep},
		{"empty id", "someone//raw/enver.yaml", "", plan.Keep},
		{"pinned query", "someone/abc/raw/" + pinSHA + "/enver.yaml?version=1", pinSHA, plan.Keep},
		{"colon in filename", "someone/abc/raw/" + pinSHA + "/file:rev", pinSHA, plan.Keep},
		{"current gist", "someone/abc/raw/enver.yaml", "", plan.Fetch},
		{"pinned custom file", "someone/abc/raw/" + pinSHA + "/a+~_b.yaml", pinSHA, plan.Fetch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := "https://gist.githubusercontent.com/" + tc.path
			st := newMemStored()
			st.entries["root/b"] = memEntry{content: []byte(leafDoc), hasContent: true, state: plan.State{
				URL: raw, Ref: tc.ref, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(leafDoc))),
			}}
			root := model.Record{URL: "https://example.com/tree.yaml"}
			tree := rootOnlyTree(raw)
			if tc.ref != "" {
				tree += "    ref: " + tc.ref + "\n"
			}
			n := newNet()
			n.add(root.URL, tree)
			n.add(raw, leafDoc)
			p, err := plan.Build("root", root, options(n, st))
			if err != nil {
				t.Fatal(err)
			}
			wantCalls := 0
			if tc.want == plan.Fetch {
				wantCalls = 1
			}
			if got := stepAt(t, p, "root/b").Kind; got != tc.want || n.called(raw) != wantCalls {
				t.Fatalf("got %v with %d downloads, want %v with %d", got, n.called(raw), tc.want, wantCalls)
			}
		})
	}
}

func TestPlanMixedGitHubSourcesChain(t *testing.T) {
	const raw = "https://raw.githubusercontent.com/team/repo/stable/enver.yaml"
	const pinned = "https://raw.githubusercontent.com/team/repo/" + pinSHA + "/enver.yaml"
	for _, tc := range []struct {
		name, url, ref string
		loop           bool
	}{
		{"literal child", raw, "stable", false},
		{"same tag", "github:team/repo", "refs/tags/stable", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := newNet()
			n.add(pinned, rootOnlyTree(tc.url)+"    ref: "+tc.ref+"\n")
			n.add(raw, leafDoc)
			o := options(n, newMemStored())
			lookups := 0
			o.ResolveGitHubRef = func(_, _, ref string) (source.RefKind, string, error) {
				lookups++
				return source.RefTag, pinSHA, nil
			}
			p, err := plan.Build("root", model.Record{URL: "github:team/repo", Ref: "stable"}, o)
			if lookups != 1 || n.called(pinned) != 1 {
				t.Fatal("expected one resolution and one pinned download")
			}
			if tc.loop {
				if err == nil || !strings.Contains(err.Error(), `remote "root/b": its declaration tree loops back`) || len(n.calls) != 1 {
					t.Fatalf("expected loop at first repeated tag, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if child := stepAt(t, p, "root/b"); child.Commit != "" || string(child.Content) != leafDoc || n.called(raw) != 1 {
				t.Fatal("missing separate literal child")
			}
		})
	}
}

func TestPlanSavedSourceFormLegacyHEAD(t *testing.T) {
	const raw = "https://raw.githubusercontent.com/team/repo/HEAD/enver.yaml"
	root := model.Record{URL: "https://example.com/tree.yaml"}
	for _, tc := range []struct {
		name string
		kind source.RefKind
		keep bool
	}{
		{"unknown", "", false}, {"known GitHub", source.RefHead, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := newMemStored()
			st.entries["root/b"] = memEntry{content: []byte(leafDoc), hasContent: true, state: plan.State{URL: raw, Ref: "HEAD", RefKind: tc.kind, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(leafDoc)))}}
			n := newNet()
			n.add(root.URL, rootOnlyTree("github:team/repo")+"    ref: HEAD\n")
			n.add(strings.Replace(raw, "HEAD", pinSHA, 1), leafDoc)
			p, err := plan.Build("root", root, options(n, st))
			if err != nil {
				t.Fatal(err)
			}
			child := stepAt(t, p, "root/b")
			if tc.keep {
				if child.Kind != plan.Keep || len(n.calls) != 1 || n.called(root.URL) != 1 {
					t.Error("refetched known GitHub HEAD")
				}
			} else if child.Kind != plan.Fetch || child.Commit != pinSHA {
				t.Error("kept unknown HEAD")
			}
		})
	}
}

func TestPlanResolvedBudget(t *testing.T) {
	const literal = "https://raw.githubusercontent.com/team/repo/stable/enver.yaml"
	const siblings = "remotes:\n  a: {url: 'github:team/repo', ref: %s}\n  b: {url: 'github:team/repo', ref: %s}\n"
	doc := fmt.Sprintf(siblings, "stable", "stable")
	root := model.Record{URL: "https://example.com/tree.yaml"}
	for _, saved := range []string{"root/a", "root/b"} {
		t.Run("keep "+saved, func(t *testing.T) {
			for _, shrink := range []bool{false, true} {
				old, fresh := leafDoc, "# fresh\n"+leafDoc
				if shrink {
					old, fresh = fresh, old
				}
				st := newMemStored()
				st.entries[saved] = memEntry{content: []byte(old), hasContent: true, state: plan.State{URL: literal, Ref: "stable", RefKind: source.RefBranch, Commit: strings.Repeat("a", 40), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(old)))}}
				n := newNet()
				n.add(root.URL, doc)
				url := "https://raw.githubusercontent.com/team/repo/" + pinSHA + "/enver.yaml"
				n.add(url, fresh)
				o := options(n, st)
				o.ResolveGitHubRef = func(string, string, string) (source.RefKind, string, error) { return source.RefBranch, pinSHA, nil }
				o.Limits = plan.Limits{Records: 2, Bytes: len(doc) + len(fresh)}
				p, err := plan.Build("root", root, o)
				if err != nil {
					t.Fatal(err)
				}
				other := "root/a"
				if saved == other {
					other = "root/b"
				}
				kept, downloaded := stepAt(t, p, saved), stepAt(t, p, other)
				if kept.Kind != plan.Keep || kept.Commit != strings.Repeat("a", 40) || string(kept.Content) != old || downloaded.Commit != pinSHA || string(downloaded.Content) != fresh || n.called(url) != 1 {
					t.Fatal("wrong keep or download count")
				}
				o.Limits.Bytes--
				if _, err := plan.Build("root", root, o); err == nil || !strings.Contains(err.Error(), "limit") {
					t.Fatal("fresh size not charged")
				}
			}
		})
	}
	t.Run("policy before bare lookup", func(t *testing.T) {
		n := newNet()
		n.add(root.URL, doc)
		opts := options(n, newMemStored())
		opts.Policy = newHostPolicy{allowed: map[string]bool{"example.com": true}}
		opts.ResolveGitHubRef = func(string, string, string) (source.RefKind, string, error) {
			t.Fatal("lookup before policy")
			return "", "", nil
		}
		if _, err := plan.Build("root", root, opts); err == nil || !strings.Contains(err.Error(), "declares a new host raw.githubusercontent.com") || len(n.calls) != 1 {
			t.Fatal("expected denial before contacting GitHub")
		}
	})
	for _, tc := range []struct{ name, saved, body string }{
		{"saved first", "root/a", doc}, {"saved last", "root/b", doc},
		{"qualified first", "", fmt.Sprintf(siblings, "refs/heads/stable", "stable")},
		{"qualified last", "", fmt.Sprintf(siblings, "stable", "refs/heads/stable")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := newMemStored()
			if tc.saved != "" {
				st.entries[tc.saved] = memEntry{state: plan.State{URL: literal, Ref: "stable", RefKind: source.RefBranch, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(leafDoc)))}}
			}
			downloads, resolutions := 0, 0
			opts := plan.Options{Stored: st, Gate: admit, Limits: plan.Limits{Records: 2}, ResolveGitHubRef: func(_, _, ref string) (source.RefKind, string, error) {
				resolutions++
				return source.RefBranch, fmt.Sprintf("%040x", resolutions), nil
			}, Fetch: func(url string, exact bool) ([]byte, error) {
				if url == root.URL {
					return []byte(tc.body), nil
				}
				downloads++
				return []byte("# " + url + "\n" + leafDoc), nil
			}}
			build := func() (plan.Plan, error) { return plan.Build("root", root, opts) }
			p, err := build()
			if err != nil {
				t.Fatal(err)
			}
			if downloads != 1 {
				t.Fatal("duplicate body")
			}
			a, b := stepAt(t, p, "root/a"), stepAt(t, p, "root/b")
			if a.Commit != "0000000000000000000000000000000000000001" || a.Commit != b.Commit || !bytes.Equal(a.Content, b.Content) {
				t.Error("siblings did not share first revision")
			}
			opts.ResolveGitHubRef = func(_, _, ref string) (source.RefKind, string, error) {
				if ref == "refs/heads/stable" {
					return source.RefBranch, pinSHA, nil
				}
				return "", "", errors.New("ambiguous")
			}
			if _, err := build(); err == nil || !strings.Contains(err.Error(), "ambiguous") {
				t.Errorf("bare ref bypassed ambiguity: %v", err)
			}
		})
	}
	t.Run("distinct namespaces", func(t *testing.T) {
		smallBodies := true
		st := newMemStored()
		for path, kind := range map[string]source.RefKind{"root/a": source.RefBranch, "root/b": source.RefTag} {
			st.entries[path] = memEntry{state: plan.State{URL: literal, Ref: "stable", RefKind: kind, Commit: pinSHA}}
		}
		opts := plan.Options{Stored: st, Gate: admit, ResolveGitHubRef: func(_, _, ref string) (source.RefKind, string, error) {
			switch ref {
			case "refs/heads/stable":
				return source.RefBranch, pinSHA, nil
			case "refs/tags/stable":
				return source.RefTag, strings.Repeat("2", 40), nil
			}
			return "", "", errors.New("expected qualified ref")
		}, Fetch: func(url string, exact bool) ([]byte, error) {
			if url == root.URL {
				return []byte(doc), nil
			}
			if smallBodies {
				return []byte(leafDoc), nil
			}
			return []byte(leafDoc + "#" + strings.Repeat("x", (8<<20)-len(leafDoc)-1)), nil
		}}
		p, err := plan.Build("root", root, opts)
		if err != nil {
			t.Fatal(err)
		}
		if stepAt(t, p, "root/a").Commit != pinSHA || stepAt(t, p, "root/b").Commit != strings.Repeat("2", 40) {
			t.Fatal("branch and tag shared a download")
		}
		for _, limits := range []plan.Limits{{Records: 2}, {}} {
			smallBodies = limits.Records != 0
			opts.Limits = limits
			want := "16 MiB limit"
			if limits.Records != 0 {
				want = "2 record limit"
			}
			if _, err := plan.Build("root", root, opts); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("want %s, got %v", want, err)
			}
		}
	})
}

func TestPlanResolvedDownloads(t *testing.T) {
	const repo = "github:team/repo"
	const raw = "https://raw.githubusercontent.com/team/repo/"
	const pinned = raw + pinSHA + "/enver.yaml"
	const gist = "gist:team/abc"
	const g = "https://gist.githubusercontent.com/team/abc/raw/"
	for _, tc := range []struct {
		src, ref, url, commit string
		kind                  source.RefKind
		lookups               int
	}{
		{repo, "HEAD", pinned, pinSHA, source.RefHead, 1},
		{repo, pinSHA, pinned, pinSHA, source.RefCommit, 0},
		{repo, "refs/heads/main", pinned, pinSHA, source.RefBranch, 1},
		{repo, "refs/tags/main", pinned, pinSHA, source.RefTag, 1},
		{gist, "", g + pinSHA + "/enver.yaml", pinSHA, "", 1},
		{gist, pinSHA, g + pinSHA + "/enver.yaml", pinSHA, "", 0},
		{gist, "", g + "enver.yaml", "", "", 1},
		{pinned, pinSHA, pinned, "", "", 0},
	} {
		t.Run(tc.src+"@"+tc.ref, func(t *testing.T) {
			n := newNet()
			opts := options(n, nil)
			calls := 0
			opts.ResolveGitHubRef = func(owner, repo, ref string) (source.RefKind, string, error) {
				calls++
				if owner != "team" || repo != "repo" || ref != tc.ref {
					t.Fatal("wrong ref")
				}
				return tc.kind, pinSHA, nil
			}
			opts.GistHead = func(u string) (string, string) {
				calls++
				if u != g+"enver.yaml" {
					t.Fatal("wrong gist")
				}
				return tc.url, tc.commit
			}
			opts.Fetch = func(u string, exact bool) ([]byte, error) {
				if exact != (tc.commit != "") {
					t.Error("wrong redirect policy")
				}
				if u != tc.url {
					t.Errorf("got %s want %s", u, tc.url)
				}
				return []byte(leafDoc), nil
			}
			p, err := plan.Build("root", model.Record{URL: tc.src, Ref: tc.ref}, opts)
			if err != nil {
				t.Fatal(err)
			}
			s := p.Steps[0]
			if calls != tc.lookups || s.Commit != tc.commit || s.RefKind != tc.kind || s.Record.URL != tc.src || s.Record.Ref != tc.ref {
				t.Errorf("wrong resolution: lookups=%d kind=%s commit=%s", calls, s.RefKind, s.Commit)
			}
		})
	}
}

func TestPlanResolvedBudgetSharedURL(t *testing.T) {
	const root = "https://example.org/root"
	const url = "https://raw.githubusercontent.com/team/repo/" + pinSHA + "/enver.yaml"
	const doc = "remotes:\n  a: {url: github:team/repo, ref: refs/heads/stable}\n  b: {url: github:team/repo, ref: refs/tags/stable}\n"
	n := newNet()
	n.add(root, doc)
	n.add(url, leafDoc)
	o := options(n, nil)
	o.ResolveGitHubRef = func(_, _, ref string) (source.RefKind, string, error) {
		if ref == "refs/heads/stable" {
			return source.RefBranch, pinSHA, nil
		}
		return source.RefTag, pinSHA, nil
	}
	build := func() error { _, err := plan.Build("root", model.Record{URL: root}, o); return err }
	if err := build(); err != nil {
		t.Fatal(err)
	}
	if n.called(url) != 1 {
		t.Error("same exact URL downloaded twice")
	}
	for _, limit := range []plan.Limits{{Records: 2}, {Bytes: len(doc) + 2*len(leafDoc) - 1}} {
		o.Limits = limit
		if err := build(); err == nil || !strings.Contains(err.Error(), "limit") {
			t.Error("shared download erased a charge")
		}
	}
}
