package httpclient

import (
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.uber.org/goleak"

	"github.com/webitel/webitel-go-kit/pkg/logging"
	"github.com/webitel/webitel-go-kit/pkg/logging/logtest"
)

func TestProxyFor(t *testing.T) {
	noProxy := ProxyConfig{
		HTTPProxy: "http://proxy:3128",
		NoProxy:   "exact.host, .corp.example.com, 10.0.0.0/8",
	}

	tests := []struct {
		name   string
		cfg    ProxyConfig
		target string
		want   string // empty when the request goes direct
	}{
		{"empty settings", ProxyConfig{}, "http://example.test/", ""},
		{"bare host:port", ProxyConfig{HTTPProxy: "proxy-a:3128"}, "http://example.test/", "http://proxy-a:3128"},
		{"https uses https_proxy", ProxyConfig{HTTPProxy: "proxy-a:3128", HTTPSProxy: "https://proxy-b:3129"}, "https://example.test/", "https://proxy-b:3129"},
		{"http ignores https_proxy", ProxyConfig{HTTPSProxy: "https://proxy-b:3129"}, "http://example.test/", ""},
		{"no_proxy exact host", noProxy, "http://exact.host/", ""},
		{"no_proxy domain suffix", noProxy, "http://svc.corp.example.com/", ""},
		{"no_proxy CIDR", noProxy, "http://10.1.2.3/", ""},
		{"host outside no_proxy", noProxy, "http://proxied.test/", "http://proxy:3128"},
		{"suffix does not match other domain", noProxy, "http://other.example.com:443/", "http://proxy:3128"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, err := newProxySettings(tt.cfg, testLogger(nil), func() {})
			require.NoError(t, err)

			defer s.stop()

			assert.Equal(t, tt.want, proxyOf(t, s, tt.target))
		})
	}
}

func TestProxyFor_CGI(t *testing.T) {
	clearProxyEnv(t)
	t.Setenv("REQUEST_METHOD", "GET")

	s, err := newProxySettings(ProxyConfig{HTTPProxy: "http://proxy:3128"}, testLogger(nil), func() {})
	require.NoError(t, err)

	defer s.stop()

	assert.Equal(t, "http://proxy:3128", proxyOf(t, s, "http://example.test/"))
}

func TestProxyFile(t *testing.T) {
	fields := ProxyConfig{HTTPProxy: "http://field-a:3128", HTTPSProxy: "http://field-b:3128", NoProxy: "direct.test"}

	tests := []struct {
		name      string
		content   *string // nil leaves the file missing
		target    string
		want      string
		wantStart string // error of newProxySettings
	}{
		{"value from file", ptr("https_proxy: http://p:3128\n"), "https://a.test/", "http://p:3128", ""},
		{"empty value turns proxy off", ptr("https_proxy: \"\"\n"), "https://a.test/", "", ""},
		{"no value turns proxy off", ptr("https_proxy:\n"), "https://a.test/", "", ""},
		{"null turns proxy off", ptr("https_proxy: null\n"), "https://a.test/", "", ""},
		{"absent key keeps field", ptr("https_proxy: http://p:3128\n"), "http://a.test/", "http://field-a:3128", ""},
		{"absent no_proxy keeps field", ptr("https_proxy: http://p:3128\n"), "https://direct.test/", "", ""},
		{"no_proxy without value clears field", ptr("no_proxy:\n"), "https://direct.test/", "http://field-b:3128", ""},
		{"empty file keeps fields", ptr(""), "https://a.test/", "http://field-b:3128", ""},
		{"json", ptr(`{"https_proxy": "http://p:3128"}`), "https://a.test/", "http://p:3128", ""},
		{"unknown key ignored", ptr("https_proxy: http://p:3128\nftp_proxy: x\n"), "https://a.test/", "http://p:3128", ""},
		{"missing file keeps fields", nil, "https://a.test/", "http://field-b:3128", ""},
		{"invalid yaml", ptr("https_proxy: [broken\n"), "", "", "invalid YAML"},
		{"list value", ptr("https_proxy: [http://p:3128]\n"), "", "", "invalid YAML"},
		{"invalid value", ptr("http_proxy: \"http://\"\n"), "", "", "http_proxy"},
		{"unsupported scheme", ptr("http_proxy: socks4://p:1080\n"), "", "", "unsupported scheme"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := fields

			cfg.File = filepath.Join(t.TempDir(), "proxy.yaml")
			if tt.content != nil {
				writeProxyFile(t, cfg.File, *tt.content)
			}

			s, err := newProxySettings(cfg, testLogger(nil), func() {})
			if tt.wantStart != "" {
				require.Error(t, err)
				assert.Nil(t, s)
				assert.Contains(t, err.Error(), tt.wantStart)
				assert.Contains(t, err.Error(), "httpclient: ")

				return
			}

			require.NoError(t, err)

			defer s.stop()

			assert.Equal(t, tt.want, proxyOf(t, s, tt.target))
		})
	}
}

func TestProxyFileReload(t *testing.T) {
	setProxyRefresh(t, 10*time.Millisecond)
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())

	file := filepath.Join(t.TempDir(), "proxy.yaml")
	writeProxyFile(t, file, "http_proxy: http://a:3128\n")

	var changes atomic.Int32

	s, err := newProxySettings(ProxyConfig{File: file}, testLogger(nil), func() { changes.Add(1) })
	require.NoError(t, err)

	defer s.stop()

	writeProxyFile(t, file, "http_proxy: http://b:3128\n")
	require.Eventually(t, func() bool {
		return proxyOf(t, s, "http://a.test/") == "http://b:3128" && changes.Load() == 1
	}, 5*time.Second, 5*time.Millisecond)

	writeProxyFile(t, file, "http_proxy: [broken\n")
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, "http://b:3128", proxyOf(t, s, "http://a.test/"))
	assert.Equal(t, int32(1), changes.Load())

	require.NoError(t, os.Remove(file))
	require.Eventually(t, func() bool {
		return proxyOf(t, s, "http://a.test/") == "" && changes.Load() == 2
	}, 5*time.Second, 5*time.Millisecond)

	writeProxyFile(t, file, "http_proxy: http://c:3128\n")
	require.Eventually(t, func() bool {
		return proxyOf(t, s, "http://a.test/") == "http://c:3128" && changes.Load() == 3
	}, 5*time.Second, 5*time.Millisecond)
}

func TestProxyFileRedacts(t *testing.T) {
	const bad = "http_proxy: http://user:secret@p:3128\nno_proxy: 10.0.0.0/33\n"

	t.Run("start", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "proxy.yaml")
		writeProxyFile(t, file, bad)

		s, err := newProxySettings(ProxyConfig{File: file}, testLogger(nil), func() {})
		require.Error(t, err)
		assert.Nil(t, s)
		assert.Contains(t, err.Error(), "no_proxy")
		assert.NotContains(t, err.Error(), "secret")
	})

	for _, tt := range []struct{ name, content string }{
		{"syntax", "http_proxy: http://user:secret@p:3128\nno_proxy: [\n"},
		{"tag", "http_proxy: !!int http://user:secret@p:3128\n"},
		{"scalar document", "http://user:secret@p:3128\n"},
	} {
		t.Run("start with yaml "+tt.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "proxy.yaml")
			writeProxyFile(t, file, tt.content)

			_, err := newProxySettings(ProxyConfig{File: file}, testLogger(nil), func() {})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "invalid YAML")
			assert.NotContains(t, err.Error(), "secret")
		})
	}

	t.Run("reload", func(t *testing.T) {
		setProxyRefresh(t, 10*time.Millisecond)
		file := filepath.Join(t.TempDir(), "proxy.yaml")
		rec := logtest.NewRecorder()

		s, err := newProxySettings(ProxyConfig{File: file}, testLogger(rec), func() {})
		require.NoError(t, err)

		defer s.stop()

		writeProxyFile(t, file, bad)
		require.Eventually(t, func() bool {
			return len(eventRecords(rec, "webitel.transport.proxy.reload.failed")) > 0
		}, 5*time.Second, 5*time.Millisecond)

		r := eventRecords(rec, "webitel.transport.proxy.reload.failed")[0]
		assert.Equal(t, logging.LevelWarn.Severity(), r.Severity())
		assert.Equal(t, file, recordAttr(r, "file.path").AsString())
		assert.Equal(t, "invalid_no_proxy", recordAttr(r, "error.type").AsString())
		assert.NotContains(t, r.Body().String(), "secret")

		for _, kv := range r.Attributes() {
			assert.NotContains(t, kv.Value.String(), "secret", kv.Key)
			assert.NotContains(t, kv.Value.String(), "p:3128", kv.Key)
		}
	})
}

func TestProxyFileEvents(t *testing.T) {
	tests := []struct {
		name      string
		content   string
		errorType string // empty when the reread succeeds
	}{
		{"read", "", "read"},
		{"yaml", "http_proxy: [broken\n", "yaml"},
		{"proxy url", "https_proxy: \"http://\"\n", "invalid_proxy_url"},
		{"proxy scheme", "https_proxy: foo://p:3128\n", "invalid_proxy_url"},
		{"no_proxy", "no_proxy: 10.0.0.256\n", "invalid_no_proxy"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setProxyRefresh(t, 10*time.Millisecond)
			file := filepath.Join(t.TempDir(), "proxy.yaml")
			rec := logtest.NewRecorder()

			s, err := newProxySettings(ProxyConfig{File: file}, testLogger(rec), func() {})
			require.NoError(t, err)

			defer s.stop()

			if tt.errorType == "read" {
				require.NoError(t, os.Mkdir(file, 0o755))
			} else {
				writeProxyFile(t, file, tt.content)
			}

			require.Eventually(t, func() bool {
				return len(eventRecords(rec, "webitel.transport.proxy.reload.failed")) > 0
			}, 5*time.Second, 5*time.Millisecond)

			r := eventRecords(rec, "webitel.transport.proxy.reload.failed")[0]
			assert.Equal(t, tt.errorType, recordAttr(r, "error.type").AsString())
			assert.Empty(t, eventRecords(rec, "webitel.transport.proxy.updated"))
		})
	}

	t.Run("updated once", func(t *testing.T) {
		setProxyRefresh(t, 10*time.Millisecond)
		file := filepath.Join(t.TempDir(), "proxy.yaml")
		writeProxyFile(t, file, "http_proxy: http://a:3128\n")

		rec := logtest.NewRecorder()

		s, err := newProxySettings(ProxyConfig{File: file}, testLogger(rec), func() {})
		require.NoError(t, err)

		defer s.stop()

		time.Sleep(50 * time.Millisecond)
		assert.Empty(t, rec.Records(), "reread without changes")

		writeProxyFile(t, file, "http_proxy: http://b:3128\nftp_proxy: http://x:3128\n")
		require.Eventually(t, func() bool {
			return proxyOf(t, s, "http://a.test/") == "http://b:3128"
		}, 5*time.Second, 5*time.Millisecond)
		time.Sleep(50 * time.Millisecond)

		records := rec.Records()
		require.Len(t, records, 1)
		assert.Equal(t, "webitel.transport.proxy.updated", records[0].EventName())
		assert.Equal(t, logging.LevelInfo.Severity(), records[0].Severity())
		assert.Equal(t, file, recordAttr(records[0], "file.path").AsString())
	})
}

// testLogger logs to rec, or nowhere when rec is nil.
func testLogger(rec *logtest.Recorder) *logging.Logger {
	if rec == nil {
		rec = logtest.NewRecorder()
	}

	return logging.New(logging.WithProvider(rec), logging.WithLevel(logging.LevelDebug))
}

// eventRecords returns the records of rec with the event name.
func eventRecords(rec *logtest.Recorder, name string) []logtest.Record {
	var out []logtest.Record

	for _, r := range rec.Records() {
		if r.EventName() == name {
			out = append(out, r)
		}
	}

	return out
}

// recordAttr returns the value of the attribute key of r.
func recordAttr(r logtest.Record, key attribute.Key) attribute.Value {
	for _, kv := range r.Attributes() {
		if kv.Key == key {
			return kv.Value
		}
	}

	return attribute.Value{}
}

// proxyOf returns the proxy that s picks for target, or "" for direct.
func proxyOf(t *testing.T, s *proxySettings, target string) string {
	t.Helper()

	req, err := http.NewRequest(http.MethodGet, target, nil)
	require.NoError(t, err)

	u, err := s.proxyFor(req)
	require.NoError(t, err)

	if u == nil {
		return ""
	}

	return u.String()
}

// writeProxyFile replaces the file in one rename, so a reread never sees it half written.
func writeProxyFile(t *testing.T, path, content string) {
	t.Helper()

	tmp := path + ".tmp"
	require.NoError(t, os.WriteFile(tmp, []byte(content), 0o600))
	require.NoError(t, os.Rename(tmp, path))
}

func setProxyRefresh(t *testing.T, d time.Duration) {
	t.Helper()

	old := proxyRefresh
	proxyRefresh = d

	t.Cleanup(func() { proxyRefresh = old })
}

func ptr(s string) *string { return &s }
