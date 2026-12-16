package httpclient

import (
	"bytes"
	"compress/gzip"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/webitel/webitel-go-kit/infra/transport/egress"
)

var loopbackPolicy = egress.Policy{Allow: []string{"127.0.0.1/32"}}

func TestLimit(t *testing.T) {
	tests := []struct {
		name          string
		limit         int64
		size          int
		contentLength bool
		wantDoErr     bool
		wantReadErr   bool
	}{
		{"at limit", 10, 10, true, false, false},
		{"over limit with content length", 10, 11, true, true, false},
		{"over limit chunked", 10, 11, false, false, true},
		{"no limit", 0, 1 << 20, true, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tt.contentLength {
					w.Header().Set("Content-Length", strconv.Itoa(tt.size))
				}
				_, _ = w.Write(bytes.Repeat([]byte("a"), tt.size))
				if !tt.contentLength {
					w.(http.Flusher).Flush()
				}
			}))
			defer srv.Close()

			c, err := New(Config{}, WithInternalTargets(), WithMaxResponseBytes(tt.limit))
			require.NoError(t, err)

			resp, err := c.Get(srv.URL)
			if tt.wantDoErr {
				require.ErrorIs(t, err, ErrResponseTooLarge)
				return
			}
			require.NoError(t, err)
			defer func() { _ = resp.Body.Close() }()

			body, err := io.ReadAll(resp.Body)
			if tt.wantReadErr {
				require.ErrorIs(t, err, ErrResponseTooLarge)
				_, err = resp.Body.Read(make([]byte, 1))
				require.ErrorIs(t, err, ErrResponseTooLarge)
				return
			}
			require.NoError(t, err)
			assert.Len(t, body, tt.size)
		})
	}
}

func gzipBombServer(t *testing.T, size int) *httptest.Server {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		zw := gzip.NewWriter(w)
		chunk := make([]byte, 1<<20)
		for n := 0; n < size; n += len(chunk) {
			if _, err := zw.Write(chunk); err != nil {
				return
			}
		}
		_ = zw.Close()
	}))
	t.Cleanup(srv.Close)

	return srv
}

func TestLimitGzip(t *testing.T) {
	srv := gzipBombServer(t, 64<<20)

	c, err := New(Config{}, WithEgressPolicy(loopbackPolicy))
	require.NoError(t, err)

	resp, err := c.Get(srv.URL)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	_, err = io.ReadAll(resp.Body)
	require.ErrorIs(t, err, ErrResponseTooLarge)
}

func TestLimitDefaults(t *testing.T) {
	const limit = 32 << 20

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(limit+1))
		chunk := make([]byte, 1<<20)
		for n := 0; n < limit+1; n += len(chunk) {
			if _, err := w.Write(chunk[:min(len(chunk), limit+1-n)]); err != nil {
				return
			}
		}
	}))
	defer srv.Close()

	t.Run("policy", func(t *testing.T) {
		c, err := New(Config{}, WithEgressPolicy(loopbackPolicy))
		require.NoError(t, err)

		_, err = c.Get(srv.URL)
		require.ErrorIs(t, err, ErrResponseTooLarge)
	})

	t.Run("internal", func(t *testing.T) {
		c, err := New(Config{}, WithInternalTargets())
		require.NoError(t, err)

		resp, err := c.Get(srv.URL)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()

		n, err := io.Copy(io.Discard, resp.Body)
		require.NoError(t, err)
		assert.EqualValues(t, limit+1, n)
	})
}

func TestCloseIdleConnections(t *testing.T) {
	var closed atomic.Int32

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateClosed {
			closed.Add(1)
		}
	}
	srv.Start()
	defer srv.Close()

	c, err := New(Config{}, WithInternalTargets(), WithUserAgent("test"), WithMaxResponseBytes(1<<20), WithRetry(RetryPolicy{}))
	require.NoError(t, err)

	resp, err := c.Get(srv.URL)
	require.NoError(t, err)
	_, err = io.Copy(io.Discard, resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Zero(t, closed.Load())

	c.CloseIdleConnections()

	assert.Eventually(t, func() bool { return closed.Load() == 1 }, 2*time.Second, 10*time.Millisecond)
}

func TestLimitNoBody(t *testing.T) {
	tests := []struct {
		name   string
		method string
		status int
	}{
		{"head", http.MethodHead, http.StatusOK},
		{"not modified", http.MethodGet, http.StatusNotModified},
		{"no content", http.MethodGet, http.StatusNoContent},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Length", "1000")
				w.WriteHeader(tt.status)
			}))
			defer srv.Close()

			c, err := New(Config{}, WithInternalTargets(), WithMaxResponseBytes(10))
			require.NoError(t, err)

			req, err := http.NewRequest(tt.method, srv.URL, nil)
			require.NoError(t, err)

			resp, err := c.Do(req)
			require.NoError(t, err)
			defer func() { _ = resp.Body.Close() }()

			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			assert.Empty(t, body)
		})
	}
}
