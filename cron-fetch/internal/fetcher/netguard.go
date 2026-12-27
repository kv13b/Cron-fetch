package fetcher

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"sync/atomic"
	"syscall"
	"time"
)

// ErrPrivateAddress means a link leads to an address that isn't on the public
// internet, such as this server itself or the network it runs in.
var ErrPrivateAddress = errors.New("link leads to a private network address")

// notPublic lists ranges that IsGlobalUnicast and IsPrivate let through.
var notPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),     // "this network"
	netip.MustParsePrefix("100.64.0.0/10"), // shared by providers, some clouds' internal services
	netip.MustParsePrefix("192.0.0.0/24"),  // protocol assignments
	netip.MustParsePrefix("198.18.0.0/15"), // network testing
	netip.MustParsePrefix("240.0.0.0/4"),   // reserved
	netip.MustParsePrefix("64:ff9b::/96"),  // these IPv6 ranges can wrap a private IPv4 address
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2001::/32"),
	netip.MustParsePrefix("2002::/16"),
}

func isPublic(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, p := range notPublic {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

var allowPrivate atomic.Bool

// AllowPrivateAddresses turns the private address check off, for tests whose
// career sites run on this machine.
func AllowPrivateAddresses(allow bool) { allowPrivate.Store(allow) }

// publicOnlyTransport connects to public addresses only, because users choose
// the links we open. The address is checked as each connection is made, after
// the name is looked up, so redirects and names that point inside are covered.
func publicOnlyTransport() *http.Transport {
	dialer := &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			addr, err := netip.ParseAddrPort(address)
			if err != nil || !(isPublic(addr.Addr()) || allowPrivate.Load()) {
				return ErrPrivateAddress
			}
			return nil
		},
	}
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil // a proxy would make the connection for us, unchecked
	t.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := dialer.DialContext(ctx, network, address)
		if errors.Is(err, ErrPrivateAddress) {
			return nil, ErrPrivateAddress // without the address the name led to
		}
		return conn, err
	}
	return t
}
