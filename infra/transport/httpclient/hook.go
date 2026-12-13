package httpclient

import (
	"fmt"
	"net/http"

	"github.com/webitel/webitel-go-kit/pkg/logging"
)

func HookDefaultTransport(cfg ProxyConfig, l *logging.Logger) error {
	_, err := hookDefaultTransport(cfg, l)

	return err
}

func hookDefaultTransport(cfg ProxyConfig, l *logging.Logger) (func(), error) {
	t, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, fmt.Errorf("httpclient: http.DefaultTransport is %T, not *http.Transport", http.DefaultTransport)
	}

	s, err := newProxySettings(cfg, componentLogger(l), t.CloseIdleConnections)
	if err != nil {
		return nil, err
	}

	t.Proxy = s.proxyFor

	return s.stop, nil
}
