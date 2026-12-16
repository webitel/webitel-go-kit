package httpclient

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProxyConfigValidate(t *testing.T) {
	tests := []struct {
		name     string
		cfg      ProxyConfig
		wantErr  string // empty when cfg is valid
		errOmits []string
	}{
		{name: "empty", cfg: ProxyConfig{}},
		{
			name: "valid urls and no_proxy list",
			cfg: ProxyConfig{
				HTTPProxy:  "http://proxy:3128",
				HTTPSProxy: "socks5://proxy:1080",
				NoProxy:    "localhost, .corp.example.com, 10.0.0.0/8, 192.168.1.5, host:8080, *, ::1",
			},
		},
		{name: "bare host:port", cfg: ProxyConfig{HTTPProxy: "proxy:3128"}},
		{name: "bare host", cfg: ProxyConfig{HTTPProxy: "proxy"}},
		{name: "port without host", cfg: ProxyConfig{HTTPProxy: ":3128"}, wantErr: "http_proxy"},
		{name: "scheme without host", cfg: ProxyConfig{HTTPProxy: "http://"}, wantErr: "missing host"},
		{
			name:     "credentials redacted",
			cfg:      ProxyConfig{HTTPSProxy: "http://user:secret@bad host:3128"},
			wantErr:  `https_proxy: invalid proxy address "http://***@bad host:3128"`,
			errOmits: []string{"secret"},
		},
		{
			name:     "credentials redacted from parse error",
			cfg:      ProxyConfig{HTTPProxy: "user:s3cr/et@host:3128"},
			wantErr:  `http_proxy: invalid proxy address "***@host:3128"`,
			errOmits: []string{"s3cr"},
		},
		{
			name:     "colon slashes in password without scheme",
			cfg:      ProxyConfig{HTTPProxy: "user:pa://ss@host:3128"},
			wantErr:  `http_proxy: invalid proxy address "***@host:3128"`,
			errOmits: []string{"user", "pa"},
		},
		{name: "socks4 scheme", cfg: ProxyConfig{HTTPProxy: "socks4://proxy:1080"}, wantErr: `http_proxy: invalid proxy address "socks4://proxy:1080": unsupported scheme "socks4"`},
		{
			name:     "unknown scheme with credentials",
			cfg:      ProxyConfig{HTTPSProxy: "foo://user:secret@proxy:3128"},
			wantErr:  `https_proxy: invalid proxy address "foo://***@proxy:3128": unsupported scheme "foo"`,
			errOmits: []string{"secret"},
		},
		{name: "socks5h scheme", cfg: ProxyConfig{HTTPProxy: "socks5h://proxy:1080", HTTPSProxy: "https://proxy:443"}},
		{name: "no_proxy invalid CIDR", cfg: ProxyConfig{NoProxy: "10.0.0.0/8x"}, wantErr: "no_proxy"},
		{name: "no_proxy invalid IP", cfg: ProxyConfig{NoProxy: "10.0.0.256"}, wantErr: "invalid IP address"},
		{name: "no_proxy short CIDR", cfg: ProxyConfig{NoProxy: "1.2.3/24"}, wantErr: "invalid CIDR"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.cfg.validate()
			if tt.wantErr == "" {
				require.NoError(t, err)

				return
			}

			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)

			for _, s := range tt.errOmits {
				assert.NotContains(t, err.Error(), s)
			}
		})
	}
}

func TestRedactAddr(t *testing.T) {
	tests := []struct {
		name string
		addr string
		want string
	}{
		{"credentials", "http://user:secret@proxy:3128", "http://***@proxy:3128"},
		{"no credentials", "http://proxy:3128", "http://proxy:3128"},
		{"empty", "", ""},
		{"unparsable", "http://user:secret@bad host:3128", "http://***@bad host:3128"},
		{"without scheme", "user:secret@proxy:3128", "***@proxy:3128"},
		{"colon slashes in password without scheme", "user:pa://ss@host:3128", "***@host:3128"},
		{"colon slashes in password with scheme", "http://user:pa://ss@host:3128", "http://***@host:3128"},
		{"scheme with plus, dot and dash", "a+b.c-d://user:secret@proxy", "a+b.c-d://***@proxy"},
		{"scheme starting with a digit", "1http://user:secret@proxy", "***@proxy"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, redactAddr(tt.addr))
		})
	}
}

func TestFromEnvironment(t *testing.T) {
	clearProxyEnv(t)
	t.Setenv("HTTP_PROXY", "http://env-a:3128")
	t.Setenv("https_proxy", "http://env-b:3128")
	t.Setenv("NO_PROXY", ".corp.example")

	assert.Equal(t, ProxyConfig{
		HTTPProxy:  "http://env-a:3128",
		HTTPSProxy: "http://env-b:3128",
		NoProxy:    ".corp.example",
	}, FromEnvironment())
}

// clearProxyEnv isolates a test from the proxy environment of the host.
func clearProxyEnv(t *testing.T) {
	t.Helper()

	for _, key := range []string{
		"HTTP_PROXY", "http_proxy",
		"HTTPS_PROXY", "https_proxy",
		"NO_PROXY", "no_proxy",
		"REQUEST_METHOD",
	} {
		t.Setenv(key, "")
	}
}
