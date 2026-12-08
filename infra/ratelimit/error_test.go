package ratelimit

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	"github.com/webitel/webitel-go-kit/pkg/errors"
)

func TestErrorValues(t *testing.T) {
	tests := []struct {
		name    string
		err     error
		code    codes.Code
		id      string
		message string
	}{
		{"forbidden", ErrForbidden, codes.PermissionDenied, "ratelimit.forbidden", "service: forbidden request"},
		{"flood wait", ErrFloodWait, codes.ResourceExhausted, "ratelimit.flood_wait", "service: too many requests"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.code, errors.Code(tt.err))
			assert.Equal(t, tt.id, errors.ID(tt.err))
			assert.Equal(t, tt.message, tt.err.Error())
		})
	}

	t.Run("rate limit error", func(t *testing.T) {
		e := &Error{}
		assert.ErrorIs(t, e, ErrFloodWait)
		assert.Equal(t, "service: too many requests", e.Error())

		st := e.GRPCStatus()
		require.NotNil(t, st)
		assert.Equal(t, codes.ResourceExhausted, st.Code())
		assert.Equal(t,
			`{"id":"ratelimit.flood_wait","detail":"service: too many requests","code":429,"status":"Too Many Requests"}`,
			st.Message(),
		)
	})
}
