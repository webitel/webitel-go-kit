package httpclient

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"sync/atomic"
	"time"

	"go.yaml.in/yaml/v3"
	xproxy "golang.org/x/net/http/httpproxy"

	"github.com/webitel/webitel-go-kit/infra/otel/semconv/v0.5.0/transportconv"
	"github.com/webitel/webitel-go-kit/pkg/logging"
)

var proxyRefresh = time.Minute

// proxyFile is the proxy settings file; a zero node is a key absent from the file.
type proxyFile struct {
	HTTPProxy  yaml.Node `yaml:"http_proxy"`
	HTTPSProxy yaml.Node `yaml:"https_proxy"`
	NoProxy    yaml.Node `yaml:"no_proxy"`
}

func (f *proxyFile) apply(cfg *ProxyConfig) error {
	for _, k := range []struct {
		n   *yaml.Node
		dst *string
	}{
		{&f.HTTPProxy, &cfg.HTTPProxy},
		{&f.HTTPSProxy, &cfg.HTTPSProxy},
		{&f.NoProxy, &cfg.NoProxy},
	} {
		switch {
		case k.n.IsZero():
		case k.n.ShortTag() == "!!null":
			*k.dst = ""
		default:
			if err := k.n.Decode(k.dst); err != nil {
				return err
			}
		}
	}

	return nil
}

type proxySettings struct {
	proxy atomic.Pointer[func(*url.URL) (*url.URL, error)]

	quit chan struct{}
	done chan struct{}
}

func newProxySettings(cfg ProxyConfig, log *logging.Logger, onChange func()) (*proxySettings, error) {
	cur, err := loadProxyConfig(cfg)
	if err != nil {
		return nil, err
	}

	return startProxySettings(cur, cfg, log, onChange), nil
}

func startProxySettings(cur, cfg ProxyConfig, log *logging.Logger, onChange func()) *proxySettings {
	s := &proxySettings{}
	s.set(cur)

	if cfg.File != "" {
		s.quit, s.done = make(chan struct{}), make(chan struct{})
		go s.reread(cfg, cur, proxyRefresh, log, onChange)
	}

	return s
}

func (s *proxySettings) proxyFor(req *http.Request) (*url.URL, error) {
	return (*s.proxy.Load())(req.URL)
}

func (s *proxySettings) stop() {
	if s.quit == nil {
		return
	}

	close(s.quit)
	<-s.done
}

func (s *proxySettings) set(c ProxyConfig) {
	f := (&xproxy.Config{HTTPProxy: c.HTTPProxy, HTTPSProxy: c.HTTPSProxy, NoProxy: c.NoProxy}).ProxyFunc()
	s.proxy.Store(&f)
}

func (s *proxySettings) reread(cfg, last ProxyConfig, every time.Duration, log *logging.Logger, onChange func()) {
	defer close(s.done)

	ctx := context.Background()

	tick := time.NewTicker(every)
	defer tick.Stop()

	for {
		select {
		case <-s.quit:
			return
		case <-tick.C:
		}

		next, err := loadProxyConfig(cfg)
		if err != nil {
			log.WarnCtx(ctx, "proxy settings reload failed",
				logging.Ev(transportconv.NewProxyReloadFailedEvent(errorType(err), cfg.File)))

			continue
		}

		if next == last {
			continue
		}

		last = next
		s.set(next)
		onChange()
		log.InfoCtx(ctx, "proxy settings updated", logging.Ev(transportconv.NewProxyUpdatedEvent(cfg.File)))
	}
}

func loadProxyConfig(cfg ProxyConfig) (ProxyConfig, error) {
	if err := cfg.validate(); err != nil {
		return ProxyConfig{}, fmt.Errorf("httpclient: proxy: %w", err)
	}

	path := cfg.File
	cfg.File = ""

	if path == "" {
		return cfg, nil
	}

	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return cfg, nil
	}

	if err != nil {
		return ProxyConfig{}, &proxyError{typ: errorTypeRead, err: fmt.Errorf("httpclient: proxy file: %w", err)}
	}

	// The yaml error is dropped: its text can quote values with credentials.
	var f proxyFile
	if yaml.Unmarshal(data, &f) != nil || f.apply(&cfg) != nil {
		return ProxyConfig{}, &proxyError{typ: errorTypeYAML, err: fmt.Errorf("httpclient: proxy file %s: invalid YAML", path)}
	}

	if err := cfg.validate(); err != nil {
		return ProxyConfig{}, fmt.Errorf("httpclient: proxy file %s: %w", path, err)
	}

	return cfg, nil
}
