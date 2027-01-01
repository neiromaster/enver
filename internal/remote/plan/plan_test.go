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

type fetchKey struct{ url, ref string }

type fakeNet struct {
	files   map[fetchKey]string
	commits map[fetchKey]string
	calls   []fetchKey
}

func newNet() *fakeNet {
	return &fakeNet{files: map[fetchKey]string{}, commits: map[fetchKey]string{}}
}

func (n *fakeNet) add(url, ref, content, commit string) {
	n.files[fetchKey{url, ref}] = content
	n.commits[fetchKey{url, ref}] = commit
}

func (n *fakeNet) fetch(url, ref string) ([]byte, string, error) {
	n.calls = append(n.calls, fetchKey{url, ref})
	content, ok := n.files[fetchKey{url, ref}]
	if !ok {
		return nil, "", fmt.Errorf("unexpected fetch of %s@%s", url, ref)
	}
	return []byte(content), n.commits[fetchKey{url, ref}], nil
}

func (n *fakeNet) called(url string) int {
	count := 0
	for _, c := range n.calls {
		if c.url == url {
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
				state:      plan.State{RefKind: s.RefKind, URL: u, Ref: ref, Commit: s.Commit, SHA256: fmt.Sprintf("%x", sha256.Sum256(s.Content))},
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
	return plan.Options{Stored: st, Fetch: n.fetch, Gate: admit, ResolveGitHubRef: func(string, string, string) (source.RefKind, string, error) { return source.RefTag, pinSHA, nil }}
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
	n.add(rootURL, "", "profiles:\n  base:\n    env:\n      A: one\n", "abc123")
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
	if s.Commit != "abc123" {
		t.Errorf("Commit = %q, want abc123", s.Commit)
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
	n.add(rootURL, "", rootDoc, "root-commit")
	n.add(sharedURL, "", leafDoc, "shared-commit")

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
	if one.Commit != "shared-commit" || two.Commit != "shared-commit" {
		t.Errorf("commits = %q, %q, want shared-commit", one.Commit, two.Commit)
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
		n.add(fmt.Sprintf("https://example.com/c%02d.yaml", i), "", leafDoc, "")
	}
	n.add(rootURL, "", doc.String(), "")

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
	n.add(rootURL, "", rootDoc, "")
	for _, c := range []string{"x", "y", "z"} {
		n.add("https://example.com/"+c+".yaml", "", big, "")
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
		n.add("https://example.com/"+name+".yaml", "", doc, "")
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
	n.add(aURL, "", "profiles:\n  p:\n    env:\n      K: v\nremotes:\n  b:\n    url: "+bURL+"\n", "")
	n.add(bURL, "", "profiles:\n  q:\n    env:\n      K: v\nremotes:\n  a:\n    url: "+aURL+"\n", "")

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
		n.add(rootURL, "", rootOnlyTree(childURL), "")
		n.add(childURL, "", leafDoc, "")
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
	n.add(rootURL, "", rootOnlyTree(childURL), "")
	n.add(childURL, "", leafDoc, "")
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
	n.add(rootURL, "", rootOnlyTree(childURL), "root-commit")
	n.add(childURL, "", leafDoc, "child-commit")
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
	if len(n.calls) != 1 || n.calls[0].url != rootURL {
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
	if child.Commit != "child-commit" {
		t.Errorf("child commit = %q, want child-commit", child.Commit)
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
	n.add(rootURL, "", withC, "")
	n.add(bURL, "", leafDoc, "")
	n.add(cURL, "", leafDoc, "")
	st := newMemStored()

	first, err := plan.Build("a", model.Record{URL: rootURL}, options(n, st))
	if err != nil {
		t.Fatalf("first Build: %v", err)
	}
	applyPlan(t, st, first)

	n.files[fetchKey{rootURL, ""}] = withoutC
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
	if len(n.calls) != 1 || n.calls[0].url != rootURL {
		t.Errorf("second build fetched %v, want only the root", n.calls)
	}
}

// R-12: a record pinned to a tag and unchanged is kept whole, network untouched.
func TestPlanPinnedTreeKeepsEverything(t *testing.T) {
	const rootURL = "https://raw.githubusercontent.com/owner/repo/" + pinSHA + "/enver.yaml"
	const childURL = "https://cdn.example.com/c.yaml"
	rootRec := model.Record{URL: "github:owner/repo", Ref: "v1.2.0"}
	n := newNet()
	n.add(rootURL, pinSHA, rootOnlyTree(childURL), pinSHA)
	n.add(childURL, "", leafDoc, "commit-child")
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
	if child.Commit != "commit-child" || !bytes.Equal(child.Content, []byte(leafDoc)) {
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
	n.add(rootURL, "", "profiles:\n  base:\n    env:\n      A: one\nremotes:\n  child:\n    url: "+childURL+"\n    no_prefix: true\n", "")
	n.add(childURL, "", "profiles:\n  base:\n    env:\n      B: two\n", "")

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
	n.add(rootURL, "", "profiles:\n  base:\n    extends: [c/x]\n    env:\n      A: one\nremotes:\n  c:\n    url: "+childURL+"\n", "")
	n.add(childURL, "", "profiles:\n  y:\n    env:\n      B: two\n", "")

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
	n.add(rootURL, "", leafDoc, "")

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
	n.add(pinnedURL, "", leafDoc, "")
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
	if len(n.calls) != 1 || n.calls[0].url != pinnedURL {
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
	n.add(rootURL, "", rootOnlyTree(oldURL), "")
	n.add(oldURL, "", leafDoc, "old-commit")
	n.add(newURL, "", leafDoc, "new-commit")
	st := newMemStored()

	first, err := plan.Build("a", model.Record{URL: rootURL}, options(n, st))
	if err != nil {
		t.Fatalf("first Build: %v", err)
	}
	applyPlan(t, st, first)

	n.files[fetchKey{rootURL, ""}] = rootOnlyTree(newURL)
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
	n.add(rootURL, "", rootOnlyTree(childURL), "")
	n.add(childURL, "", leafDoc, "child-commit")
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
	n.add(rootURL, "", rootOnlyTree(childURL), "")
	n.add(childURL, "", leafDoc, "child-commit")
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
	n.add(rootURL, "", "profiles:\n  base:\n    env:\n      A: one\nremotes:\n  child:\n    url: "+childURL+"\n", "")
	n.add(childURL, "", "profiles:\n  p:\n    env:\n      K: v\n", "")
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
	n.add(rootURL, "", rootDoc, "")
	n.add(sharedURL, "", leafDoc, "shared-commit")
	n.add(otherURL, "", leafDoc, "other-commit")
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
			n.add(rootURL, "", rootOnlyTree(tc.childURL), "")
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
			opts.Fetch = func(url, ref string) ([]byte, string, error) {
				if url == tc.childURL {
					return f.Fetch(url, ref)
				}
				return n.fetch(url, ref)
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
			n.add(root, "", doc, "")
			n.add(literal, "stable", leafDoc, "")
			n.add(strings.Replace(literal, "stable", sha, 1), sha, "# resolved\n"+leafDoc, sha)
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
