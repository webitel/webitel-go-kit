package httpclient

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"golang.org/x/net/http/httpguts"
	"golang.org/x/net/idna"

	"github.com/webitel/webitel-go-kit/infra/transport/egress"
)

var defaultPorts = map[string]string{"http": "80", "https": "443", "socks5": "1080", "socks5h": "1080"}

type proxyRoute struct {
	next   *http.Transport
	proxy  func(*http.Request) (*url.URL, error)
	dialer *egress.Dialer
}

type routeKey struct{}

func routeThroughProxy(t *http.Transport, d *egress.Dialer, proxy func(*http.Request) (*url.URL, error)) http.RoundTripper {
	r := &proxyRoute{next: t, proxy: proxy, dialer: d}
	t.Proxy = r.proxyFor
	t.DialContext = r.dial

	return r
}

func (r *proxyRoute) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx := context.WithValue(req.Context(), routeKey{}, new(atomic.Pointer[string]))

	return r.next.RoundTrip(req.WithContext(ctx))
}

func (r *proxyRoute) CloseIdleConnections() { r.next.CloseIdleConnections() }

func (r *proxyRoute) proxyFor(req *http.Request) (*url.URL, error) {
	chosen, _ := req.Context().Value(routeKey{}).(*atomic.Pointer[string])
	if chosen != nil {
		chosen.Store(nil)
	}

	u, err := r.proxy(req)
	if err != nil || u == nil {
		return u, err
	}

	host, port, err := proxiedTarget(req, u)
	if err != nil {
		return nil, err
	}

	if err := r.check(req.Context(), host, port); err != nil {
		return nil, err
	}

	if chosen != nil {
		addr := proxyAddress(u)
		chosen.Store(&addr)
	}

	return u, nil
}

func proxiedTarget(req *http.Request, u *url.URL) (string, uint16, error) {
	target := req.URL

	if req.URL.Scheme == "http" && u.Scheme != "socks5" && u.Scheme != "socks5h" {
		// Go writes an opaque URL into the request line as is, so it cannot be checked.
		if req.URL.Opaque != "" {
			return "", 0, fmt.Errorf("httpclient: %w: opaque url through a proxy", egress.ErrDenied)
		}

		// The request line carries req.Host, not req.URL.Host.
		h := req.Host
		if h == "" {
			h = req.URL.Host
		}

		ascii, err := httpguts.PunycodeHostPort(h)
		if err != nil {
			return "", 0, fmt.Errorf("httpclient: invalid host %q: %w", h, err)
		}

		target = &url.URL{Scheme: req.URL.Scheme, Host: removeZone(ascii)}
	}

	port, err := targetPort(target)
	if err != nil {
		return "", 0, err
	}

	return asciiHost(target), port, nil
}

// removeZone removes the zone of an IPv6 literal in hostport, as Go does in the request line.
func removeZone(hostport string) string {
	if !strings.HasPrefix(hostport, "[") {
		return hostport
	}

	i := strings.LastIndex(hostport, "]")
	if i < 0 {
		return hostport
	}

	j := strings.LastIndex(hostport[:i], "%")
	if j < 0 {
		return hostport
	}

	return hostport[:j] + hostport[i:]
}

func (r *proxyRoute) check(ctx context.Context, host string, port uint16) error {
	p := r.dialer.Policy

	if !p.AllowsHost(host) {
		_, err := r.dialer.Resolve(ctx, host, port)

		return err
	}

	if len(p.Ports) > 0 && !slices.Contains(p.Ports, port) {
		return fmt.Errorf("httpclient: %w: port %d", egress.ErrDenied, port)
	}

	return nil
}

func (r *proxyRoute) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	if p, ok := ctx.Value(routeKey{}).(*atomic.Pointer[string]); ok {
		if proxy := p.Load(); proxy != nil && *proxy == addr {
			return r.dialer.Dialer.DialContext(ctx, network, addr)
		}
	}

	return r.dialer.DialContext(ctx, network, addr)
}

func targetPort(u *url.URL) (uint16, error) {
	p := u.Port()
	if p == "" {
		p = defaultPorts[u.Scheme]
	}

	n, err := strconv.ParseUint(p, 10, 16)
	if err != nil {
		return 0, fmt.Errorf("httpclient: invalid port %q in %q", p, u.Host)
	}

	return uint16(n), nil
}

func proxyAddress(u *url.URL) string {
	p := u.Port()
	if p == "" {
		p = defaultPorts[u.Scheme]
	}

	return net.JoinHostPort(asciiHost(u), p)
}

func asciiHost(u *url.URL) string {
	h := u.Hostname()
	if !isASCII(h) {
		if a, err := idna.Lookup.ToASCII(h); err == nil {
			return a
		}
	}

	return h
}

func isASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}

	return true
}
