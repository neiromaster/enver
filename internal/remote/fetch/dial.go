package fetch

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"time"
)

const (
	// dialTimeout bounds one connection attempt, as the default transport's
	// dialer does.
	dialTimeout = 30 * time.Second
	keepAlive   = 30 * time.Second
)

// cgnatPrefix is the carrier-grade NAT range: addresses that are not in a
// private range but reach a provider's internal network all the same.
var cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")

// PrivateAddressError is the refusal of a connection to an address the fetcher
// does not dial without AllowPrivate: loopback, link-local, CGNAT, a private
// range, the unspecified address some systems route to loopback, or link-local
// multicast. Its sentence follows the record's name in the report, the way a
// host policy refusal does.
type PrivateAddressError struct{ Address string }

func (e *PrivateAddressError) Error() string {
	return fmt.Sprintf("points at a private address (%s); pass --allow-private", e.Address)
}

// PrivateAddress names the refused address. The plan reads this refusal
// through whatever a client wraps around a dial error and reports it under the
// record's name as a policy refusal.
func (e *PrivateAddressError) PrivateAddress() string { return e.Address }

// isPrivateAddress reports whether a is an address the fetcher refuses without
// AllowPrivate. a is unmapped first: ::ffff:127.0.0.1 is the loopback address
// it spells.
func isPrivateAddress(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() ||
		a.IsUnspecified() || cgnatPrefix.Contains(a)
}

// dialContext is the DialContext of the transport a Fetcher builds itself. The
// host resolves to its addresses, each is checked against the private-address
// policy, and the connection goes to the first allowed address that answers. A
// refused address is never dialed, so a name that resolves to a private
// address is refused exactly like the literal spelling.
func (f Fetcher) dialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	addrs, err := f.resolve(ctx, host)
	if err != nil {
		return nil, err
	}
	var allowed []netip.Addr
	var refused *PrivateAddressError
	for _, a := range addrs {
		if !f.AllowPrivate && isPrivateAddress(a) {
			if refused == nil {
				refused = &PrivateAddressError{Address: a.Unmap().String()}
			}
			continue
		}
		allowed = append(allowed, a)
	}
	if len(allowed) == 0 {
		if refused != nil {
			return nil, refused
		}
		return nil, fmt.Errorf("lookup %s: no addresses", host)
	}
	var lastErr error
	for _, a := range allowed {
		conn, err := f.dial(ctx, network, net.JoinHostPort(a.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

// resolve turns host into the addresses to try: an IP literal stands for
// itself, a name goes to Lookup when set and the system resolver otherwise.
func (f Fetcher) resolve(ctx context.Context, host string) ([]netip.Addr, error) {
	if a, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{a}, nil
	}
	if f.Lookup != nil {
		return f.Lookup(ctx, host)
	}
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

func (f Fetcher) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	if f.Dial != nil {
		return f.Dial(ctx, network, addr)
	}
	return (&net.Dialer{Timeout: dialTimeout, KeepAlive: keepAlive}).DialContext(ctx, network, addr)
}

// refusePrivateTarget refuses a redirect whose host is written as a private IP
// literal before the hop is made, so the redirect is reported as the private
// address it names rather than as a hop that breaks another rule. A name is
// checked when its connection is dialed.
func (f Fetcher) refusePrivateTarget(host string) error {
	if f.AllowPrivate {
		return nil
	}
	addr, err := netip.ParseAddr(host)
	if err != nil || !isPrivateAddress(addr) {
		return nil
	}
	return &PrivateAddressError{Address: addr.Unmap().String()}
}
