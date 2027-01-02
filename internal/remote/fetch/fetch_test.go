package fetch

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/remote/plan"
	"github.com/neiromaster/enver/internal/remote/source"
)

const testConfigBody = "profiles:\n  llm:\n    env:\n      HOST: localhost\n"

// newTLSServer starts an https server Fetch can reach and trusts its
// certificate. Every Fetch test server is TLS because Fetch refuses plain http.
// The server listens on loopback, which the fetcher refuses unless AllowPrivate:
// the helper allows it, and the policy tests build their fetchers without it.
func newTLSServer(t *testing.T, f *Fetcher, handler http.Handler) *httptest.Server {
	t.Helper()
	srv := httptest.NewTLSServer(handler)
	t.Cleanup(srv.Close)
	f.Transport = srv.Client().Transport
	f.AllowPrivate = true
	return srv
}

const rawOrigin = "https://raw.githubusercontent.com"

// Revision metadata now comes from planning, never from the body transport.
func plannedSource(f Fetcher, raw, ref string) ([]byte, string, error) {
	p, err := plan.Build("test", model.Record{URL: raw, Ref: ref}, plan.Options{
		ResolveGitHubRef: f.ResolveGitHubRef,
		Fetch: func(u string, exact bool) ([]byte, error) {
			if f.APIOrigin != source.GitHubAPI {
				u = strings.Replace(u, rawOrigin, f.APIOrigin, 1)
			}
			return f.Fetch(u, exact)
		},
		Gate: func([]byte, plan.GateOpts) ([]string, error) { return nil, nil },
	})
	if err != nil {
		return nil, "", err
	}
	return p.Steps[0].Content, p.Steps[0].Commit, nil
}

func pointGitHubAPIAt(t *testing.T, f *Fetcher, origin string) {
	t.Helper()
	f.APIOrigin = origin
}

func TestFetchOK(t *testing.T) {
	t.Parallel()
	f := DefaultFetcher()
	srv := newTLSServer(t, &f, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.RequestURI(); got != "/configs/enver.yaml" {
			t.Errorf("Fetch requested %q, want the source URL untouched with no ref appended", got)
		}
		_, _ = fmt.Fprint(w, testConfigBody)
	}))
	body, err := f.Fetch(srv.URL+"/configs/enver.yaml", false)
	if err != nil {
		t.Fatalf("Fetch err = %v", err)
	}
	if string(body) != testConfigBody {
		t.Fatalf("Fetch body = %q, want %q", body, testConfigBody)
	}
}

func TestFetchSameHostRedirect(t *testing.T) {
	t.Parallel()
	f := DefaultFetcher()
	mux := http.NewServeMux()
	mux.HandleFunc("/old.yaml", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/new.yaml", http.StatusMovedPermanently)
	})
	mux.HandleFunc("/new.yaml", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, testConfigBody)
	})
	srv := newTLSServer(t, &f, mux)
	body, err := f.Fetch(srv.URL+"/old.yaml", false)
	if err != nil {
		t.Fatalf("Fetch err = %v", err)
	}
	if string(body) != testConfigBody {
		t.Fatalf("Fetch body = %q, want the redirect target's %q", body, testConfigBody)
	}
}

func TestFetchCrossHostRedirect(t *testing.T) {
	t.Parallel()
	f := DefaultFetcher()
	var reached atomic.Bool
	elsewhere := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Store(true)
		_, _ = fmt.Fprint(w, testConfigBody)
	}))
	t.Cleanup(elsewhere.Close)
	srv := newTLSServer(t, &f, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+"/c.yaml", http.StatusFound)
	}))
	_, err := f.Fetch(srv.URL+"/c.yaml", false)
	if !errors.Is(err, ErrCrossHostRedirect) {
		t.Fatalf("Fetch err = %v, want ErrCrossHostRedirect", err)
	}
	if !strings.Contains(err.Error(), elsewhere.URL) {
		t.Fatalf("Fetch err = %v, want it to carry the refused URL %q", err, elsewhere.URL)
	}
	if reached.Load() {
		t.Fatal("Fetch contacted the host it refused")
	}
}

func TestFetchHTTPDowngrade(t *testing.T) {
	t.Parallel()
	f := DefaultFetcher()
	srv := newTLSServer(t, &f, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "http://"+r.Host+"/c.yaml")
		w.WriteHeader(http.StatusFound)
	}))
	_, err := f.Fetch(srv.URL+"/c.yaml", false)
	if !errors.Is(err, ErrDowngrade) {
		t.Fatalf("Fetch err = %v, want ErrDowngrade", err)
	}
}

func TestFetchRefusesPlainHTTP(t *testing.T) {
	t.Parallel()
	f := DefaultFetcher()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("Fetch requested an http source")
	}))
	t.Cleanup(srv.Close)
	_, err := f.Fetch(srv.URL+"/c.yaml", false)
	if err == nil || !strings.Contains(err.Error(), "https") {
		t.Fatalf("Fetch err = %v, want a refusal naming https", err)
	}
}

func TestFetchTooLarge(t *testing.T) {
	t.Parallel()
	f := DefaultFetcher()
	srv := newTLSServer(t, &f, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chunk := bytes.Repeat([]byte("x"), 64<<10)
		for written := 0; written <= maxBodyBytes; written += len(chunk) {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	}))
	_, err := f.Fetch(srv.URL+"/big.yaml", false)
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("Fetch err = %v, want ErrTooLarge", err)
	}
}

func TestFetchSizeCapBoundary(t *testing.T) {
	t.Parallel()
	f := DefaultFetcher()
	tests := []struct {
		name    string
		size    int
		wantErr error
	}{
		{name: "at the cap", size: maxBodyBytes},
		{name: "one byte over the cap", size: maxBodyBytes + 1, wantErr: ErrTooLarge},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			payload := bytes.Repeat([]byte("x"), tc.size)
			srv := newTLSServer(t, &f, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write(payload)
			}))
			body, err := f.Fetch(srv.URL+"/c.yaml", false)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("Fetch err = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Fetch err = %v, want a %d-byte body fetched", err, tc.size)
			}
			if len(body) != tc.size {
				t.Fatalf("Fetch body = %d bytes, want %d", len(body), tc.size)
			}
		})
	}
}

func TestFetchFileSizeBoundary(t *testing.T) {
	t.Parallel()
	const limit = 8 << 20
	f := DefaultFetcher()
	dir := t.TempDir()
	payload := bytes.Repeat([]byte("x"), limit+1)
	for _, tc := range []struct {
		name string
		size int
	}{
		{"at the cap", limit},
		{"one byte over the cap", limit + 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, tc.name+".yaml")
			want := payload[:tc.size]
			if err := os.WriteFile(path, want, 0o600); err != nil {
				t.Fatal(err)
			}
			body, err := f.Fetch(source.FileSource(path), false)
			if tc.size > limit {
				if !errors.Is(err, ErrTooLarge) {
					t.Fatalf("Fetch err = %v, want ErrTooLarge", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Fetch at the cap: %v", err)
			}
			if !bytes.Equal(body, want) {
				t.Fatalf("Fetch returned different content (%d bytes, want the original %d bytes)", len(body), len(want))
			}
		})
	}
}

func TestFetchResolvesCommit(t *testing.T) {
	t.Parallel()
	f := DefaultFetcher()
	const sha = "0123456789abcdef0123456789abcdef01234567"
	mux := http.NewServeMux()
	mux.HandleFunc("/u/r/"+sha+"/enver.yaml", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, testConfigBody)
	})
	mux.HandleFunc("/repos/u/r/commits/HEAD", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `{"sha":%q}`, sha)
	})
	srv := newTLSServer(t, &f, mux)
	pointGitHubAPIAt(t, &f, srv.URL)
	body, commit, err := plannedSource(f, "github:u/r/enver.yaml", "HEAD")
	if err != nil {
		t.Fatalf("Fetch err = %v", err)
	}
	if string(body) != testConfigBody {
		t.Fatalf("Fetch body = %q, want %q", body, testConfigBody)
	}
	if commit != sha {
		t.Fatalf("Fetch commit = %q, want %q", commit, sha)
	}
}

func TestFetchCommitLookupFailure(t *testing.T) {
	t.Parallel()
	f := DefaultFetcher()
	mux := http.NewServeMux()
	mux.HandleFunc("/u/r/HEAD/enver.yaml", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, testConfigBody)
	})
	mux.HandleFunc("/repos/u/r/commits/HEAD", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "rate limited", http.StatusForbidden)
	})
	srv := newTLSServer(t, &f, mux)
	pointGitHubAPIAt(t, &f, srv.URL)
	body, commit, err := plannedSource(f, "github:u/r/enver.yaml", "HEAD")
	// Explicit HEAD must not silently replace a verified snapshot with floating bytes.
	if err == nil || body != nil || commit != "" {
		t.Fatal("failed HEAD lookup did not stop the fetch")
	}
}

func TestFetchCommitLookupRefusesDowngrade(t *testing.T) {
	t.Parallel()
	f := DefaultFetcher()
	const sha = "0123456789abcdef0123456789abcdef01234567"
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `{"sha":%q}`, sha)
	}))
	t.Cleanup(plain.Close)
	mux := http.NewServeMux()
	mux.HandleFunc("/u/r/HEAD/enver.yaml", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, testConfigBody)
	})
	mux.HandleFunc("/repos/u/r/commits/HEAD", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", plain.URL+"/repos/u/r/commits/HEAD")
		w.WriteHeader(http.StatusFound)
	})
	srv := newTLSServer(t, &f, mux)
	pointGitHubAPIAt(t, &f, srv.URL)
	body, commit, err := plannedSource(f, "github:u/r/enver.yaml", "HEAD")
	// Explicit HEAD must not silently replace a verified snapshot with floating bytes.
	if err == nil || body != nil || commit != "" {
		t.Fatal("failed HEAD lookup did not stop the fetch")
	}
}

func TestFetchNoCommitResolution(t *testing.T) {
	t.Parallel()
	f := DefaultFetcher()
	tests := []struct {
		name string
		ref  string
		path string
	}{
		{name: "empty ref", ref: "", path: "/u/r/HEAD/enver.yaml"},
		{name: "pinned ref", ref: "v2", path: "/u/r/v2/enver.yaml"},
		{name: "ref disagrees with the URL", ref: "HEAD", path: "/u/r/v2/enver.yaml"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var lookups atomic.Int32
			mux := http.NewServeMux()
			mux.HandleFunc(tc.path, func(w http.ResponseWriter, r *http.Request) {
				_, _ = fmt.Fprint(w, testConfigBody)
			})
			mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
				lookups.Add(1)
				http.NotFound(w, r)
			})
			srv := newTLSServer(t, &f, mux)
			pointGitHubAPIAt(t, &f, srv.URL)
			body, commit, err := plannedSource(f, rawOrigin+tc.path, tc.ref)
			if commit != "" {
				t.Fatal("literal source claimed a revision")
			}
			if err != nil {
				t.Fatalf("Fetch err = %v", err)
			}
			if string(body) != testConfigBody {
				t.Fatalf("Fetch body = %q, want %q", body, testConfigBody)
			}
			if got := lookups.Load(); got != 0 {
				t.Fatalf("Fetch made %d commit lookups for ref %q, want none", got, tc.ref)
			}
		})
	}
}

// A failed fetch states the fact alone: the URL and the status. What to look
// at is its next step. A 404 carries the three questions that cover where a
// missing file usually hides; a 404 on the raw file of an unpinned gist
// carries the likelier one, since the file segment is the part a user guesses.
// Any other status describes itself and has no step.
func TestFetchGistNotFoundHint(t *testing.T) {
	t.Parallel()
	f := DefaultFetcher()
	const revision = "0123456789abcdef0123456789abcdef01234567"
	const questions = "is the repository private, is the file named something else (github:owner/repo/<path>), does the ref exist?"
	tests := []struct {
		name      string
		path      string
		status    int
		pointGist bool
		wantStep  string
	}{
		{
			name:      "an unpinned gist raw 404 names the gist form",
			path:      "/someone/abc123/raw/enver.yaml",
			status:    http.StatusNotFound,
			pointGist: true,
			wantStep:  "the gist may name its file differently: gist:someone/abc123/<file> selects it",
		},
		{
			name:      "a pinned raw 404 carries the three questions",
			path:      "/someone/abc123/raw/" + revision + "/enver.yaml",
			status:    http.StatusNotFound,
			pointGist: true,
			wantStep:  questions,
		},
		{
			name:      "a 404 on another host carries the three questions",
			path:      "/someone/abc123/raw/enver.yaml",
			status:    http.StatusNotFound,
			pointGist: false,
			wantStep:  questions,
		},
		{
			name:      "another status on the gist origin has no step",
			path:      "/someone/abc123/raw/enver.yaml",
			status:    http.StatusInternalServerError,
			pointGist: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := newTLSServer(t, &f, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "refused", tc.status)
			}))
			if tc.pointGist {
				pointGistAt(t, &f, srv.URL)
			}
			_, err := f.Fetch(srv.URL+tc.path, false)
			fact := fmt.Sprintf("fetch %s: %d %s", srv.URL+tc.path, tc.status, http.StatusText(tc.status))
			if err == nil || err.Error() != fact {
				t.Fatalf("Fetch err = %v, want the fact %q", err, fact)
			}
			step, has := apperr.HintOf(err)
			if has != (tc.wantStep != "") || step.Text != tc.wantStep {
				t.Fatalf("next step = %+v (found %v), want %q", step, has, tc.wantStep)
			}
		})
	}
}

func TestFetchHEADOutsideGitHub(t *testing.T) {
	t.Parallel()
	f := DefaultFetcher()
	var lookups atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/u/r/HEAD/enver.yaml", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, testConfigBody)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		lookups.Add(1)
		http.NotFound(w, r)
	})
	srv := newTLSServer(t, &f, mux)
	pointGitHubAPIAt(t, &f, srv.URL)
	body, commit, err := plannedSource(f, srv.URL+"/u/r/HEAD/enver.yaml", "HEAD")
	if commit != "" {
		t.Fatal("non-GitHub source claimed a revision")
	}
	if err != nil {
		t.Fatalf("Fetch err = %v", err)
	}
	if string(body) != testConfigBody {
		t.Fatalf("Fetch body = %q, want %q", body, testConfigBody)
	}
	if got := lookups.Load(); got != 0 {
		t.Fatalf("Fetch made %d commit lookups for a non-GitHub host, want none", got)
	}
}

type refTransport func(*http.Request) (*http.Response, error)

func (fn refTransport) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }
func TestResolveGitHubRef(t *testing.T) {
	const tagSHA = "1111111111111111111111111111111111111111"
	const sha = "abcdeabcdeabcdeabcdeabcdeabcdeabcdeabcde"
	for _, tc := range []struct {
		name, ref, kind string
		heads, tags     int
	}{
		{"branch", "release/next", "branch", 200, 404},
		{"tag", "stable", "tag", 404, 200},
		{"ambiguous", "stable", "", 200, 200},
		{"missing", "stable", "", 404, 404},
		{"partial", "stable", "", 200, 403},
		{"other partial", "stable", "", 500, 200},
		{"qualified branch", "refs/heads/stable", "branch", 200, 0},
		{"qualified tag", "refs/tags/stable", "tag", 0, 200},
		{"bad sha", "stable", "", 200, 404},
		{"wrong name", "stable", "", 200, 404},
		{"annotated", "stable", "tag", 404, 200},
		{"annotated missing", "stable", "", 404, 200},
		{"annotated wrong", "stable", "", 404, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := DefaultFetcher()
			seen := map[string]int{}
			f.Transport = refTransport(func(r *http.Request) (*http.Response, error) {
				path := strings.TrimPrefix(r.URL.Path, "/repos/team/repo/git/ref/")
				seen[path]++
				code := 0
				name := strings.TrimPrefix(strings.TrimPrefix(tc.ref, "refs/tags/"), "refs/heads/")
				switch path {
				case "heads/" + name:
					code = tc.heads
				case "tags/" + name:
					code = tc.tags
				case "/repos/team/repo/git/tags/" + tagSHA:
					code = 200
				}
				if code == 0 {
					t.Fatal("unexpected lookup")
				}
				kind, commit := "commit", sha
				if tc.name == "bad sha" {
					commit = "invalid"
				}
				if tc.name == "wrong name" {
					path += "/suffix"
				}
				if strings.HasPrefix(tc.name, "annotated") && strings.HasPrefix(path, "tags/") {
					kind, commit = "tag", tagSHA
				}
				body := fmt.Sprintf(`{"ref":"refs/%s","object":{"type":"%s","sha":"%s"}}`, path, kind, commit)
				if code == 200 && strings.Contains(path, "/git/tags/") && tc.name != "annotated missing" {
					id := tagSHA
					if tc.name == "annotated wrong" {
						id = sha
					}
					body = fmt.Sprintf(`{"sha":"%s","object":{"type":"commit","sha":"%s"}}`, id, sha)
				}
				return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			kind, got, err := f.ResolveGitHubRef("team", "repo", tc.ref)
			if tc.kind == "" {
				if err == nil {
					t.Fatal("unsafe resolution")
				}
				return
			}
			if err != nil || string(kind) != tc.kind || got != sha {
				t.Fatalf("unexpected resolution: %v", err)
			}
			if tc.name == "annotated" && seen["/repos/team/repo/git/tags/"+tagSHA] != 1 {
				t.Fatal("annotated tag not peeled")
			}
		})
	}
}

func TestFetchBindsBodyToRevision(t *testing.T) {
	const a = "1111111111111111111111111111111111111111"
	const b = "2222222222222222222222222222222222222222"
	bySHA := map[string][]byte{a: []byte("# first\n" + testConfigBody), b: []byte("# second\n" + testConfigBody)}
	for _, tc := range []struct {
		name, ref, reply string
		rawStatus        int
		wantErr          bool
	}{
		{"moving", "HEAD", `{"sha":"` + a + `"}`, 200, false},
		{"fixed", a, "", 200, false},
		{"missing revision", "HEAD", `{"sha":"` + a + `"}`, 404, true},
		{"invalid sha", "HEAD", `{"sha":"bad"}`, 200, true},
		{"broken response", "HEAD", `{"sha":"` + a + `"}x`, 200, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := DefaultFetcher()
			var calls []string
			f.Transport = refTransport(func(r *http.Request) (*http.Response, error) {
				tip := a
				if len(calls) > 0 {
					tip = b
				}
				calls = append(calls, r.URL.String())
				status, body := 200, tc.reply
				switch r.URL.String() {
				case f.APIOrigin + "/repos/u/r/commits/HEAD":
					body = strings.Replace(body, a, tip, 1)
				case rawOrigin + "/u/r/HEAD/sub/enver.yaml":
					body = string(bySHA[tip])
				case rawOrigin + "/u/r/" + a + "/sub/enver.yaml":
					body = string(bySHA[a])
					status = tc.rawStatus
				default:
					t.Fatal("unexpected request")
				}
				return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			body, commit, err := plannedSource(f, "github:u/r/sub/enver.yaml", tc.ref)
			if tc.wantErr {
				if err == nil || commit != "" || body != nil {
					t.Fatal("failed revision lookup or download returned a result")
				}
				return
			}
			if err != nil || commit != a || !bytes.Equal(body, bySHA[commit]) {
				t.Fatal("revision and body differ")
			}
			want := rawOrigin + "/u/r/" + a + "/sub/enver.yaml"
			if tc.ref == "HEAD" {
				want = f.APIOrigin + "/repos/u/r/commits/HEAD " + want
			}
			if strings.Join(calls, " ") != want {
				t.Fatal("wrong request sequence")
			}
		})
	}
}

func TestFetchRevisionRedirect(t *testing.T) {
	t.Parallel()
	const sha = "1111111111111111111111111111111111111111"
	f := DefaultFetcher()
	mux := http.NewServeMux()
	mux.HandleFunc("/u/r/"+sha+"/enver.yaml", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/u/r/HEAD/enver.yaml", http.StatusFound)
	})
	mux.HandleFunc("/u/r/HEAD/enver.yaml", func(w http.ResponseWriter, r *http.Request) { _, _ = fmt.Fprint(w, testConfigBody) })
	srv := newTLSServer(t, &f, mux)
	pointGitHubAPIAt(t, &f, srv.URL)
	if body, err := f.Fetch(srv.URL+"/u/r/"+sha+"/enver.yaml", true); err == nil || body != nil {
		t.Fatal("redirected bytes claimed original revision")
	}
}

func TestRevisionEndpointRedirect(t *testing.T) {
	const sha = "1111111111111111111111111111111111111111"
	for _, tc := range []struct{ name, location string }{
		{"head", "/repos/u/r/commits/other"},
		{"tag", "/repos/u/other/git/ref/tags/v1"},
		{"list", "/repos/u/other/tags"},
		{"raw", "/u/r/HEAD/enver.yaml"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := DefaultFetcher()
			calls := 0
			f.Transport = refTransport(func(*http.Request) (*http.Response, error) {
				calls++
				if calls == 1 {
					return &http.Response{StatusCode: 302, Header: http.Header{"Location": {tc.location}}, Body: http.NoBody}, nil
				}
				body := `{"sha":"` + sha + `"}`
				if tc.name == "tag" {
					body = `{"ref":"refs/tags/v1","object":{"type":"commit","sha":"` + sha + `"}}`
				}
				if tc.name == "list" {
					body = `[{"name":"v1"}]`
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			switch tc.name {
			case "head":
				if f.HeadCommit("u", "r") != "" {
					t.Error("accepted redirected HEAD")
				}
			case "tag":
				if _, _, err := f.ResolveGitHubRef("u", "r", "refs/tags/v1"); err == nil {
					t.Error("accepted redirected tag")
				}
			case "list":
				if _, ok := f.Tags("u", "r"); ok {
					t.Error("accepted redirected list")
				}
			case "raw":
				if b, err := f.Fetch(rawOrigin+"/u/r/"+sha+"/enver.yaml", true); err == nil || b != nil {
					t.Error("accepted redirected bytes")
				}
			}
			if calls != 1 {
				t.Error("followed redirect to a different endpoint")
			}
		})
	}
}

func TestFetchResolvedRedirect(t *testing.T) {
	for _, target := range []string{"/other", "/config?changed"} {
		t.Run(target, func(t *testing.T) {
			f := DefaultFetcher()
			srv := newTLSServer(t, &f, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.RequestURI() == "/config" {
					http.Redirect(w, r, target, http.StatusFound)
					return
				}
				_, _ = fmt.Fprint(w, testConfigBody)
			}))
			if _, err := f.Fetch(srv.URL+"/config", false); err != nil {
				t.Fatal(err)
			}
			if _, err := f.Fetch(srv.URL+"/config", true); err == nil {
				t.Fatal("pinned endpoint changed")
			}
		})
	}
}
