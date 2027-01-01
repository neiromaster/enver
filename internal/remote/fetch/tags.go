package fetch

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

const (
	// tagsPerPage is how many tags one API page is asked for, the most the
	// GitHub tags endpoint returns at once.
	tagsPerPage = 100
	// tagsMaxPages caps how many pages the tag list read walks, so a
	// repository with thousands of tags costs a bounded number of requests.
	tagsMaxPages = 10
)

// Tags lists the tag names of a github repository, one page after another
// until a short page ends the list or tagsMaxPages is reached. ok is false
// when the API could not be asked or a page did not parse: a partial list is
// not a list to pick the highest tag from, so nothing is returned for it.
// A rate-limited or down API costs registration its tag pin, never the pull.
func (f Fetcher) Tags(owner, repo string) (names []string, ok bool) {
	origin, err := url.Parse(f.APIOrigin)
	if err != nil {
		return nil, false
	}
	client := f.client(commitTimeout, origin, true)
	base := f.APIOrigin + "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repo) + "/tags"
	for page := 1; page <= tagsMaxPages; page++ {
		apiURL := fmt.Sprintf("%s?per_page=%d&page=%d", base, tagsPerPage, page)
		req, err := http.NewRequest(http.MethodGet, apiURL, nil)
		if err != nil {
			return nil, false
		}
		req.Header.Set("Accept", "application/vnd.github+json")
		resp, err := client.Do(req)
		if err != nil {
			return nil, false
		}
		var payload []struct {
			Name string `json:"name"`
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, maxBodyBytes)).Decode(&payload)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || err != nil {
			return nil, false
		}
		for _, tag := range payload {
			names = append(names, tag.Name)
		}
		if len(payload) < tagsPerPage {
			return names, true
		}
	}
	return names, true
}
