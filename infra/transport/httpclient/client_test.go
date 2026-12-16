package httpclient

import (
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/webitel/webitel-go-kit/infra/transport/egress"
	"github.com/webitel/webitel-go-kit/infra/transport/internal/tlstest"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m,
		// TLS files start a provider goroutine that the client cannot stop.
		goleak.IgnoreTopFunction("google.golang.org/grpc/credentials/tls/certprovider/pemfile.(*watcher).run"),
	)
}

func TestNew_Errors(t *testing.T) {
	tests := []struct {
		name string
		cfg  Config
		opts []Option
		want string
	}{
		{"no choice", Config{}, nil, "choose WithEgressPolicy or WithInternalTargets"},
		{"both", Config{}, []Option{WithEgressPolicy(egress.Policy{}), WithInternalTargets()}, "cannot be combined"},
		{"skip verify with CA", Config{TLS: TLS{CA: "ca.pem"}}, []Option{WithInternalTargets(), WithInsecureSkipVerify()}, "WithInsecureSkipVerify"},
		{"invalid policy", Config{}, []Option{WithEgressPolicy(egress.Policy{Allow: []string{"*"}})}, "Policy.Allow"},
		{"negative timeout", Config{DialTimeout: -1}, []Option{WithInternalTargets()}, "DialTimeout"},
		{"missing CA", Config{TLS: TLS{CA: "/nonexistent"}}, []Option{WithInternalTargets()}, "httpclient: "},
		{"invalid proxy", Config{}, []Option{WithInternalTargets(), WithProxy(ProxyConfig{HTTPProxy: "http://user:secret@"})}, "http_proxy"},
		{"proxy scheme", Config{}, []Option{WithEgressPolicy(egress.Policy{}), WithProxy(ProxyConfig{HTTPProxy: "foo://user:secret@p:3128"})}, "unsupported scheme"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := New(tt.cfg, tt.opts...)
			require.Error(t, err)
			assert.Nil(t, c)
			assert.Contains(t, err.Error(), tt.want)
			assert.Contains(t, err.Error(), "httpclient: ")
			assert.NotContains(t, err.Error(), "secret")
		})
	}
}

func TestNew_ErrorsWithTLSFiles(t *testing.T) {
	caFile, certFile, keyFile := tlstest.NewCA(t).Write(t, t.TempDir(), "localhost")
	cfg := Config{TLS: TLS{CA: caFile, Cert: certFile, Key: keyFile}}
	proxyFile := filepath.Join(t.TempDir(), "proxy.yaml")
	writeProxyFile(t, proxyFile, "http_proxy: http://user:secret@p:3128\nno_proxy: 10.0.0.0/33\n")

	tests := []struct {
		name string
		opts []Option
		want string
	}{
		{"negative redirects", []Option{WithInternalTargets(), WithRedirects(-1)}, "WithRedirects"},
		{"invalid retry policy", []Option{WithInternalTargets(), WithRetry(RetryPolicy{MaxAttempts: -1})}, "MaxAttempts"},
		{"invalid proxy file", []Option{WithInternalTargets(), WithProxy(ProxyConfig{File: proxyFile})}, "no_proxy"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			defer goleak.VerifyNone(t, goleak.IgnoreCurrent())

			c, err := New(cfg, tt.opts...)
			require.Error(t, err)
			assert.Nil(t, c)
			assert.Contains(t, err.Error(), tt.want)
			assert.NotContains(t, err.Error(), "secret")
		})
	}
}

func TestNew_Defaults(t *testing.T) {
	var o options
	WithInternalTargets()(&o)

	cfg, err := Config{}.withDefaults()
	require.NoError(t, err)
	tr, _, err := newTransport(cfg, &o)
	require.NoError(t, err)

	assert.Equal(t, 10*time.Second, cfg.DialTimeout)
	assert.Equal(t, 10*time.Second, tr.TLSHandshakeTimeout)
	assert.Equal(t, 30*time.Second, tr.ResponseHeaderTimeout)
	assert.Equal(t, 90*time.Second, tr.IdleConnTimeout)
	assert.Nil(t, tr.Proxy)
	assert.True(t, tr.ForceAttemptHTTP2)

	c, err := New(Config{}, WithInternalTargets())
	require.NoError(t, err)
	assert.Zero(t, c.Timeout)
}

func TestNew_TLSOptions(t *testing.T) {
	var o options
	WithInternalTargets()(&o)
	WithInsecureSkipVerify()(&o)
	WithTLSRenegotiation()(&o)

	tr, _, err := newTransport(Config{}, &o)
	require.NoError(t, err)
	assert.True(t, tr.TLSClientConfig.InsecureSkipVerify)
	assert.Equal(t, tls.RenegotiateFreelyAsClient, tr.TLSClientConfig.Renegotiation)
}

func TestNew_EgressDenies(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
	}))
	defer srv.Close()

	c, err := New(Config{}, WithEgressPolicy(egress.Policy{}))
	require.NoError(t, err)

	resp, err := c.Get(srv.URL)
	if resp != nil {
		_ = resp.Body.Close()
	}
	require.ErrorIs(t, err, egress.ErrDenied)
	assert.Zero(t, hits.Load())

	c, err = New(Config{}, WithInternalTargets())
	require.NoError(t, err)

	resp, err = c.Get(srv.URL)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.EqualValues(t, 1, hits.Load())
}

func TestNew_UserAgent(t *testing.T) {
	tests := []struct {
		name   string
		header []string // nil leaves User-Agent unset
		want   string
	}{
		{"default", nil, "flow/26.02"},
		{"own", []string{"custom/1"}, "custom/1"},
		{"explicit empty", []string{""}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got string
			srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				got = r.Header.Get("User-Agent")
			}))
			defer srv.Close()

			c, err := New(Config{}, WithInternalTargets(), WithUserAgent("flow/26.02"))
			require.NoError(t, err)

			req, err := http.NewRequest(http.MethodGet, srv.URL, nil)
			require.NoError(t, err)
			if tt.header != nil {
				req.Header["User-Agent"] = tt.header
			}
			resp, err := c.Do(req)
			require.NoError(t, err)
			_ = resp.Body.Close()

			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.header, req.Header.Values("User-Agent"))
		})
	}
}

func TestNew_ProxyFileReadOnce(t *testing.T) {
	file := filepath.Join(t.TempDir(), "proxy.yaml")
	writeProxyFile(t, file, "http_proxy: http://a:3128\n")

	var o options
	WithInternalTargets()(&o)
	WithProxy(ProxyConfig{File: file})(&o)
	require.NoError(t, o.validate(Config{}))

	// New starts the settings that validate loaded, without a second read.
	writeProxyFile(t, file, "no_proxy: 10.0.0.0/33\n")

	s := startProxySettings(o.proxyLoaded, *o.proxy, testLogger(nil), func() {})
	defer s.stop()

	assert.Equal(t, "http://a:3128", proxyOf(t, s, "http://a.test/"))
}

func TestNew_Proxy(t *testing.T) {
	var got atomic.Pointer[string]

	proxy := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		u := r.URL.String()
		got.Store(&u)
	}))
	defer proxy.Close()

	c, err := New(Config{}, WithInternalTargets(), WithProxy(ProxyConfig{HTTPProxy: proxy.URL}))
	require.NoError(t, err)

	resp, err := c.Get("http://target.test/path")
	require.NoError(t, err)

	_ = resp.Body.Close()

	assert.Equal(t, http.StatusOK, resp.StatusCode)
	require.NotNil(t, got.Load())
	assert.Equal(t, "http://target.test/path", *got.Load())
}

func TestNew_ProxyFileClosesIdleConnections(t *testing.T) {
	setProxyRefresh(t, 10*time.Millisecond)

	// Registered first, so it runs after the other cleanups.
	ignore := goleak.IgnoreCurrent()

	t.Cleanup(func() { goleak.VerifyNone(t, ignore) })

	var opened, closed atomic.Int32

	proxy := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	proxy.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		switch s { //nolint:exhaustive // only opened and closed conns are counted
		case http.StateNew:
			opened.Add(1)
		case http.StateClosed:
			closed.Add(1)
		}
	}
	proxy.Start()
	t.Cleanup(proxy.Close)

	file := filepath.Join(t.TempDir(), "proxy.yaml")
	writeProxyFile(t, file, "http_proxy: "+proxy.URL+"\n")

	c, stop, err := newClient(Config{}, WithInternalTargets(), WithLogger(testLogger(nil)), WithProxy(ProxyConfig{File: file}))
	require.NoError(t, err)
	t.Cleanup(stop)

	get := func() {
		t.Helper()

		resp, err := c.Get("http://target.test/")
		require.NoError(t, err)

		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}

	get()
	get()
	require.Equal(t, int32(1), opened.Load(), "the second request reuses the idle connection")

	writeProxyFile(t, file, "http_proxy: "+proxy.URL+"\nno_proxy: other.test\n")
	require.Eventually(t, func() bool { return closed.Load() == 1 }, 5*time.Second, 5*time.Millisecond)

	get()
	assert.Equal(t, int32(2), opened.Load())
}

func TestClient_RedactsErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	addr := srv.URL + "/verify?secret=s3cr3t"
	srv.Close()

	c, err := New(Config{}, WithInternalTargets())
	require.NoError(t, err)

	tests := []struct {
		name string
		call func() (*http.Response, error)
	}{
		{"Do", func() (*http.Response, error) {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, addr, nil)
			require.NoError(t, err)

			return c.Do(req)
		}},
		{"Get", func() (*http.Response, error) { return c.Get(addr) }},
		{"Head", func() (*http.Response, error) { return c.Head(addr) }},
		{"Post", func() (*http.Response, error) { return c.Post(addr, "text/plain", strings.NewReader("x")) }},
		{"PostForm", func() (*http.Response, error) { return c.PostForm(addr, url.Values{"a": {"b"}}) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, err := tt.call()
			if resp != nil {
				_ = resp.Body.Close()
			}

			require.Error(t, err)
			assert.NotContains(t, err.Error(), "s3cr3t")
			assert.Contains(t, err.Error(), "secret=REDACTED")

			var opErr *net.OpError
			assert.ErrorAs(t, err, &opErr)
		})
	}
}
