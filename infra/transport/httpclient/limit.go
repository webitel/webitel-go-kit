package httpclient

import (
	"errors"
	"fmt"
	"io"
	"net/http"
)

var ErrResponseTooLarge = errors.New("httpclient: response body too large")

const defaultMaxResponseBytes int64 = 32 << 20

func (o *options) responseLimit() int64 {
	switch {
	case o.maxResponseBytesSet:
		return max(o.maxResponseBytes, 0)
	case o.egress != nil:
		return defaultMaxResponseBytes
	}

	return 0
}

type limitTripper struct {
	next http.RoundTripper
	n    int64
}

func (l *limitTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := l.next.RoundTrip(req)
	if err != nil {
		return nil, err
	}

	if noBody(req, resp) {
		return resp, nil
	}

	if resp.ContentLength > l.n {
		_ = resp.Body.Close()

		return nil, fmt.Errorf("%w: %d bytes", ErrResponseTooLarge, l.n)
	}

	resp.Body = &limitBody{ReadCloser: resp.Body, left: l.n + 1, n: l.n}

	return resp, nil
}

func (l *limitTripper) CloseIdleConnections() { closeIdle(l.next) }

type limitBody struct {
	io.ReadCloser
	left int64 // bytes still allowed to be read from the underlying body
	n    int64
	err  error
}

func (b *limitBody) Read(p []byte) (int, error) {
	if b.err != nil {
		return 0, b.err
	}

	if int64(len(p)) > b.left {
		p = p[:b.left]
	}

	n, err := b.ReadCloser.Read(p)
	b.left -= int64(n)

	if b.left == 0 {
		// n+1 bytes were read: the last one is over the limit.
		b.err = fmt.Errorf("%w: %d bytes", ErrResponseTooLarge, b.n)

		return n - 1, b.err
	}

	return n, err
}

func noBody(req *http.Request, resp *http.Response) bool {
	return req.Method == http.MethodHead ||
		resp.StatusCode < 200 ||
		resp.StatusCode == http.StatusNoContent ||
		resp.StatusCode == http.StatusNotModified
}

func closeIdle(rt http.RoundTripper) {
	if c, ok := rt.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}
