package fetch

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/remote/source"
)

// GistHead pins a gist raw source to the revision the gist serves now. The
// bare raw URL tracks the gist, so the revision is what turns a head source
// into one whose content a later pull can compare against, and pull records
// it as the fixed point the user is on.
//
// Both results come back empty when rawURL is not an unpinned gist raw URL,
// or the lookup fails: a rate-limited or down API costs a pull its recorded
// revision, never its content. The lookup never retries.
func (f Fetcher) GistHead(rawURL string) (string, string) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme+"://"+u.Host != f.GistOrigin {
		return "", ""
	}
	owner, id, file, ok := gistRawShape(u)
	if !ok {
		return "", ""
	}
	revision := f.lookupGistRevision(id)
	if revision == "" {
		return "", ""
	}
	pinned := f.GistOrigin + "/" + owner + "/" + id + "/raw/" + revision + "/" + file
	return pinned, revision
}

// gistRawShape splits a gist raw URL of the owner/id/raw/file shape — four
// segments is an unpinned raw file; a fifth means the URL already names a
// revision, and anything else is not a shape a gist knows how to act on.
func gistRawShape(u *url.URL) (owner, id, file string, ok bool) {
	segments := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(segments) != 4 || segments[2] != "raw" {
		return "", "", "", false
	}
	return segments[0], segments[1], segments[3], true
}

// IsGistPage reports whether the URL is a gist's web page rather than a file.
// The page is HTML the gate always refuses, so it is the one shape a pull can
// recognize as a mis-spelled source instead of a bad upstream.
func IsGistPage(rawURL string) bool {
	u, err := url.Parse(rawURL)
	return err == nil && u.Scheme == "https" && u.Host == "gist.github.com"
}

// notFoundStep is the next step of a fetch the server answered with a status:
// a 404 carries the three questions that cover where a missing file usually
// hides, and a 404 on the raw file of an unpinned gist carries the likelier
// one, since the file segment is the part a user guesses and a wrong guess
// reads as a missing gist. Any other status describes itself and has none.
func (f Fetcher) notFoundStep(status int, u *url.URL) apperr.Hint {
	if status != http.StatusNotFound {
		return apperr.Hint{}
	}
	if u.Scheme+"://"+u.Host == f.GistOrigin {
		if owner, id, _, ok := gistRawShape(u); ok {
			return apperr.Hint{Text: fmt.Sprintf("the gist may name its file differently: gist:%s/%s/<file> selects it", owner, id)}
		}
	}
	return apperr.Hint{Text: "is the repository private, is the file named something else (github:owner/repo/<path>), does the ref exist?"}
}

// lookupGistRevision asks the gist API which revision the gist serves now,
// returning "" on any failure: a rate limit or an outage costs the pull its
// recorded revision, never its content.
func (f Fetcher) lookupGistRevision(id string) string {
	origin, err := url.Parse(f.APIOrigin)
	if err != nil {
		return ""
	}
	apiURL := f.APIOrigin + "/gists/" + url.PathEscape(id)
	client := f.client(commitTimeout, origin, true)
	req, err := http.NewRequest(http.MethodGet, apiURL, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var payload struct {
		History []struct {
			Version string `json:"version"`
		} `json:"history"`
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil || len(data) > maxBodyBytes || json.Unmarshal(data, &payload) != nil {
		return ""
	}
	if len(payload.History) == 0 || !source.IsCommit(payload.History[0].Version) {
		return ""
	}
	return payload.History[0].Version
}
