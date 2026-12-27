package fetch

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"
)

// Tags lists every page of a repository's tags, one page after another until a
// short page ends the list.
func TestFetcherTags(t *testing.T) {
	t.Parallel()
	f := DefaultFetcher()
	var calls atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/team/presets/tags", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if got := r.URL.Query().Get("per_page"); got != strconv.Itoa(tagsPerPage) {
			t.Errorf("per_page = %q, want %d", got, tagsPerPage)
		}
		page, err := strconv.Atoi(r.URL.Query().Get("page"))
		if err != nil {
			t.Errorf("page = %q: %v", r.URL.Query().Get("page"), err)
		}
		var names []map[string]string
		switch page {
		case 1:
			for i := range tagsPerPage {
				names = append(names, map[string]string{"name": fmt.Sprintf("v1.0.%d", i)})
			}
		case 2:
			for i := range 3 {
				names = append(names, map[string]string{"name": fmt.Sprintf("v2.0.%d", i)})
			}
		default:
			t.Errorf("asked for page %d past the short page", page)
		}
		_ = json.NewEncoder(w).Encode(names)
	})
	srv := newTLSServer(t, &f, mux)
	pointGitHubAPIAt(t, &f, srv.URL)

	names, ok := f.Tags("team", "presets")
	if !ok {
		t.Fatal("Tags reported the list could not be fetched")
	}
	if len(names) != tagsPerPage+3 {
		t.Fatalf("Tags returned %d names, want %d", len(names), tagsPerPage+3)
	}
	if names[0] != "v1.0.0" || names[len(names)-1] != "v2.0.2" {
		t.Fatalf("Tags = first %q, last %q; want v1.0.0 … v2.0.2", names[0], names[len(names)-1])
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("Tags made %d requests, want 2 pages", got)
	}
}

// A tag list longer than the page cap stops at the cap and keeps what it has.
func TestFetcherTagsStopsAtThePageCap(t *testing.T) {
	t.Parallel()
	f := DefaultFetcher()
	var calls atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/team/presets/tags", func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		names := make([]map[string]string, 0, tagsPerPage)
		for i := range tagsPerPage {
			names = append(names, map[string]string{"name": fmt.Sprintf("v1.0.%d", int(n)*tagsPerPage+i)})
		}
		_ = json.NewEncoder(w).Encode(names)
	})
	srv := newTLSServer(t, &f, mux)
	pointGitHubAPIAt(t, &f, srv.URL)

	names, ok := f.Tags("team", "presets")
	if !ok || len(names) != tagsPerPage*tagsMaxPages {
		t.Fatalf("Tags = (%d names, %v), want %d names and true", len(names), ok, tagsPerPage*tagsMaxPages)
	}
	if got := calls.Load(); got != tagsMaxPages {
		t.Fatalf("Tags made %d requests, want %d pages", got, tagsMaxPages)
	}
}

// A tag list the API refused, or a page that does not parse, leaves the list
// unread: ok is false, and no fallback runs on a partial answer.
func TestFetcherTagsUnavailable(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		handler http.HandlerFunc
	}{
		{name: "the API answers a refusal", handler: func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "rate limited", http.StatusForbidden)
		}},
		{name: "the answer is not a tag list", handler: func(w http.ResponseWriter, r *http.Request) {
			_, _ = fmt.Fprint(w, `{"message":"Bad credentials"}`)
		}},
		{name: "the API redirects to another host", handler: func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "https://example.com/tags")
			w.WriteHeader(http.StatusFound)
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := DefaultFetcher()
			srv := newTLSServer(t, &f, tc.handler)
			pointGitHubAPIAt(t, &f, srv.URL)
			names, ok := f.Tags("team", "presets")
			if ok || names != nil {
				t.Fatalf("Tags = (%v, %v), want (nil, false)", names, ok)
			}
		})
	}
}

// A first page that lands, then a second that fails, reports the list unread
// rather than pinning to a tag it knows may not be the highest.
func TestFetcherTagsSecondPageFails(t *testing.T) {
	t.Parallel()
	f := DefaultFetcher()
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/team/presets/tags", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "1" {
			names := make([]map[string]string, 0, tagsPerPage)
			for i := range tagsPerPage {
				names = append(names, map[string]string{"name": fmt.Sprintf("v1.0.%d", i)})
			}
			_ = json.NewEncoder(w).Encode(names)
			return
		}
		http.Error(w, "rate limited", http.StatusForbidden)
	})
	srv := newTLSServer(t, &f, mux)
	pointGitHubAPIAt(t, &f, srv.URL)

	names, ok := f.Tags("team", "presets")
	if ok || names != nil {
		t.Fatalf("Tags = (%d names, %v), want (nil, false)", len(names), ok)
	}
}

// HeadCommit asks the API for the commit behind HEAD and answers "" when the
// API cannot be asked: default pinning falls back to it when there is no tag.
func TestFetcherHeadCommit(t *testing.T) {
	t.Parallel()
	const sha = "0123456789abcdef0123456789abcdef01234567"
	t.Run("reads the sha", func(t *testing.T) {
		f := DefaultFetcher()
		mux := http.NewServeMux()
		mux.HandleFunc("/repos/team/presets/commits/HEAD", func(w http.ResponseWriter, r *http.Request) {
			_, _ = fmt.Fprintf(w, `{"sha":%q}`, sha)
		})
		srv := newTLSServer(t, &f, mux)
		pointGitHubAPIAt(t, &f, srv.URL)
		if got := f.HeadCommit("team", "presets"); got != sha {
			t.Fatalf("HeadCommit = %q, want %q", got, sha)
		}
	})
	t.Run("a refusal answers empty", func(t *testing.T) {
		f := DefaultFetcher()
		mux := http.NewServeMux()
		mux.HandleFunc("/repos/team/presets/commits/HEAD", func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "rate limited", http.StatusForbidden)
		})
		srv := newTLSServer(t, &f, mux)
		pointGitHubAPIAt(t, &f, srv.URL)
		if got := f.HeadCommit("team", "presets"); got != "" {
			t.Fatalf("HeadCommit = %q, want empty", got)
		}
	})
}
