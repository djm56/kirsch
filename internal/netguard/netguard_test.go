package netguard

import (
	"context"
	"encoding/binary"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// proxyHits counts the requests the recording proxy set up by TestMain received.
var proxyHits atomic.Int64

// TestMain points every proxy variable at a recording server before any test
// runs. Go reads the proxy environment once per process, the first time a
// transport asks for it, so t.Setenv in a test could be too late; setting it here
// makes the proxy tests independent of order.
func TestMain(m *testing.M) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		w.WriteHeader(http.StatusTeapot)
	}))
	for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy", "ALL_PROXY", "all_proxy"} {
		_ = os.Setenv(k, proxy.URL)
	}
	for _, k := range []string{"NO_PROXY", "no_proxy"} {
		_ = os.Unsetenv(k)
	}
	code := m.Run()
	proxy.Close()
	os.Exit(code)
}

// fakeDNS starts a UDP DNS server on 127.0.0.1 that answers every A query with
// the one address in answers[name] (names are lowercase and end in a dot) and
// every other query with an empty answer. It returns a resolver that asks only
// that server, so a test resolves names with no network and no /etc/hosts edit.
func fakeDNS(t *testing.T, answers map[string]string) *net.Resolver {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	go func() {
		buf := make([]byte, 512)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			if resp := dnsReply(buf[:n], answers); resp != nil {
				_, _ = pc.WriteTo(resp, from)
			}
		}
	}()
	return &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "udp", pc.LocalAddr().String())
		},
	}
}

// dnsReply builds the answer to one DNS query: the header and question echoed, and
// one A record when the query is for an A record of a name in answers. A query it
// cannot parse gets nil (no reply).
func dnsReply(q []byte, answers map[string]string) []byte {
	if len(q) < 12 {
		return nil
	}
	// Walk the question name: length-prefixed labels ending in a zero byte.
	i := 12
	var name strings.Builder
	for {
		if i >= len(q) {
			return nil
		}
		l := int(q[i])
		i++
		if l == 0 {
			break
		}
		if i+l > len(q) {
			return nil
		}
		name.Write(q[i : i+l])
		name.WriteByte('.')
		i += l
	}
	if i+4 > len(q) {
		return nil
	}
	qtype := binary.BigEndian.Uint16(q[i : i+2])
	i += 4 // type and class
	resp := append([]byte(nil), q[:i]...)
	resp[2], resp[3] = 0x81, 0x80 // response, recursion desired and available, no error
	binary.BigEndian.PutUint16(resp[4:], 1)
	binary.BigEndian.PutUint16(resp[6:], 0)
	binary.BigEndian.PutUint16(resp[8:], 0)
	binary.BigEndian.PutUint16(resp[10:], 0)
	ip := net.ParseIP(answers[strings.ToLower(name.String())]).To4()
	if qtype != 1 || ip == nil {
		return resp
	}
	binary.BigEndian.PutUint16(resp[6:], 1)
	resp = append(resp, 0xc0, 0x0c, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4)
	return append(resp, ip...)
}

// TestRefuseNonLoopback: the Control func allows every loopback IP, refuses every
// other address, and refuses text it cannot parse. 0.0.0.0 is refused on purpose:
// it is not a loopback address (it means "any address of this host" and a connect
// to it is routed to the local host on some systems only), so offline mode, which
// allows loopback and nothing else, refuses it.
func TestRefuseNonLoopback(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:80", "127.5.6.7:80", "[::1]:80", "[::ffff:127.0.0.1]:80"} {
		if err := refuseNonLoopback("tcp", addr, nil); err != nil {
			t.Errorf("%s: refused: %v", addr, err)
		}
	}
	for _, addr := range []string{"192.0.2.1:443", "[2001:db8::1]:443", "0.0.0.0:80", "[::]:80", "10.0.0.1:80", "128.0.0.1:80", "localhost:80", "not-an-address", ""} {
		err := refuseNonLoopback("tcp", addr, nil)
		if err == nil {
			t.Errorf("%s: allowed", addr)
			continue
		}
		if want := "offline: refusing to connect to " + addr + " (not a loopback address)"; err.Error() != want {
			t.Errorf("%s: error = %q, want %q", addr, err, want)
		}
	}
}

// TestTransportHasNoProxy: the transport reads no proxy settings.
func TestTransportHasNoProxy(t *testing.T) {
	tr := Transport()
	if tr.Proxy != nil {
		t.Error("Proxy is set; offline mode must not read the proxy environment")
	}
	if tr.DialContext == nil {
		t.Error("DialContext is nil; the loopback check would not run")
	}
}

// TestTransportReachesALoopbackServer: a loopback server is reachable, by IP.
func TestTransportReachesALoopbackServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(srv.Close)
	c := &http.Client{Transport: Transport(), Timeout: 5 * time.Second}
	resp, err := c.Get(srv.URL)
	if err != nil {
		t.Fatalf("GET %s: %v", srv.URL, err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}
}

// TestTransportRefusesAnIPLiteralThatIsNotLoopback: no resolver is involved; the
// refusal is the Control func's, before any connect.
func TestTransportRefusesAnIPLiteralThatIsNotLoopback(t *testing.T) {
	c := &http.Client{Transport: Transport(), Timeout: 5 * time.Second}
	_, err := c.Get("http://192.0.2.1:8080/v1/models")
	if err == nil || !strings.Contains(err.Error(), "offline: refusing to connect to 192.0.2.1:8080 (not a loopback address)") {
		t.Fatalf("err = %v, want the offline refusal", err)
	}
}

// TestTransportRefusesANameThatResolvesElsewhere: a name the resolver turns into a
// non-loopback address is refused at connect, with an error that names the
// address. Nothing is listening at 192.0.2.1 (a documentation address), so the
// proof that no connect was tried is the error text: it comes from the Control
// func, which runs before the socket connects, and not from a dial failure.
func TestTransportRefusesANameThatResolvesElsewhere(t *testing.T) {
	res := fakeDNS(t, map[string]string{"elsewhere.test.": "192.0.2.1"})
	c := &http.Client{Transport: newTransport(&net.Dialer{Resolver: res}), Timeout: 5 * time.Second}
	_, err := c.Get("http://elsewhere.test.:8080/v1/models")
	if err == nil || !strings.Contains(err.Error(), "offline: refusing to connect to 192.0.2.1:8080 (not a loopback address)") {
		t.Fatalf("err = %v, want the offline refusal naming 192.0.2.1:8080", err)
	}
}

// TestTransportAllowsANameThatResolvesToLoopback is the positive control for the
// test above: the same resolver, a name that resolves to 127.0.0.1, reaches the
// server. It shows the refusal above comes from the address and not from the
// resolver set-up.
func TestTransportAllowsANameThatResolvesToLoopback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(srv.Close)
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	res := fakeDNS(t, map[string]string{"here.test.": "127.0.0.1"})
	c := &http.Client{Transport: newTransport(&net.Dialer{Resolver: res}), Timeout: 5 * time.Second}
	resp, err := c.Get("http://here.test.:" + port + "/")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	_ = resp.Body.Close()
}

// TestTransportIgnoresTheProxyEnvironment: TestMain set every proxy variable to a
// recording server. A request to a name that is not exempt from the proxy rule
// (any name but lowercase "localhost" or an IP) goes to the proxy with
// ProxyFromEnvironment, and goes straight to the server with the guarded
// transport. The same request through a plain clone of the default transport is
// the control: it must reach the proxy, or the environment was not in effect.
func TestTransportIgnoresTheProxyEnvironment(t *testing.T) {
	var direct atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { direct.Add(1) }))
	t.Cleanup(srv.Close)
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	res := fakeDNS(t, map[string]string{"viaproxy.test.": "127.0.0.1"})
	url := "http://viaproxy.test.:" + port + "/"

	// Control: the default settings send this request to the proxy.
	ctl := http.DefaultTransport.(*http.Transport).Clone()
	ctl.DialContext = (&net.Dialer{Resolver: res}).DialContext
	before := proxyHits.Load()
	if resp, err := (&http.Client{Transport: ctl, Timeout: 5 * time.Second}).Get(url); err == nil {
		_ = resp.Body.Close()
	}
	if proxyHits.Load() == before {
		t.Fatal("control: the proxy saw nothing, so the proxy environment is not in effect and this test proves nothing")
	}

	before, directBefore := proxyHits.Load(), direct.Load()
	c := &http.Client{Transport: newTransport(&net.Dialer{Resolver: res}), Timeout: 5 * time.Second}
	resp, err := c.Get(url)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	_ = resp.Body.Close()
	if got := proxyHits.Load() - before; got != 0 {
		t.Errorf("proxy saw %d requests from the guarded transport, want 0", got)
	}
	if got := direct.Load() - directBefore; got != 1 {
		t.Errorf("server saw %d direct requests, want 1", got)
	}
}
