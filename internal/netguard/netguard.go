// Package netguard is the transport half of offline mode (m7-d6,
// D-m7-d6-network-guard). config.MayCallEndpoint judges the text of a base_url;
// this package judges what the connection actually reaches, which closes two gaps
// the text rule cannot: a name such as "localhost" that the system resolver turns
// into a remote address (an /etc/hosts entry), and a proxy taking a request that
// the text rule thought was local.
//
// It is a leaf: it imports the standard library only, so internal/app and
// cmd/kirsch can build a guarded HTTP client without any adapter importing it.
package netguard

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"syscall"
)

// Transport returns a new *http.Transport for the HTTP clients that make Kirsch's
// own requests in offline mode. It is a clone of http.DefaultTransport (so the
// timeouts, HTTP/2 and connection pooling are the ones Go gives every client)
// with two changes:
//
//   - Proxy is nil, so HTTP_PROXY, HTTPS_PROXY and ALL_PROXY are never read and no
//     request is sent to a proxy, whatever the spelling of the host.
//   - Connections are made by a dialer whose Control func refuses any address that
//     is not a loopback IP (see refuseNonLoopback).
//
// Each call returns a transport of its own, so a caller may keep one for a client
// and the transport's idle connections are not shared with any other client.
func Transport() *http.Transport {
	return newTransport(&net.Dialer{})
}

// newTransport is Transport with the dialer supplied, so a test can give the
// dialer a resolver that needs no network. It sets d.Control, replacing any value
// the caller put there, because the loopback check must always run.
func newTransport(d *net.Dialer) *http.Transport {
	var t *http.Transport
	if dt, ok := http.DefaultTransport.(*http.Transport); ok {
		t = dt.Clone()
	} else {
		// http.DefaultTransport is a package variable; if a program has replaced it
		// with another RoundTripper there is nothing to clone. Start from the same
		// settings the standard library uses.
		t = &http.Transport{ForceAttemptHTTP2: true}
	}
	t.Proxy = nil
	d.Control = refuseNonLoopback
	t.DialContext = d.DialContext
	return t
}

// refuseNonLoopback is a net.Dialer Control func. The dialer calls it once per
// candidate address, after the name is resolved and before the socket connects,
// so it sees the IP that would be reached ("ip:port") and a refusal sends no
// packet. It returns nil for a loopback IP (127.0.0.0/8 or ::1, an IPv4-mapped
// form of 127.0.0.0/8 included) and an error for anything else: 0.0.0.0 and ::
// (unspecified, and on some systems routed to this host but not loopback),
// every other IP, and an address that does not parse as an IP and port, since
// anything it cannot judge is refused. The error text names offline mode and the
// address; it holds no request data and never a key.
func refuseNonLoopback(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil || !ap.Addr().Unmap().IsLoopback() {
		return fmt.Errorf("offline: refusing to connect to %s (not a loopback address)", address)
	}
	return nil
}
