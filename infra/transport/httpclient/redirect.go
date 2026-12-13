package httpclient

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
)

var ErrInsecureRedirect = errors.New("httpclient: redirect from https to http")

const defaultRedirects = 5

func (o *options) checkRedirect() (func(*http.Request, []*http.Request) error, error) {
	n := defaultRedirects
	if o.redirectsSet {
		n = o.redirects
	}
	if n < 0 {
		return nil, errors.New("httpclient: WithRedirects must not be negative")
	}

	sensitive := make([]string, 0, len(o.sensitiveHeaders))
	for _, h := range o.sensitiveHeaders {
		sensitive = append(sensitive, http.CanonicalHeaderKey(h))
	}

	return func(req *http.Request, via []*http.Request) error {
		if n == 0 {
			return http.ErrUseLastResponse
		}
		if len(via) > n {
			return fmt.Errorf("httpclient: stopped after %d redirects", n)
		}
		if via[len(via)-1].URL.Scheme == "https" && req.URL.Scheme == "http" {
			return ErrInsecureRedirect
		}

		// Go copies the headers of via[0] on every hop, so drop them again.
		first := via[0].URL.Hostname()
		moved := !strings.EqualFold(req.URL.Hostname(), first)
		for _, r := range via[1:] {
			moved = moved || !strings.EqualFold(r.URL.Hostname(), first)
		}
		if moved {
			for _, h := range sensitive {
				req.Header.Del(h)
			}
		}

		return nil
	}, nil
}
