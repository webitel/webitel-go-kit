package httpclient

import (
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/webitel/webitel-go-kit/infra/transport/egress"
)

func serverPort(t *testing.T, s *httptest.Server) uint16 {
	t.Helper()

	u, err := url.Parse(s.URL)
	require.NoError(t, err)
	p, err := strconv.ParseUint(u.Port(), 10, 16)
	require.NoError(t, err)

	return uint16(p)
}

func redirectTo(location string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, location, http.StatusFound)
	})
}

func TestRedirectDenied(t *testing.T) {
	var hits atomic.Int32
	b := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	t.Cleanup(b.Close)

	var location atomic.Value
	var aHits atomic.Int32
	a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		aHits.Add(1)
		http.Redirect(w, r, location.Load().(string), http.StatusFound)
	}))
	t.Cleanup(a.Close)

	c, err := New(Config{}, WithEgressPolicy(egress.Policy{
		Allow: []string{"127.0.0.1/32"},
		Ports: []uint16{serverPort(t, a)},
	}))
	require.NoError(t, err)

	tests := []struct {
		name     string
		location string
	}{
		{"port not allowed", b.URL + "/"},
		{"metadata address", "http://169.254.169.254/latest/meta-data/"},
		{"ipv6 loopback", "http://[::1]:" + strconv.Itoa(int(serverPort(t, b))) + "/"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			location.Store(tt.location)
			aHits.Store(0)

			resp, err := c.Get(a.URL)
			if resp != nil {
				_ = resp.Body.Close()
			}
			require.Error(t, err)
			assert.ErrorIs(t, err, egress.ErrDenied)
			var ue *url.Error
			require.ErrorAs(t, err, &ue)
			assert.Equal(t, tt.location, ue.URL)
			assert.Equal(t, int32(1), aHits.Load())
		})
	}

	assert.Zero(t, hits.Load())
}

func TestRedirectPolicy(t *testing.T) {
	t.Run("too many redirects", func(t *testing.T) {
		var n atomic.Int32
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/"+strconv.Itoa(int(n.Add(1))), http.StatusFound)
		}))
		t.Cleanup(s.Close)

		c, err := New(Config{}, WithInternalTargets())
		require.NoError(t, err)

		resp, err := c.Get(s.URL)
		if resp != nil {
			_ = resp.Body.Close()
		}
		require.Error(t, err)
		assert.Contains(t, err.Error(), "stopped after 5 redirects")
		assert.Equal(t, int32(6), n.Load())
	})

	t.Run("custom limit", func(t *testing.T) {
		var n atomic.Int32
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/"+strconv.Itoa(int(n.Add(1))), http.StatusFound)
		}))
		t.Cleanup(s.Close)

		c, err := New(Config{}, WithInternalTargets(), WithRedirects(2))
		require.NoError(t, err)

		resp, err := c.Get(s.URL)
		if resp != nil {
			_ = resp.Body.Close()
		}
		require.Error(t, err)
		assert.Contains(t, err.Error(), "stopped after 2 redirects")
		assert.Equal(t, int32(3), n.Load())
	})

	t.Run("zero returns the redirect", func(t *testing.T) {
		s := httptest.NewServer(redirectTo("/elsewhere"))
		t.Cleanup(s.Close)

		c, err := New(Config{}, WithInternalTargets(), WithRedirects(0))
		require.NoError(t, err)

		resp, err := c.Get(s.URL)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		assert.Equal(t, http.StatusFound, resp.StatusCode)
	})

	t.Run("negative is an error", func(t *testing.T) {
		c, err := New(Config{}, WithInternalTargets(), WithRedirects(-1))
		require.Error(t, err)
		assert.Nil(t, c)
		assert.Contains(t, err.Error(), "WithRedirects")
	})

	t.Run("https to http", func(t *testing.T) {
		var hits atomic.Int32
		plain := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
		t.Cleanup(plain.Close)
		s := httptest.NewTLSServer(redirectTo(plain.URL))
		t.Cleanup(s.Close)

		c, err := New(Config{}, WithInternalTargets(), WithInsecureSkipVerify())
		require.NoError(t, err)

		resp, err := c.Get(s.URL)
		if resp != nil {
			_ = resp.Body.Close()
		}
		require.ErrorIs(t, err, ErrInsecureRedirect)
		assert.Zero(t, hits.Load())
	})
}

func TestRedirectSensitiveHeaders(t *testing.T) {
	var got atomic.Value
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/to-localhost":
			http.Redirect(w, r, "http://localhost:"+portOf(r)+"/end", http.StatusFound)
		case "/to-same":
			http.Redirect(w, r, "http://127.0.0.1:"+portOf(r)+"/end", http.StatusFound)
		case "/back":
			http.Redirect(w, r, "http://localhost:"+portOf(r)+"/return", http.StatusFound)
		case "/return":
			http.Redirect(w, r, "http://127.0.0.1:"+portOf(r)+"/end", http.StatusFound)
		default:
			got.Store(r.Header.Values("X-Token"))
		}
	}))
	t.Cleanup(s.Close)

	c, err := New(Config{}, WithInternalTargets(), WithSensitiveHeaders("x-token"))
	require.NoError(t, err)

	tests := []struct {
		name string
		path string
		want []string
	}{
		{"same host keeps", "/to-same", []string{"secret"}},
		{"other host drops", "/to-localhost", nil},
		{"back to the first host stays dropped", "/back", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got.Store([]string(nil))

			req, err := http.NewRequest(http.MethodGet, s.URL+tt.path, nil)
			require.NoError(t, err)
			req.Header.Set("X-Token", "secret")

			resp, err := c.Do(req)
			require.NoError(t, err)
			_ = resp.Body.Close()

			assert.Equal(t, tt.want, got.Load())
		})
	}
}

func portOf(r *http.Request) string {
	_, p, _ := net.SplitHostPort(r.Host)
	return p
}
