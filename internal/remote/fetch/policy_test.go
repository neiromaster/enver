package fetch

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
)

// resolveTo makes f resolve each name to the addresses given.
func resolveTo(f *Fetcher, addrs map[string][]string) {
	f.Lookup = func(_ context.Context, host string) ([]netip.Addr, error) {
		raws, ok := addrs[host]
		if !ok {
			return nil, fmt.Errorf("lookup %s: no such host", host)
		}
		out := make([]netip.Addr, 0, len(raws))
		for _, raw := range raws {
			out = append(out, netip.MustParseAddr(raw))
		}
		return out, nil
	}
}

// route dials every allowed address to listener and records the addresses the
// fetcher tried, so a test sees where its dialer meant to connect without
// leaving the machine.
func route(listener net.Addr) (dial func(context.Context, string, string) (net.Conn, error), dialed func() []string) {
	var mu sync.Mutex
	var addrs []string
	return func(ctx context.Context, network, address string) (net.Conn, error) {
			mu.Lock()
			addrs = append(addrs, address)
			mu.Unlock()
			return (&net.Dialer{}).DialContext(ctx, network, listener.String())
		}, func() []string {
			mu.Lock()
			defer mu.Unlock()
			return append([]string(nil), addrs...)
		}
}

// trust serves srv's certificate through the fetcher's own transport, the one
// carrying the fetcher's DialContext, so a test exercises the address check on
// a connection TLS accepts.
func trust(t *testing.T, f *Fetcher, srv *httptest.Server) {
	t.Helper()
	tr := f.transport().(*http.Transport)
	tr.TLSClientConfig = srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	f.Transport = tr
}

// A source written as a private IP literal is refused before any connection
// attempt: loopback, link-local, CGNAT, the private ranges and the unspecified
// address, which some systems route to loopback. The sentence names the
// refused address.
func TestFetchRefusesPrivateLiteral(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		host string // as the URL spells it, brackets and all
		addr string // the address the refusal names
	}{
		{"loopback", "127.0.0.1", "127.0.0.1"},
		{"private", "10.0.0.5", "10.0.0.5"},
		{"link-local", "169.254.169.254", "169.254.169.254"},
		{"cgnat", "100.64.0.1", "100.64.0.1"},
		{"unspecified", "0.0.0.0", "0.0.0.0"},
		{"ipv6 loopback", "[::1]", "::1"},
		{"ipv6 private", "[fd00::1]", "fd00::1"},
		{"ipv6 link-local", "[fe80::1]", "fe80::1"},
		{"ipv4-mapped loopback", "[::ffff:127.0.0.1]", "127.0.0.1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := DefaultFetcher()
			var dials atomic.Int32
			f.Dial = func(context.Context, string, string) (net.Conn, error) {
				dials.Add(1)
				return nil, errors.New("the refused address was dialed")
			}
			f.Lookup = func(_ context.Context, host string) ([]netip.Addr, error) {
				t.Errorf("the literal %s went to the resolver", host)
				return nil, errors.New("no lookup expected")
			}
			_, _, err := f.Fetch("https://"+tc.host+"/x.yaml", "")
			var refused *PrivateAddressError
			if !errors.As(err, &refused) {
				t.Fatalf("Fetch err = %v, want a PrivateAddressError", err)
			}
			if want := fmt.Sprintf("points at a private address (%s); pass --allow-private", tc.addr); err.Error() != want {
				t.Errorf("Fetch err = %q, want %q", err.Error(), want)
			}
			if got := dials.Load(); got != 0 {
				t.Errorf("dialer called %d times, want none: the address is refused before dialing", got)
			}
		})
	}
}

// A name that resolves to a private address is refused by the same sentence,
// naming the address the resolver answered with, and nothing was connected.
func TestFetchRefusesNameResolvingPrivate(t *testing.T) {
	t.Parallel()
	f := DefaultFetcher()
	resolveTo(&f, map[string][]string{"internal.corp": {"10.0.0.5"}})
	var dials atomic.Int32
	f.Dial = func(context.Context, string, string) (net.Conn, error) {
		dials.Add(1)
		return nil, errors.New("the refused address was dialed")
	}
	_, _, err := f.Fetch("https://internal.corp/x.yaml", "")
	var refused *PrivateAddressError
	if !errors.As(err, &refused) {
		t.Fatalf("Fetch err = %v, want a PrivateAddressError", err)
	}
	if want := "points at a private address (10.0.0.5); pass --allow-private"; err.Error() != want {
		t.Errorf("Fetch err = %q, want %q", err.Error(), want)
	}
	if got := dials.Load(); got != 0 {
		t.Errorf("dialer called %d times, want none", got)
	}
}

// A name resolving to a private and a public address reaches the public one
// alone: the private candidate is never tried.
func TestFetchDialsOnlyPublicAddress(t *testing.T) {
	t.Parallel()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, testConfigBody)
	}))
	t.Cleanup(srv.Close)
	f := DefaultFetcher()
	resolveTo(&f, map[string][]string{"a.example.com": {"10.0.0.5", "93.184.216.34"}})
	dial, dialed := route(srv.Listener.Addr())
	f.Dial = dial
	trust(t, &f, srv)
	body, _, err := f.Fetch("https://a.example.com/x.yaml", "")
	if err != nil {
		t.Fatalf("Fetch err = %v", err)
	}
	if string(body) != testConfigBody {
		t.Fatalf("Fetch body = %q, want %q", body, testConfigBody)
	}
	if got := dialed(); !slices.Equal(got, []string{"93.184.216.34:443"}) {
		t.Errorf("dialed %v, want only the public address 93.184.216.34:443", got)
	}
}

// A public host that redirects to a private address is refused with the same
// sentence about that address, and the redirect is never fetched.
func TestFetchRefusesPrivateRedirect(t *testing.T) {
	t.Parallel()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "http://127.0.0.1:8080/x.yaml")
		w.WriteHeader(http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	f := DefaultFetcher()
	resolveTo(&f, map[string][]string{"a.example.com": {"93.184.216.34"}})
	dial, dialed := route(srv.Listener.Addr())
	f.Dial = dial
	trust(t, &f, srv)
	_, _, err := f.Fetch("https://a.example.com/x.yaml", "")
	var refused *PrivateAddressError
	if !errors.As(err, &refused) {
		t.Fatalf("Fetch err = %v, want a PrivateAddressError", err)
	}
	if want := "points at a private address (127.0.0.1); pass --allow-private"; err.Error() != want {
		t.Errorf("Fetch err = %q, want %q", err.Error(), want)
	}
	if got := dialed(); !slices.Equal(got, []string{"93.184.216.34:443"}) {
		t.Errorf("dialed %v, want only the origin 93.184.216.34:443", got)
	}
}

// AllowPrivate lets the fetcher connect to a loopback address, the same literal
// it refuses otherwise.
func TestFetchAllowsPrivate(t *testing.T) {
	t.Parallel()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, testConfigBody)
	}))
	t.Cleanup(srv.Close)
	f := DefaultFetcher()
	f.AllowPrivate = true
	trust(t, &f, srv)
	body, _, err := f.Fetch(srv.URL+"/x.yaml", "")
	if err != nil {
		t.Fatalf("Fetch err = %v", err)
	}
	if string(body) != testConfigBody {
		t.Fatalf("Fetch body = %q, want %q", body, testConfigBody)
	}
}
