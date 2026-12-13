package httpclient

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"

	xproxy "golang.org/x/net/http/httpproxy"

	"github.com/webitel/webitel-go-kit/infra/otel/semconv/v0.5.0/transportconv"
)

const (
	errorTypeRead     transportconv.ErrorTypeAttr = "read"
	errorTypeYAML     transportconv.ErrorTypeAttr = "yaml"
	errorTypeProxyURL transportconv.ErrorTypeAttr = "invalid_proxy_url"
	errorTypeNoProxy  transportconv.ErrorTypeAttr = "invalid_no_proxy"
)

type ProxyConfig struct {
	HTTPProxy string

	HTTPSProxy string

	NoProxy string

	// File is a YAML file whose keys override the fields.
	File string
}

func FromEnvironment() ProxyConfig {
	env := xproxy.FromEnvironment()

	return ProxyConfig{HTTPProxy: env.HTTPProxy, HTTPSProxy: env.HTTPSProxy, NoProxy: env.NoProxy}
}

// WithProxy sends requests through the forward proxy of cfg. With cfg.File,
// [New] starts a goroutine that rereads the file for the rest of the process.
//
// With [WithEgressPolicy], the target a request names to the proxy (the
// CONNECT target, or the host of an http request line) is resolved and checked
// by the policy before the request goes to the proxy, except a host in
// AllowHosts, which is not resolved but still limited by Ports; the proxy then
// resolves the name itself. Requests that HTTP/2 sends over an open tunnel are
// not checked again: they go to the destination checked when the tunnel was
// opened. The proxy address comes from configuration and is dialed without
// the policy.
func WithProxy(cfg ProxyConfig) Option {
	return func(o *options) { o.proxy = &cfg }
}

type proxyError struct {
	typ transportconv.ErrorTypeAttr
	err error
}

func (e *proxyError) Error() string { return e.err.Error() }

func (e *proxyError) Unwrap() error { return e.err }

func errorType(err error) transportconv.ErrorTypeAttr {
	if pe, ok := errors.AsType[*proxyError](err); ok {
		return pe.typ
	}

	return transportconv.ErrorTypeOther
}

// validate rejects settings that x/net would silently ignore.
func (c ProxyConfig) validate() error {
	if _, err := parseProxyURL(c.HTTPProxy); err != nil {
		return &proxyError{typ: errorTypeProxyURL, err: fmt.Errorf("http_proxy: %w", err)}
	}

	if _, err := parseProxyURL(c.HTTPSProxy); err != nil {
		return &proxyError{typ: errorTypeProxyURL, err: fmt.Errorf("https_proxy: %w", err)}
	}

	if err := validateNoProxy(c.NoProxy); err != nil {
		return &proxyError{typ: errorTypeNoProxy, err: fmt.Errorf("no_proxy: %w", err)}
	}

	return nil
}

func parseProxyURL(addr string) (*url.URL, error) {
	if addr == "" {
		return nil, nil
	}

	if strings.ContainsAny(addr, " \t\r\n") {
		return nil, fmt.Errorf("invalid proxy address %q: contains whitespace", redactAddr(addr))
	}

	u, err := url.Parse(addr)
	if err != nil || u.Scheme == "" || u.Host == "" {
		u, err = url.Parse("http://" + addr)
	}

	if err != nil {
		// url.Error and its inner error can quote the password.
		if strings.Contains(addr, "@") {
			return nil, fmt.Errorf("invalid proxy address %q: invalid URL", redactAddr(addr))
		}

		if urlErr, ok := errors.AsType[*url.Error](err); ok {
			err = urlErr.Err
		}

		return nil, fmt.Errorf("invalid proxy address %q: %w", redactAddr(addr), err)
	}

	if u.Hostname() == "" || strings.HasSuffix(u.Host, ":") {
		return nil, fmt.Errorf("invalid proxy address %q: missing host", redactAddr(addr))
	}

	switch u.Scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, fmt.Errorf("invalid proxy address %q: unsupported scheme %q", redactAddr(addr), u.Scheme)
	}

	return u, nil
}

func validateNoProxy(list string) error {
	for entry := range strings.SplitSeq(list, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" || entry == "*" {
			continue
		}

		if strings.Contains(entry, "/") {
			if _, _, err := net.ParseCIDR(entry); err != nil {
				return fmt.Errorf("entry %q: invalid CIDR", entry)
			}

			continue
		}

		host := entry
		if h, _, err := net.SplitHostPort(entry); err == nil {
			host = h
		}

		if looksLikeIP(host) && net.ParseIP(host) == nil {
			return fmt.Errorf("entry %q: invalid IP address", entry)
		}
	}

	return nil
}

func looksLikeIP(s string) bool {
	if s == "" {
		return false
	}

	for _, r := range s {
		if (r < '0' || r > '9') && r != '.' && r != ':' {
			return false
		}
	}

	return true
}

func redactAddr(addr string) string {
	at := strings.LastIndex(addr, "@")
	if at < 0 {
		return addr
	}

	start := 0
	if i := strings.Index(addr, "://"); i >= 0 && isScheme(addr[:i]) {
		start = i + 3
	}

	if at < start {
		return addr
	}

	return addr[:start] + "***" + addr[at:]
}

func isScheme(s string) bool {
	if s == "" {
		return false
	}

	for i, r := range s {
		switch {
		case 'a' <= r && r <= 'z', 'A' <= r && r <= 'Z':
		case i > 0 && ('0' <= r && r <= '9' || r == '+' || r == '-' || r == '.'):
		default:
			return false
		}
	}

	return true
}
