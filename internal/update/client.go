package update

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/sigstore/sigstore-go/pkg/root"
)

const (
	// APIBase is the GitHub REST API root used by enver update.
	APIBase = "https://api.github.com"
	// DownloadBase is the root of goreleaser release assets.
	DownloadBase = "https://github.com"
	// defaultBackoff is the sleep before the first retry, doubled after.
	defaultBackoff = 400 * time.Millisecond
	// defaultMaxArchive caps a downloaded release archive.
	defaultMaxArchive int64 = 64 << 20
)

// maxMetaBytes caps release metadata and checksums.txt, both a few KiB.
const maxMetaBytes int64 = 1 << 20

// tagRe is the shape a release tag must have before it goes into download
// URLs: semver, optional v, optional pre-release, nothing else.
var tagRe = regexp.MustCompile(`^v?\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$`)

// repo is the owner/repo release metadata and assets are fetched from.
const repo = "neiromaster/enver"

// errNotFound marks a 404: the asset does not exist, retrying would not help.
var errNotFound = errors.New("not found")

// Client fetches release metadata and assets from GitHub.
type Client struct {
	apiBase      string
	downloadBase string
	http         *http.Client
	token        string
	// trustedRoot returns the Sigstore trusted root signatures verify against;
	// NewClient fetches it through the public Sigstore TUF repository.
	trustedRoot func() (*root.TrustedRoot, error)
	// Backoff is the sleep before the first retry, doubled for each one
	// after; MaxArchive caps a downloaded archive. NewClient sets both.
	Backoff    time.Duration
	MaxArchive int64
}

// NewClient returns a Client for the given API and download bases.
func NewClient(apiBase, downloadBase string) *Client {
	return &Client{
		apiBase:      apiBase,
		downloadBase: downloadBase,
		http:         &http.Client{Timeout: 10 * time.Second},
		token:        os.Getenv("GITHUB_TOKEN"),
		trustedRoot:  root.FetchTrustedRoot,
		Backoff:      defaultBackoff,
		MaxArchive:   defaultMaxArchive,
	}
}

// LatestVersion returns the v-prefixed tag of the latest release.
func (c *Client) LatestVersion() (string, error) {
	body, err := c.get(c.apiBase+"/repos/"+repo+"/releases/latest", maxMetaBytes)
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

// Checksums returns the SHA-256 checksums of a release keyed by filename.
func (c *Client) Checksums(tag string) (map[string]string, error) {
	_, sums, err := c.checksums(tag)
	return sums, err
}

// checksums downloads checksums.txt and returns its exact bytes beside the
// parsed sums: the signature covers the bytes, not the parse.
func (c *Client) checksums(tag string) ([]byte, map[string]string, error) {
	body, err := c.get(c.downloadURL(tag, "checksums.txt"), maxMetaBytes)
	if err != nil {
		return nil, nil, err
	}
	sums := make(map[string]string)
	for _, line := range strings.Split(string(body), "\n") {
		if f := strings.Fields(line); len(f) >= 2 {
			sums[f[1]] = f[0]
		}
	}
	if len(sums) == 0 {
		return nil, nil, fmt.Errorf("checksums.txt is empty")
	}
	return body, sums, nil
}

// Download returns the raw bytes of a release asset.
func (c *Client) Download(tag, asset string) ([]byte, error) {
	return c.get(c.downloadURL(tag, asset), c.MaxArchive)
}

func (c *Client) downloadURL(tag, asset string) string {
	return c.downloadBase + "/" + repo + "/releases/download/" + tag + "/" + asset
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
		if resp.StatusCode == http.StatusNotFound {
			return nil, fmt.Errorf("GET %s: %w", url, errNotFound)
		}
		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("GET %s: %s", url, resp.Status)
			continue
		}
		return body, nil
	}
	return nil, lastErr
}
