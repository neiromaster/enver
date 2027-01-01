package e2e

import (
	"bufio"
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeGitHub serves the GitHub endpoints enver fetches from — the raw file
// host, the API and the gist raw host — plus a CDN host, all behind one HTTPS
// CONNECT proxy on loopback. The sandbox trusts the proxy's certificate through
// SSL_CERT_FILE and reaches it through HTTPS_PROXY, so a github: source is
// exercised end to end without touching the network. Every request is counted.
//
// The proxy is a plain listener: the Go client sends CONNECT <host>:443, the
// proxy answers 200 and terminates TLS with a certificate valid for the
// GitHub host names, then serves the HTTP request the client writes on that
// connection. Loopback is a private address, so a run through it passes
// --allow-private.
type fakeGitHub struct {
	t   *testing.T
	s   *sandbox
	ln  net.Listener
	cfg *tls.Config

	mu         sync.Mutex
	raw        map[string]string   // "host/path" → body
	tags       map[string][]string // "owner/repo" → tag names
	head       map[string]string   // "owner/repo" → HEAD commit
	gists      map[string]string   // gist id → revision
	afterFirst func()
	failPath   string
	requests   []string // "HOST METHOD path"
}

// startFakeGitHub starts the proxy and points the sandbox at it.
func startFakeGitHub(t *testing.T, s *sandbox) *fakeGitHub {
	t.Helper()
	cert := githubCert(t, s)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	g := &fakeGitHub{
		t:     t,
		s:     s,
		ln:    ln,
		cfg:   &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12},
		raw:   map[string]string{},
		tags:  map[string][]string{},
		head:  map[string]string{},
		gists: map[string]string{},
	}
	t.Cleanup(func() { _ = ln.Close() })
	go g.serve()
	s.dropEnv("HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy", "NO_PROXY", "no_proxy")
	s.setEnv("HTTPS_PROXY", "http://"+ln.Addr().String())
	s.setEnv("NO_PROXY", "")
	return g
}

// githubCert writes a CA certificate and a leaf signed by it to the sandbox
// and returns the leaf's TLS certificate. The sandbox trusts the CA through
// SSL_CERT_FILE.
func githubCert(t *testing.T, s *sandbox) tls.Certificate {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "fake github ca"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(24 * time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "fake github"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"raw.githubusercontent.com", "api.github.com", "gist.githubusercontent.com", "cdn.example.net", "example.com"},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caPath := filepath.Join(t.TempDir(), "fake-github-ca.pem")
	if err := os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	s.dropEnv("SSL_CERT_FILE", "SSL_CERT_DIR")
	s.setEnv("SSL_CERT_FILE", caPath)
	leafKeyDER, err := x509.MarshalECPrivateKey(leafKey)
	if err != nil {
		t.Fatal(err)
	}
	leafPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: leafKeyDER})
	cert, err := tls.X509KeyPair(leafPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	return cert
}

// serve accepts proxy connections until the listener closes.
func (g *fakeGitHub) serve() {
	for {
		conn, err := g.ln.Accept()
		if err != nil {
			return
		}
		go g.handleConn(conn)
	}
}

// handleConn reads one CONNECT, completes the TLS handshake, and serves the
// client's HTTP requests on that connection.
func (g *fakeGitHub) handleConn(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	br := bufio.NewReader(conn)
	req, err := http.ReadRequest(br)
	if err != nil || req.Method != http.MethodConnect {
		return
	}
	host := req.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	_, _ = io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n")
	tlsConn := tls.Server(conn, g.cfg)
	if err := tlsConn.Handshake(); err != nil {
		return
	}
	defer func() { _ = tlsConn.Close() }()
	tbr := bufio.NewReader(tlsConn)
	for {
		inner, err := http.ReadRequest(tbr)
		if err != nil {
			return
		}
		g.mu.Lock()
		g.requests = append(g.requests, host+" "+strings.ToUpper(inner.Method)+" "+inner.URL.Path)
		g.mu.Unlock()
		status, body := g.dispatch(host, inner.URL.Path, inner.URL.Query())
		resp := &http.Response{
			StatusCode:    status,
			ProtoMajor:    1,
			ProtoMinor:    1,
			Header:        http.Header{"Content-Type": {"application/json"}},
			Body:          io.NopCloser(strings.NewReader(body)),
			ContentLength: int64(len(body)),
			Request:       inner,
		}
		var buf bytes.Buffer
		if err := resp.Write(&buf); err != nil {
			return
		}
		if _, err := tlsConn.Write(buf.Bytes()); err != nil {
			return
		}
		if inner.Close {
			return
		}
	}
}

// dispatch answers one request: configured raw bodies, the API's tags,
// HEAD commit and gist revision endpoints, and nothing else.
func (g *fakeGitHub) dispatch(host, path string, query map[string][]string) (int, string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.afterFirst != nil {
		defer g.afterFirst()
		g.afterFirst = nil
	}
	if path == g.failPath {
		return http.StatusForbidden, "{}"
	}
	if body, ok := g.raw[host+path]; ok {
		return http.StatusOK, body
	}
	if host == "api.github.com" {
		trimmed := strings.TrimPrefix(path, "/repos/")
		if repo, ok := strings.CutSuffix(trimmed, "/tags"); ok {
			names, listed := g.tags[repo]
			if !listed {
				return http.StatusNotFound, "{}"
			}
			page := query["page"]
			if len(page) > 0 && page[0] != "1" {
				return http.StatusOK, "[]"
			}
			payload := make([]map[string]string, 0, len(names))
			for _, name := range names {
				payload = append(payload, map[string]string{"name": name})
			}
			out, _ := json.Marshal(payload)
			return http.StatusOK, string(out)
		}
		if repo, ok := strings.CutSuffix(trimmed, "/commits/HEAD"); ok {
			if sha, found := g.head[repo]; found {
				out, _ := json.Marshal(map[string]string{"sha": sha})
				return http.StatusOK, string(out)
			}
		}
		if id, ok := strings.CutPrefix(path, "/gists/"); ok {
			if rev, found := g.gists[id]; found {
				out, _ := json.Marshal(map[string]any{"history": []map[string]string{{"version": rev}}})
				return http.StatusOK, string(out)
			}
		}
	}
	return http.StatusNotFound, `{"message":"Not Found"}`
}

// rawBody configures a file served at host+path, where host is a GitHub host
// name or cdn.example.net.
func (g *fakeGitHub) rawBody(host, path, body string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.raw[host+path] = body
}

func (g *fakeGitHub) setTags(repo string, names ...string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.tags[repo] = names
}

func (g *fakeGitHub) setHead(repo, sha string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.head[repo] = sha
}

// count reports how many requests the proxy has served, and countMatching how
// many of their "HOST METHOD path" lines contain sub.
func (g *fakeGitHub) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.requests)
}

func (g *fakeGitHub) countMatching(sub string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for _, r := range g.requests {
		if strings.Contains(r, sub) {
			n++
		}
	}
	return n
}

// requestsSnapshot copies the request log for a test's own assertions.
func (g *fakeGitHub) requestsSnapshot() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.requests...)
}

func (g *fakeGitHub) exact(repo, ref, sha string) {
	g.rawBody("api.github.com", "/repos/"+repo+"/git/ref/"+ref, `{"ref":"refs/`+ref+`","object":{"type":"commit","sha":"`+sha+`"}}`)
}

func (g *fakeGitHub) tagBody(repo, tag, body string) {
	g.exact(repo, "tags/"+tag, refOne)
	g.rawBody("raw.githubusercontent.com", "/"+repo+"/"+refOne+"/enver.yaml", body)
}
