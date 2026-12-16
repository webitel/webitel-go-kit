package httpclient

import (
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/webitel/webitel-go-kit/pkg/logging"

	"github.com/webitel/webitel-go-kit/infra/transport/egress"
	"github.com/webitel/webitel-go-kit/infra/transport/internal/tlsconfig"
)

const Component logging.Component = "github.com/webitel/webitel-go-kit/infra/transport/httpclient"

// Client returns errors with the query values and userinfo of the URL
// redacted; the embedded [http.Client] returns them as is.
type Client struct {
	*http.Client
}

func (c *Client) Do(req *http.Request) (*http.Response, error) {
	resp, err := c.Client.Do(req)

	return resp, redactError(err)
}

func (c *Client) Get(url string) (*http.Response, error) {
	resp, err := c.Client.Get(url)

	return resp, redactError(err)
}

func (c *Client) Head(url string) (*http.Response, error) {
	resp, err := c.Client.Head(url)

	return resp, redactError(err)
}

func (c *Client) Post(url, contentType string, body io.Reader) (*http.Response, error) {
	resp, err := c.Client.Post(url, contentType, body)

	return resp, redactError(err)
}

func (c *Client) PostForm(url string, data url.Values) (*http.Response, error) {
	resp, err := c.Client.PostForm(url, data)

	return resp, redactError(err)
}

func New(cfg Config, opts ...Option) (*Client, error) {
	c, _, err := newClient(cfg, opts...)

	return c, err
}

func newClient(cfg Config, opts ...Option) (*Client, func(), error) {
	var o options
	for _, opt := range opts {
		opt(&o)
	}

	cfg, err := cfg.withDefaults()
	if err != nil {
		return nil, nil, err
	}

	if err := o.validate(cfg); err != nil {
		return nil, nil, err
	}

	check, err := o.checkRedirect()
	if err != nil {
		return nil, nil, err
	}

	if o.retry != nil {
		p, err := o.retry.withDefaults()
		if err != nil {
			return nil, nil, err
		}
		o.retry = &p
	}

	o.logger = componentLogger(o.logger)

	// newTransport starts the TLS file provider, so it runs after every check.
	t, d, err := newTransport(cfg, &o)
	if err != nil {
		return nil, nil, err
	}

	var rt http.RoundTripper = t

	stop := func() {}

	if o.proxy != nil {
		s := startProxySettings(o.proxyLoaded, *o.proxy, o.logger, t.CloseIdleConnections)

		stop = s.stop
		if d != nil {
			rt = routeThroughProxy(t, d, s.proxyFor)
		} else {
			t.Proxy = s.proxyFor
		}
	}

	return &Client{&http.Client{Transport: chain(rt, &o), CheckRedirect: check}}, stop, nil
}

func componentLogger(l *logging.Logger) *logging.Logger {
	if l == nil {
		return logging.New(logging.WithComponent(Component))
	}

	return l.WithComponent(Component)
}

func (o *options) validate(cfg Config) error {
	switch {
	case o.egress == nil && !o.internal:
		return errors.New("httpclient: choose WithEgressPolicy or WithInternalTargets")
	case o.egress != nil && o.internal:
		return errors.New("httpclient: WithEgressPolicy and WithInternalTargets cannot be combined")
	case o.insecureSkipVerify && cfg.TLS.CA != "":
		return errors.New("httpclient: WithInsecureSkipVerify cannot be combined with TLS.CA")
	}

	if o.egress != nil {
		if err := o.egress.Validate(); err != nil {
			return fmt.Errorf("httpclient: %w", err)
		}
	}

	if cfg.TLS.enabled() {
		if err := tlsconfig.Check(tlsconfig.Files{CA: cfg.TLS.CA, Cert: cfg.TLS.Cert, Key: cfg.TLS.Key}); err != nil {
			return fmt.Errorf("httpclient: %w", err)
		}
	}

	if o.proxy != nil {
		loaded, err := loadProxyConfig(*o.proxy)
		if err != nil {
			return err
		}

		o.proxyLoaded = loaded
	}

	return nil
}

func newTransport(cfg Config, o *options) (*http.Transport, *egress.Dialer, error) {
	dialer := net.Dialer{Timeout: cfg.DialTimeout, KeepAlive: 30 * time.Second}

	t := &http.Transport{
		ForceAttemptHTTP2:     true,
		Proxy:                 nil,
		DialContext:           dialer.DialContext,
		TLSHandshakeTimeout:   cfg.TLSHandshakeTimeout,
		ResponseHeaderTimeout: cfg.ResponseHeaderTimeout,
		IdleConnTimeout:       cfg.IdleConnTimeout,
		MaxIdleConns:          100,
		ExpectContinueTimeout: time.Second,
	}

	var d *egress.Dialer
	if o.egress != nil {
		d = &egress.Dialer{Policy: *o.egress, Dialer: dialer, Resolver: o.resolver}
		t.DialContext = d.DialContext
	}

	tlsCfg, err := tlsConfig(cfg.TLS)
	if err != nil {
		return nil, nil, err
	}
	if o.insecureSkipVerify {
		tlsCfg.InsecureSkipVerify = true
	}
	if o.tlsRenegotiation {
		tlsCfg.Renegotiation = tls.RenegotiateFreelyAsClient
	}
	t.TLSClientConfig = tlsCfg

	return t, d, nil
}

func tlsConfig(c TLS) (*tls.Config, error) {
	if !c.enabled() {
		return &tls.Config{MinVersion: tls.VersionTLS12}, nil
	}

	p, err := tlsconfig.NewProvider(tlsconfig.Files{CA: c.CA, Cert: c.Cert, Key: c.Key})
	if err != nil {
		return nil, fmt.Errorf("httpclient: %w", err)
	}

	return tlsconfig.HTTPClientConfig(p, c.CA != ""), nil
}

func chain(rt http.RoundTripper, o *options) http.RoundTripper {
	if o.userAgent != "" {
		rt = &userAgentTripper{next: rt, ua: o.userAgent}
	}

	if n := o.responseLimit(); n > 0 {
		rt = &limitTripper{next: rt, n: n}
	}

	rt = traced(rt, o)

	if o.retry != nil {
		rt = &retryTripper{next: rt, p: *o.retry}
	}

	return rt
}

type userAgentTripper struct {
	next http.RoundTripper
	ua   string
}

func (u *userAgentTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if _, ok := req.Header["User-Agent"]; !ok {
		req = req.Clone(req.Context())
		req.Header.Set("User-Agent", u.ua)
	}

	return u.next.RoundTrip(req)
}

func (u *userAgentTripper) CloseIdleConnections() { closeIdle(u.next) }
