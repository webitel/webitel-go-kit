package httpclient

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/webitel/webitel-go-kit/infra/transport/egress"
	"github.com/webitel/webitel-go-kit/infra/transport/internal/dnstest"
	"github.com/webitel/webitel-go-kit/infra/transport/internal/tlstest"
)

// withResolver makes the egress dialer of the client look up names with r.
func withResolver(r *net.Resolver) Option {
	return func(o *options) { o.resolver = r }
}

// fakeProxy is a forward proxy: tunnels go to backend, absolute-form requests to handler.
type fakeProxy struct {
	*httptest.Server

	backend *httptest.Server
	handler http.Handler

	mu    sync.Mutex
	got   []string
	conns []net.Conn
	wg    sync.WaitGroup
}

func newFakeProxy(t *testing.T, backend *httptest.Server, handler http.Handler) *fakeProxy {
	t.Helper()

	p := &fakeProxy{backend: backend, handler: handler}
	p.Server = httptest.NewServer(p)

	t.Cleanup(func() {
		p.Close()

		p.mu.Lock()
		for _, c := range p.conns {
			_ = c.Close()
		}
		p.mu.Unlock()

		p.wg.Wait()
	})

	return p
}

func (p *fakeProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	if r.Method == http.MethodConnect {
		p.got = append(p.got, "CONNECT "+r.Host)
	} else {
		p.got = append(p.got, r.Method+" "+r.URL.String())
	}
	p.mu.Unlock()

	if r.Method != http.MethodConnect {
		p.handler.ServeHTTP(w, r)

		return
	}

	backend, err := net.Dial("tcp", p.backend.Listener.Addr().String())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)

		return
	}

	conn, _, err := http.NewResponseController(w).Hijack()
	if err != nil {
		_ = backend.Close()

		return
	}

	p.mu.Lock()
	p.conns = append(p.conns, conn, backend)
	p.wg.Add(1)
	p.mu.Unlock()

	defer p.wg.Done()

	_, _ = io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n")

	done := make(chan struct{})

	go func() {
		defer close(done)

		_, _ = io.Copy(backend, conn)
		_ = backend.Close()
	}()

	_, _ = io.Copy(conn, backend)
	_ = conn.Close()

	<-done
}

// requests returns what the proxy received, in order.
func (p *fakeProxy) requests() []string {
	p.mu.Lock()
	defer p.mu.Unlock()

	return slices.Clone(p.got)
}

// connects returns the number of CONNECT requests the proxy received.
func (p *fakeProxy) connects() int {
	n := 0

	for _, r := range p.requests() {
		if strings.HasPrefix(r, http.MethodConnect+" ") {
			n++
		}
	}

	return n
}

// proxyRouteEnv is a fake proxy in front of https and http backends, with a fake DNS.
type proxyRouteEnv struct {
	proxy  *fakeProxy
	direct *httptest.Server
	dns    *dnstest.Server
	caFile string
	hits   atomic.Int32
}

func newProxyRouteEnv(t *testing.T) *proxyRouteEnv {
	t.Helper()

	e := &proxyRouteEnv{}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.hits.Add(1)

		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, r.URL.Query().Get("to"), http.StatusFound)

			return
		}

		_, _ = io.WriteString(w, "ok")
	})

	caFile, certFile, keyFile := tlstest.NewCA(t).Write(t, t.TempDir(), "public.test", "flip.test", "internal.test", "xn--e1afmkfd.test")
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	require.NoError(t, err)

	backend := httptest.NewUnstartedServer(h)
	backend.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	backend.StartTLS()
	t.Cleanup(backend.Close)

	e.direct = httptest.NewServer(h)
	t.Cleanup(e.direct.Close)

	e.proxy = newFakeProxy(t, backend, h)
	e.caFile = caFile
	e.dns = dnstest.New(t, map[string][]string{
		"public.test":   {"8.8.8.8"},
		"flip.test":     {"8.8.8.8"},
		"internal.test": {"10.0.0.1"},
		"direct.test":   {"127.0.0.1"},

		// Fullwidth "ｐ": invalid for Punycode, public.test for idna.Lookup.
		"xn--ublic-wr33a.test": {"10.0.0.1"},

		"xn--e1afmkfd.test": {"8.8.8.8"},
	})

	return e
}

// client returns a client that uses the fake DNS and proxies all but direct.test.
func (e *proxyRouteEnv) client(t *testing.T, opts ...Option) *Client {
	t.Helper()

	opts = append([]Option{
		WithProxy(ProxyConfig{HTTPProxy: e.proxy.URL, HTTPSProxy: e.proxy.URL, NoProxy: "direct.test"}),
		withResolver(e.dns.Resolver()),
	}, opts...)

	c, err := New(Config{TLS: TLS{CA: e.caFile}}, opts...)
	require.NoError(t, err)
	t.Cleanup(c.CloseIdleConnections)

	return c
}

// getBody sends GET target and returns the response body.
func getBody(c *Client, target string) (string, error) {
	return getBodyHost(c, target, "")
}

// getBodyHost sends GET target with the Host header host and returns the response body.
func getBodyHost(c *Client, target, host string) (string, error) {
	req, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		return "", err
	}

	req.Host = host

	resp, err := c.Do(req)
	if err != nil {
		return "", err
	}

	b, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	return string(b), err
}

func TestProxyRouteDenied(t *testing.T) {
	tests := []struct {
		name      string
		opts      []Option
		target    string
		host      string
		opaque    string
		wantURL   string // the target when empty
		wantProxy []string
		noDNS     bool
	}{
		{
			name:      "https redirect",
			opts:      []Option{WithEgressPolicy(egress.Policy{})},
			target:    "https://public.test/redirect?to=https://internal.test/",
			wantURL:   "https://internal.test/",
			wantProxy: []string{"CONNECT public.test:443"},
		},
		{
			name:      "http redirect",
			opts:      []Option{WithEgressPolicy(egress.Policy{})},
			target:    "http://public.test/redirect?to=http://internal.test/",
			wantURL:   "http://internal.test/",
			wantProxy: []string{"GET http://public.test/redirect?to=http://internal.test/"},
		},
		{
			name:   "allowed host on another port",
			opts:   []Option{WithEgressPolicy(egress.Policy{Allow: []string{"internal.test:443"}})},
			target: "http://internal.test/",
		},
		{
			name:   "allowed name does not cover another host",
			opts:   []Option{WithEgressPolicy(egress.Policy{Allow: []string{"crm.corp.example", "10.0.0.2"}})},
			target: "https://internal.test/",
		},
		{
			name:   "http host header",
			opts:   []Option{WithEgressPolicy(egress.Policy{})},
			target: "http://public.test/path",
			host:   "internal.test:8080",
		},
		{
			name:   "http host in another idna profile",
			opts:   []Option{WithEgressPolicy(egress.Policy{})},
			target: "http://ｐublic.test/path",
		},
		{
			name:    "http opaque url",
			opts:    []Option{WithEgressPolicy(egress.Policy{})},
			target:  "http://public.test/",
			opaque:  "//internal.test/path",
			wantURL: "http://internal.test/path",
		},
		{
			name:    "retried client",
			opts:    []Option{WithEgressPolicy(egress.Policy{}), WithRetry(fastRetry())},
			target:  "http://internal.test/",
			wantURL: "http://internal.test/",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newProxyRouteEnv(t)
			c := e.client(t, tt.opts...)

			req, err := http.NewRequest(http.MethodGet, tt.target, nil)
			require.NoError(t, err)

			req.Host = tt.host
			req.URL.Opaque = tt.opaque

			resp, err := c.Do(req)
			if resp != nil {
				_ = resp.Body.Close()
			}

			require.ErrorIs(t, err, egress.ErrDenied)

			wantURL := tt.wantURL
			if wantURL == "" {
				u, err := url.Parse(tt.target)
				require.NoError(t, err)

				wantURL = u.String()
			}

			var ue *url.Error
			require.ErrorAs(t, err, &ue)
			assert.Equal(t, wantURL, ue.URL)
			assert.Equal(t, tt.wantProxy, e.proxy.requests())

			if tt.noDNS {
				assert.Zero(t, e.dns.Queries())
			}
		})
	}
}

func TestProxyRouteAllowed(t *testing.T) {
	tests := []struct {
		name      string
		policy    egress.Policy
		target    string
		wantProxy []string
		resolved  bool
	}{
		{
			name:      "https",
			target:    "https://public.test/",
			wantProxy: []string{"CONNECT public.test:443"},
			resolved:  true,
		},
		{
			name:      "http",
			target:    "http://public.test/path",
			wantProxy: []string{"GET http://public.test/path"},
			resolved:  true,
		},
		{
			name:      "idn",
			target:    "https://пример.test/",
			wantProxy: []string{"CONNECT xn--e1afmkfd.test:443"},
			resolved:  true,
		},
		{
			name:      "allowed address",
			policy:    egress.Policy{Allow: []string{"10.0.0.1"}},
			target:    "https://internal.test/",
			wantProxy: []string{"CONNECT internal.test:443"},
			resolved:  true,
		},
		{
			name:      "allowed host",
			policy:    egress.Policy{Allow: []string{"crm.corp.example"}},
			target:    "http://crm.corp.example/",
			wantProxy: []string{"GET http://crm.corp.example/"},
		},
		{
			name:      "allowed host on its port",
			policy:    egress.Policy{Allow: []string{"crm.corp.example:80"}},
			target:    "http://crm.corp.example/",
			wantProxy: []string{"GET http://crm.corp.example/"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newProxyRouteEnv(t)
			c := e.client(t, WithEgressPolicy(tt.policy))

			body, err := getBody(c, tt.target)
			require.NoError(t, err)
			assert.Equal(t, "ok", body)
			assert.Equal(t, tt.wantProxy, e.proxy.requests())

			if tt.resolved {
				assert.NotZero(t, e.dns.Queries())
			} else {
				assert.Zero(t, e.dns.Queries())
			}
		})
	}
}

// TestProxyRoutePerRequest uses HTTP/1.1: over an HTTP/2 tunnel Go skips Transport.Proxy.
func TestProxyRoutePerRequest(t *testing.T) {
	e := newProxyRouteEnv(t)
	c := e.client(t, WithEgressPolicy(egress.Policy{}))

	for range 2 {
		body, err := getBody(c, "https://flip.test/")
		require.NoError(t, err)
		assert.Equal(t, "ok", body)
	}

	require.Equal(t, 1, e.proxy.connects(), "the second request must reuse the tunnel")

	e.dns.Set("flip.test", "10.0.0.1")

	_, err := getBody(c, "https://flip.test/")
	require.ErrorIs(t, err, egress.ErrDenied)
	assert.Equal(t, 1, e.proxy.connects())
	assert.Equal(t, int32(2), e.hits.Load())
}

func TestProxyRouteNoProxy(t *testing.T) {
	tests := []struct {
		name   string
		policy egress.Policy
		denied bool
	}{
		{"allowed", egress.Policy{Allow: []string{"127.0.0.1/32"}}, false},
		{"denied", egress.Policy{}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newProxyRouteEnv(t)
			c := e.client(t, WithEgressPolicy(tt.policy))

			target := "http://direct.test:" + strconv.Itoa(int(serverPort(t, e.direct))) + "/"

			body, err := getBody(c, target)
			if tt.denied {
				require.ErrorIs(t, err, egress.ErrDenied)
				assert.Zero(t, e.hits.Load())
			} else {
				require.NoError(t, err)
				assert.Equal(t, "ok", body)

				// A direct request dials the URL host, whatever its Host header.
				body, err = getBodyHost(c, target, "internal.test:8080")
				require.NoError(t, err)
				assert.Equal(t, "ok", body)
			}

			assert.Empty(t, e.proxy.requests())
			assert.NotZero(t, e.dns.Queries())
		})
	}
}

func TestProxyRouteInternal(t *testing.T) {
	tests := []struct {
		target    string
		wantProxy []string
	}{
		{"https://internal.test/", []string{"CONNECT internal.test:443"}},
		{"http://internal.test/", []string{"GET http://internal.test/"}},
	}
	for _, tt := range tests {
		t.Run(tt.target, func(t *testing.T) {
			e := newProxyRouteEnv(t)
			c := e.client(t, WithInternalTargets())

			body, err := getBody(c, tt.target)
			require.NoError(t, err)
			assert.Equal(t, "ok", body)
			assert.Equal(t, tt.wantProxy, e.proxy.requests())
			assert.Zero(t, e.dns.Queries())
		})
	}
}

func TestProxyRouteForgetsProxy(t *testing.T) {
	tests := []struct {
		name  string
		proxy func(*http.Request) (*url.URL, error)
	}{
		{"direct", func(*http.Request) (*url.URL, error) { return nil, nil }}, //nolint:nilnil // a nil URL means no proxy, as in http.Transport.Proxy
		{"error", func(*http.Request) (*url.URL, error) { return nil, errors.New("proxy settings") }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &proxyRoute{proxy: tt.proxy, dialer: &egress.Dialer{}}

			holder := new(atomic.Pointer[string])
			earlier := "127.0.0.1:3128"
			holder.Store(&earlier)

			req, err := http.NewRequestWithContext(
				context.WithValue(t.Context(), routeKey{}, holder), http.MethodGet, "http://public.test/", nil)
			require.NoError(t, err)

			_, _ = r.proxyFor(req)

			assert.Nil(t, holder.Load())
		})
	}
}

func TestProxiedTarget(t *testing.T) {
	proxy := func(s string) *url.URL {
		u, err := url.Parse(s)
		require.NoError(t, err)

		return u
	}
	httpProxy := proxy("http://p.test:3128")

	tests := []struct {
		name     string
		target   string
		host     string
		opaque   string
		proxy    *url.URL
		wantHost string
		wantPort uint16
		wantErr  error // any error when errAny
		errAny   bool
	}{
		{name: "https names the url", target: "https://public.test/", host: "internal.test", proxy: httpProxy, wantHost: "public.test", wantPort: 443},
		{name: "http names the host header", target: "http://public.test/", host: "internal.test:8080", proxy: httpProxy, wantHost: "internal.test", wantPort: 8080},
		{name: "https proxy names the host header", target: "http://public.test/", host: "internal.test:8080", proxy: proxy("https://p.test"), wantHost: "internal.test", wantPort: 8080},
		{name: "unknown proxy scheme names the host header", target: "http://public.test/", host: "internal.test:8080", proxy: proxy("foo://p.test:1"), wantHost: "internal.test", wantPort: 8080},
		{name: "http without host header", target: "http://public.test:81/", proxy: httpProxy, wantHost: "public.test", wantPort: 81},
		{name: "http keeps the host case", target: "http://public.test/", host: "Internal.Test:8080", proxy: httpProxy, wantHost: "Internal.Test", wantPort: 8080},
		{name: "http host header is punycoded", target: "http://public.test/", host: "ｐublic.test", proxy: httpProxy, wantHost: "xn--ublic-wr33a.test", wantPort: 80},
		{name: "http url is punycoded", target: "http://ｐublic.test/", proxy: httpProxy, wantHost: "xn--ublic-wr33a.test", wantPort: 80},
		{name: "http ipv6 without port", target: "http://public.test/", host: "[fd00::1]", proxy: httpProxy, wantHost: "fd00::1", wantPort: 80},
		{name: "http drops the ipv6 zone", target: "http://public.test/", host: "[fe80::1%en0]:80", proxy: httpProxy, wantHost: "fe80::1", wantPort: 80},
		{name: "http host not punycodable", target: "http://public.test/", host: "xn--ö.test", proxy: httpProxy, errAny: true},
		{name: "http opaque url", target: "http://public.test/", opaque: "//internal.test/path", proxy: httpProxy, wantErr: egress.ErrDenied},
		{name: "socks5 names the url", target: "http://public.test/", host: "internal.test", proxy: proxy("socks5://p.test"), wantHost: "public.test", wantPort: 80},
		{name: "socks5h names the url", target: "http://public.test/", host: "internal.test", proxy: proxy("socks5h://p.test"), wantHost: "public.test", wantPort: 80},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodGet, tt.target, nil)
			require.NoError(t, err)

			req.Host = tt.host
			req.URL.Opaque = tt.opaque

			host, port, err := proxiedTarget(req, tt.proxy)
			switch {
			case tt.wantErr != nil:
				require.ErrorIs(t, err, tt.wantErr)

				return
			case tt.errAny:
				require.Error(t, err)
				assert.NotErrorIs(t, err, egress.ErrDenied)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tt.wantHost, host)
			assert.Equal(t, tt.wantPort, port)
		})
	}
}

func TestTargetPort(t *testing.T) {
	tests := []struct {
		target string
		want   uint16
		err    bool
	}{
		{"http://a.test/", 80, false},
		{"https://a.test/", 443, false},
		{"http://a.test:8080/", 8080, false},
		{"https://[::1]:8443/", 8443, false},
		{"http://a.test:99999/", 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.target, func(t *testing.T) {
			u, err := url.Parse(tt.target)
			require.NoError(t, err)

			got, err := targetPort(u)
			if tt.err {
				require.Error(t, err)
				assert.NotErrorIs(t, err, egress.ErrDenied)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestProxyAddress(t *testing.T) {
	tests := []struct {
		proxy string
		want  string
	}{
		{"http://p.test", "p.test:80"},
		{"https://p.test", "p.test:443"},
		{"socks5://p.test", "p.test:1080"},
		{"http://user:pass@10.0.0.3:3128", "10.0.0.3:3128"},
		{"http://[fd00::1]:3128", "[fd00::1]:3128"},
		{"http://пример.test:3128", "xn--e1afmkfd.test:3128"},
	}
	for _, tt := range tests {
		t.Run(tt.proxy, func(t *testing.T) {
			u, err := url.Parse(tt.proxy)
			require.NoError(t, err)
			assert.Equal(t, tt.want, proxyAddress(u))
		})
	}
}
