package redact

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestTag(t *testing.T) {
	assert.Empty(t, secretTag(""))
	assert.Equal(t, "***", secretTag("123456789012345"))
	assert.Regexp(t, `^\*\*\*[0-9a-f]{6}$`, secretTag("1234567890123456"))
	assert.Equal(t, secretTag("1234567890123456"), secretTag("1234567890123456"))
	assert.NotEqual(t, secretTag("1234567890123456"), secretTag("1234567890123457"))
	assert.Equal(t, secretTag("1234567890123456"), secretTag(secretTag("1234567890123456")))
	assert.Equal(t, "***", secretTag("***"))
	assert.Equal(t, "***", secretTag(strings.Repeat("ї", 15)), "length is in characters")
}

func BenchmarkTag(b *testing.B) {
	b.ReportAllocs()

	for b.Loop() {
		_ = secretTag("S3cr3tValue-9f8e7d")
	}
}
