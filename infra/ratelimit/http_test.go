package ratelimit

import (
	stderrors "errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/webitel/webitel-go-kit/pkg/errors"
)

const (
	bodyFloodWait = `{"code":429,"status":"ratelimit.flood_wait","message":"service: too many requests"}`
	bodyForbidden = `{"code":403,"status":"ratelimit.forbidden","message":"service: forbidden request"}`
)

func TestHttpWriteError(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		wantCode int
		wantBody string
	}{
		{"flood wait", ErrFloodWait, http.StatusTooManyRequests, bodyFloodWait},
		{"rate limit error", &Error{}, http.StatusTooManyRequests, bodyFloodWait},
		{"forbidden", ErrForbidden, http.StatusForbidden, bodyForbidden},
		{
			"unauthenticated", errors.Unauthenticated("no session", errors.WithID("app.auth.required")),
			http.StatusUnauthorized, `{"code":401,"status":"app.auth.required","message":"no session"}`,
		},
		{
			"not found", errors.NotFound("no such rule", errors.WithID("app.rule.not_found")),
			http.StatusNotFound, `{"code":404,"status":"app.rule.not_found","message":"no such rule"}`,
		},
		{
			"internal text is hidden", errors.Internal("dial tcp 10.0.0.1:6379: refused", errors.WithID("app.redis.down")),
			http.StatusInternalServerError, `{"code":500,"message":"Internal Server Error"}`,
		},
		{
			"unknown", stderrors.New("redis: timeout"), http.StatusInternalServerError,
			`{"code":500,"message":"Internal Server Error"}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			HttpWriteError(rec, tt.err)

			assert.Equal(t, tt.wantCode, rec.Code)
			assert.Equal(t, "application/json; charset=utf-8", rec.Header().Get("Content-Type"))
			assert.JSONEq(t, tt.wantBody, rec.Body.String())
		})
	}
}

func TestHttpWriteStatus(t *testing.T) {
	rec := httptest.NewRecorder()
	ok := HttpWriteStatus(rec, &Status{
		Limit:      10,
		RetryAfter: 2 * time.Second,
		ResetAfter: 5 * time.Second,
	})

	require.False(t, ok)
	assert.Equal(t, http.StatusTooManyRequests, rec.Code)
	assert.Equal(t, "10", rec.Header().Get("X-RateLimit-Limit"))
	assert.Equal(t, "5", rec.Header().Get("X-RateLimit-Reset"))
	assert.Equal(t, "2", rec.Header().Get("Retry-After"))
	assert.JSONEq(t, bodyFloodWait, rec.Body.String())
}
