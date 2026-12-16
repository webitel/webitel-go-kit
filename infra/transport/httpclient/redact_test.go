package httpclient

import (
	"errors"
	"fmt"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRedactURL(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"no query", "https://api.example/v1/items", "https://api.example/v1/items"},
		{"values", "https://api.example/v1?key=abc&q=go", "https://api.example/v1?key=REDACTED&q=REDACTED"},
		{"order and repeated keys kept", "https://a.example/?b=1&a=2&b=3", "https://a.example/?b=REDACTED&a=REDACTED&b=REDACTED"},
		{"encoded value", "https://a.example/?sig=a%2Bb%3D", "https://a.example/?sig=REDACTED"},
		{"empty value kept", "https://a.example/?debug=&x=1", "https://a.example/?debug=&x=REDACTED"},
		{"part without equals", "https://a.example/?s3cr3t&x=1", "https://a.example/?REDACTED&x=REDACTED"},
		{"empty parts kept", "https://a.example/?&x=1&", "https://a.example/?&x=REDACTED&"},
		{"value with equals", "https://a.example/?t=a=b", "https://a.example/?t=REDACTED"},
		{"force query", "https://a.example/?", "https://a.example/?"},
		{"user and password", "https://bob:pass@a.example/", "https://REDACTED:REDACTED@a.example/"},
		{"user only", "https://bob@a.example/", "https://REDACTED@a.example/"},
		{"path and fragment kept", "https://a.example/p/x?k=v#frag", "https://a.example/p/x?k=REDACTED#frag"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			u, err := url.Parse(tt.in)
			require.NoError(t, err)

			assert.Equal(t, tt.want, redactURL(u))
			assert.Equal(t, tt.in, u.String(), "input changed")
		})
	}
}

func TestRedactURL_Nil(t *testing.T) {
	assert.Empty(t, redactURL(nil))
}

func TestRedactError(t *testing.T) {
	cause := errors.New("boom")
	urlErr := &url.Error{Op: "Get", URL: "https://bob:***@a.example/?key=abc", Err: cause}

	tests := []struct {
		name    string
		err     error
		wantMsg string
	}{
		{"nil", nil, ""},
		{"other error", cause, "boom"},
		{"url error", urlErr, `Get "https://REDACTED:REDACTED@a.example/?key=REDACTED": boom`},
		{"unparsable url", &url.Error{Op: "Get", URL: "%zz?key=abc", Err: cause}, `Get "REDACTED": boom`},
		{"wrapped url error", fmt.Errorf("call: %w", urlErr), `call: Get "https://bob:***@a.example/?key=abc": boom`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := redactError(tt.err)
			if tt.err == nil {
				assert.NoError(t, got)
				return
			}

			assert.EqualError(t, got, tt.wantMsg)
			assert.ErrorIs(t, got, cause)
		})
	}
}
