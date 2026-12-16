package httpclient

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConfigWithDefaults(t *testing.T) {
	got, err := Config{ResponseHeaderTimeout: time.Minute}.withDefaults()
	require.NoError(t, err)
	assert.Equal(t, Config{
		DialTimeout:           10 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: time.Minute,
		IdleConnTimeout:       90 * time.Second,
	}, got)

	_, err = Config{IdleConnTimeout: -time.Second}.withDefaults()
	require.ErrorContains(t, err, "IdleConnTimeout")
}
