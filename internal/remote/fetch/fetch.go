package fetch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/remote/source"
)

const (
	// maxBodyBytes is the hard cap on a fetched config. A config is a few KiB;
	// a response past this is refused, not buffered.
	maxBodyBytes = 8 << 20
	maxRedirects = 10
	fetchTimeout = 30 * time.Second
	// commitTimeout bounds the best-effort commit lookup, so a slow API costs a
	// pull seconds, not the fetch.
	commitTimeout = 10 * time.Second
)

var (
	// ErrCrossHostRedirect reports a redirect to any other host than the one the
	// source names: the user registered one host, and a fetch does not wander.
	ErrCrossHostRedirect = errors.New("remote source redirected across hosts")
	// ErrDowngrade reports a redirect that would fetch an https source over
	// plain http.
	ErrDowngrade = errors.New("remote source redirected to plain http")
	// ErrTooLarge reports a body past maxBodyBytes.
	ErrTooLarge = fmt.Errorf("remote source body exceeds the %d MiB cap", maxBodyBytes>>20)
)

// Fetcher downloads remote sources. Its fields name the endpoints and the
// transport it talks to, so a test points one at an httptest server without
// touching package state.
type Fetcher struct {
	// RawOrigin and APIOrigin are the GitHub endpoints commit resolution
	// talks to.
	RawOrigin, APIOrigin string
	// GistOrigin is the host an unpinned gist raw source resolves against.
	GistOrigin string
	// Transport is behind every client the fetcher builds; nil means the
	// default transport dialing through the fetcher's own DialContext, which
	// resolves the host and refuses a private address. A set transport stands
	// in whole.
	Transport http.RoundTripper
	// AllowPrivate lets the fetcher connect to loopback, link-local, CGNAT
	// and private addresses, which it refuses otherwise.
	AllowPrivate bool
	// Lookup resolves a host name to the addresses to try; nil means the
	// system resolver. Tests replace it to make a name resolve where they say.
	Lookup func(ctx context.Context, host string) ([]netip.Addr, error)
	// Dial connects to one address the policy allowed; nil means a net.Dialer.
	// Tests replace it to observe the addresses tried.
	Dial func(ctx context.Context, network, address string) (net.Conn, error)
}

// DefaultFetcher talks to the real GitHub endpoints.
func DefaultFetcher() Fetcher {
	return Fetcher{
		RawOrigin:  "https://raw.githubusercontent.com",
		APIOrigin:  "https://api.github.com",
		GistOrigin: "https://gist.githubusercontent.com",
	}
}

// Fetch is DefaultFetcher().Fetch.
func Fetch(rawURL, ref string) ([]byte, string, error) { return DefaultFetcher().Fetch(rawURL, ref) }

// GistHead is DefaultFetcher().GistHead.
func GistHead(rawURL string) (string, string) { return DefaultFetcher().GistHead(rawURL) }

// Fetch downloads the remote config at rawURL, which is fetched exactly as the
// source resolved it: ref is never appended to it. A ref of "" resolves
// nothing — a plain https source has no ref to resolve and a github URL already
// carries its ref in its path. A file: source is read from disk instead: no
// network, no commit.
//
// The commit is the sha an unpinned github source resolved to. It stays empty
// whenever no resolution applies or the lookup fails: a pull must survive a
// rate-limited API with its content intact.
//
// Only https is fetched; a connection to a private address fails with
// PrivateAddressError unless AllowPrivate, a hop to another host or to plain
// http fails the fetch with ErrCrossHostRedirect or ErrDowngrade, and a body
// past maxBodyBytes fails it with ErrTooLarge.
func (f Fetcher) Fetch(rawURL, ref string) ([]byte, string, error) {
	if source.IsFile(rawURL) {
		return readFile(rawURL)
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, "", fmt.Errorf("remote source %q is not a URL: %w", rawURL, err)
	}
	if u.Scheme != "https" {
		return nil, "", fmt.Errorf("remote source %q is not https; enver fetches remotes over https only", rawURL)
	}
	resp, err := f.client(fetchTimeout, u).Get(rawURL)
	if err != nil {
		var refused *PrivateAddressError
		if errors.As(err, &refused) {
			return nil, "", refused
		}
		return nil, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, "", apperr.WithHint(fmt.Errorf("fetch %s: %s", rawURL, resp.Status), f.notFoundStep(resp.StatusCode, u))
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("read %s: %w", rawURL, err)
	}
	if len(body) > maxBodyBytes {
		return nil, "", fmt.Errorf("%w: %s", ErrTooLarge, rawURL)
	}
	return body, f.resolveCommit(u, ref), nil
}

// readFile reads a file: source from disk, holding it to the same body cap as
// a fetched one.
func readFile(rawURL string) ([]byte, string, error) {
	path, ok := source.FilePath(rawURL)
	if !ok {
		return nil, "", fmt.Errorf("remote source %q is not a file: source", rawURL)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, "", fmt.Errorf("read %s: %w", rawURL, err)
	}
	defer func() { _ = file.Close() }()
	body, err := io.ReadAll(io.LimitReader(file, maxBodyBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("read %s: %w", rawURL, err)
	}
	if len(body) > maxBodyBytes {
		return nil, "", fmt.Errorf("%w: %s", ErrTooLarge, rawURL)
	}
	return body, "", nil
}

// transport is the transport behind every client the fetcher builds: Transport
// when set, otherwise the default transport carrying the fetcher's own
// DialContext, which checks every address it would connect to.
func (f Fetcher) transport() http.RoundTripper {
	if f.Transport != nil {
		return f.Transport
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = f.dialContext
	return tr
}

func (f Fetcher) client(timeout time.Duration, origin *url.URL) *http.Client {
	return &http.Client{
		Timeout:       timeout,
		Transport:     f.transport(),
		CheckRedirect: f.redirectPolicy(origin),
	}
}

// redirectPolicy admits only hops that stay on the host the source names and on
// https, so an https source never lands on a host the user did not register or
// on a connection anyone can rewrite. A hop to a private address is refused
// before any of that: the address is what the policy is about.
func (f Fetcher) redirectPolicy(origin *url.URL) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return fmt.Errorf("%s redirects more than %d times", origin, maxRedirects)
		}
		if err := f.refusePrivateTarget(req.URL.Hostname()); err != nil {
			return err
		}
		switch req.URL.Scheme {
		case "https":
		case "http":
			return fmt.Errorf("%w: %s redirects to %s", ErrDowngrade, origin, req.URL)
		default:
			return fmt.Errorf("remote source %s redirects to scheme %q: %s", origin, req.URL.Scheme, req.URL)
		}
		// Compared exactly, on the authority: a hop spelling the host with a
		// different case or an explicit :443 is refused too. Failing closed is
		// the point — a hostname-only comparison would reopen port smuggling.
		if req.URL.Host != origin.Host {
			return fmt.Errorf("%w: %s redirects to %s", ErrCrossHostRedirect, origin, req.URL)
		}
		return nil
	}
}

// resolveCommit returns the sha a raw github HEAD source resolved to. A tag or
// sha ref already names what it serves, a source on another host has no
// repository to ask, and a ref that disagrees with the URL segment is not the
// commit of what was fetched.
func (f Fetcher) resolveCommit(u *url.URL, ref string) string {
	if ref != "HEAD" || u.Scheme+"://"+u.Host != f.RawOrigin {
		return ""
	}
	segments := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(segments) < 3 || segments[2] != ref {
		return ""
	}
	return f.HeadCommit(segments[0], segments[1])
}

// HeadCommit asks the GitHub API for the commit HEAD points at, returning ""
// on any failure: a rate limit costs the pull its commit metadata (or the
// default pin its commit), never its content.
func (f Fetcher) HeadCommit(owner, repo string) string {
	origin, err := url.Parse(f.APIOrigin)
	if err != nil {
		return ""
	}
	apiURL := f.APIOrigin + "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repo) + "/commits/HEAD"
	client := f.client(commitTimeout, origin)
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
		SHA string `json:"sha"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBodyBytes)).Decode(&payload); err != nil {
		return ""
	}
	return payload.SHA
}

type gitObject struct {
	Type string `json:"type"`
	SHA  string `json:"sha"`
}

func (f Fetcher) gitObject(owner, repo, path string) (gitObject, error) {
	origin, err := url.Parse(f.APIOrigin)
	if err != nil {
		return gitObject{}, err
	}
	endpoint := f.APIOrigin + "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repo) + "/git/" + path
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return gitObject{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := f.client(commitTimeout, origin).Do(req)
	if err != nil {
		return gitObject{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return gitObject{}, nil
	}
	if resp.StatusCode != http.StatusOK {
		return gitObject{}, fmt.Errorf("GitHub %s: HTTP %d", path, resp.StatusCode)
	}
	var payload struct {
		SHA    string    `json:"sha"`
		Ref    string    `json:"ref"`
		Object gitObject `json:"object"`
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil || len(data) > maxBodyBytes || json.Unmarshal(data, &payload) != nil || !source.IsCommit(payload.Object.SHA) {
		return gitObject{}, fmt.Errorf("invalid GitHub response for %s", path)
	}
	if ref, ok := strings.CutPrefix(path, "ref/"); ok && payload.Ref != "refs/"+ref {
		return gitObject{}, fmt.Errorf("GitHub returned a different ref for %s", path)
	}
	if sha, ok := strings.CutPrefix(path, "tags/"); ok && payload.SHA != sha {
		return gitObject{}, fmt.Errorf("GitHub returned a different tag object for %s", path)
	}
	return payload.Object, nil
}

// ResolveGitHubRef distinguishes an exact branch from a tag without listing either namespace.
func (f Fetcher) ResolveGitHubRef(owner, repo, ref string) (source.RefKind, string, error) {
	if _, _, err := source.ResolveRecord("github:"+owner+"/"+repo, ref); err != nil {
		return "", "", err
	}
	kind := source.GitHubKind(ref, "")
	switch kind {
	case source.RefCommit:
		return kind, ref, nil
	case source.RefHead:
		sha := f.HeadCommit(owner, repo)
		if !source.IsCommit(sha) {
			return "", "", errors.New("cannot resolve GitHub HEAD")
		}
		return kind, sha, nil
	}
	var head, tag gitObject
	var err error
	if kind != source.RefTag {
		head, err = f.gitObject(owner, repo, "ref/heads/"+strings.TrimPrefix(ref, "refs/heads/"))
		if err != nil {
			return "", "", err
		}
	}
	if kind != source.RefBranch {
		tag, err = f.gitObject(owner, repo, "ref/tags/"+strings.TrimPrefix(ref, "refs/tags/"))
		if err != nil {
			return "", "", err
		}
	}
	if head.SHA != "" && tag.SHA != "" {
		return "", "", fmt.Errorf("ambiguous GitHub ref %q; specify refs/heads/%s or refs/tags/%s", ref, ref, ref)
	}
	if head.Type == "commit" {
		return source.RefBranch, head.SHA, nil
	}
	if head.SHA == "" {
		for depth := 0; tag.Type == "tag" && depth < 8; depth++ {
			tag, err = f.gitObject(owner, repo, "tags/"+tag.SHA)
			if err != nil {
				return "", "", err
			}
		}
		if tag.Type == "commit" {
			return source.RefTag, tag.SHA, nil
		}
	}
	return "", "", fmt.Errorf("GitHub ref %q not found or does not resolve to a commit", ref)
}
