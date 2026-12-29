package update

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const (
	// APIBase is the GitHub REST API root used by enver update.
	APIBase = "https://api.github.com"
	// defaultBackoff is the sleep before the first retry, doubled after.
	defaultBackoff       = 400 * time.Millisecond
	maxMetaBytes   int64 = 1 << 20
)

// tagRe is the shape a release tag must have before it goes into release
// URLs: semver, optional v, optional pre-release, nothing else.
var tagRe = regexp.MustCompile(`^v?\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$`)

// Repo is the GitHub repository that publishes releases.
const Repo = "neiromaster/enver"

// Client fetches release metadata from GitHub.
type Client struct {
	apiBase string
	http    *http.Client
	token   string
	Backoff time.Duration
}

// NewClient returns a release metadata client for the given API base.
func NewClient(apiBase string) *Client {
	return &Client{apiBase: apiBase, http: &http.Client{Timeout: 10 * time.Second}, token: os.Getenv("GITHUB_TOKEN"), Backoff: defaultBackoff}
}

// LatestVersion returns the v-prefixed tag of the latest release.
func (c *Client) LatestVersion() (string, error) {
	body, err := c.get(c.apiBase+"/repos/"+Repo+"/releases/latest", maxMetaBytes)
	if err != nil {
		return "", err
	}
	var rel struct {
		TagName string `json:"tag_name"`
	}
	if err := json.Unmarshal(body, &rel); err != nil {
		return "", fmt.Errorf("parse release response: %w", err)
	}
	if rel.TagName == "" {
		return "", fmt.Errorf("release response has no tag_name")
	}
	if !tagRe.MatchString(rel.TagName) {
		return "", fmt.Errorf("release response has an invalid tag_name %q", rel.TagName)
	}
	return canonicalVersion(rel.TagName), nil
}

// ArtifactName is the goreleaser asset name for this platform and tag, e.g.
// enver_0.9.1_darwin_arm64.tar.gz.
func ArtifactName(tag string) string {
	v := strings.TrimPrefix(tag, "v")
	ext := "tar.gz"
	if runtime.GOOS == "windows" {
		ext = "zip"
	}
	return fmt.Sprintf("enver_%s_%s_%s.%s", v, runtime.GOOS, runtime.GOARCH, ext)
}

// get fetches url with up to 3 attempts and exponential backoff, sending an
// Authorization header when GITHUB_TOKEN is set. A body longer than limit
// bytes is an error and is not retried.
func (c *Client) get(url string, limit int64) ([]byte, error) {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			time.Sleep(c.Backoff * time.Duration(1<<(attempt-1)))
		}
		req, err := http.NewRequest(http.MethodGet, url, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "application/vnd.github+json")
		if c.token != "" {
			req.Header.Set("Authorization", "Bearer "+c.token)
		}
		resp, err := c.http.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, readErr
		}
		if int64(len(body)) > limit {
			return nil, fmt.Errorf("GET %s: response exceeds %d MiB", url, limit>>20)
		}
		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("GET %s: %s", url, resp.Status)
			continue
		}
		return body, nil
	}
	return nil, lastErr
}
