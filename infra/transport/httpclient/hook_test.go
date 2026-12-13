package httpclient

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

// restoreDefaultTransport restores http.DefaultTransport and its Proxy after the test.
func restoreDefaultTransport(t *testing.T) *http.Transport {
	t.Helper()

	rt := http.DefaultTransport
	tr, ok := rt.(*http.Transport)
	require.True(t, ok)

	proxy := tr.Proxy
	t.Cleanup(func() {
		http.DefaultTransport = rt
		tr.Proxy = proxy
		tr.CloseIdleConnections()
	})

	return tr
}

func TestHookDefaultTransport(t *testing.T) {
	var got atomic.Pointer[string]
	proxy := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		u := r.URL.String()
		got.Store(&u)
	}))
	defer proxy.Close()

	file := filepath.Join(t.TempDir(), "proxy.yaml")
	writeProxyFile(t, file, "http_proxy: "+proxy.URL+"\n")

	tests := []struct {
		name string
		cfg  ProxyConfig
	}{
		{name: "field", cfg: ProxyConfig{HTTPProxy: proxy.URL}},
		{name: "file", cfg: ProxyConfig{File: file}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Registered first, so it runs after the other cleanups.
			ignore := goleak.IgnoreCurrent()
			t.Cleanup(func() { goleak.VerifyNone(t, ignore) })

			restoreDefaultTransport(t)
			got.Store(nil)

			stop, err := hookDefaultTransport(tt.cfg, nil)
			require.NoError(t, err)
			t.Cleanup(stop)

			resp, err := http.Get("http://a.test/path")
			require.NoError(t, err)
			_ = resp.Body.Close()

			assert.Equal(t, http.StatusOK, resp.StatusCode)
			require.NotNil(t, got.Load())
			assert.Equal(t, "http://a.test/path", *got.Load())
		})
	}
}

func TestHookDefaultTransport_Errors(t *testing.T) {
	t.Run("not a transport", func(t *testing.T) {
		restoreDefaultTransport(t)
		http.DefaultTransport = http.NewFileTransport(http.Dir(t.TempDir()))

		require.ErrorContains(t, HookDefaultTransport(ProxyConfig{}, nil), "http.DefaultTransport")
	})

	t.Run("invalid settings", func(t *testing.T) {
		tr := restoreDefaultTransport(t)
		before := reflect.ValueOf(tr.Proxy).Pointer()

		require.Error(t, HookDefaultTransport(ProxyConfig{HTTPProxy: "ftp://proxy:21"}, nil))
		assert.Equal(t, before, reflect.ValueOf(tr.Proxy).Pointer())
	})
}
