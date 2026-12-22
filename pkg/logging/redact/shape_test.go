package redact

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestShape(t *testing.T) {
	for in, want := range map[string]string{
		"":                                     "",
		"380501234567":                         "38******4567",
		"+38 (050) 123-45-67":                  "+38 (***) ***-45-67",
		"1001":                                 "1001",
		"bob@example.com":                      "***@example.com",
		"Ivan Petrenko":                        "str(13)",
		"5f0c1e2a-0d1b-4c3e-9f00-1234567890ab": "5f0c1e2a-0d1b-4c3e-9f00-1234567890ab",
		"2026-12-22T10:00:00Z":                 "2026-12-22T10:00:00Z",

		"0501234567":              "05****4567",
		"050.123.4567":            "05*.***.4567",
		"1234567":                 "*****67",
		"380501234567.0":          "38*******567.0",
		"12.50":                   "12.50",
		"-42":                     "-42",
		"true":                    "true",
		"True":                    "str(4)",
		"Nan":                     "str(3)",
		"2026-12-22":              "2026-12-22",
		"2026-12-22 10:00:00.123": "2026-12-22 10:00:00.123",
		"10:00:00":                "10:00:00",
		"22.12.1985":              "**.**.**85",
		"Іван":                    "str(4)",
		"a\xffb":                  "str(3)",
		"380501234567\n":          "str(13)",
		"380501234567, Ivan":      "str(18)",
		"sip:100@10.0.0.1":        "str(16)",
		"Ivan <bob@example.com>":  "str(22)",
		"bob@example.com Ivan":    "str(20)",
		"@example.com":            "str(12)",
	} {
		got := shape(in)
		assert.Equal(t, want, got, in)
		assert.Equal(t, got, shape(got), "%q shaped twice", in)
	}

	tag := secretTag("S3cr3tValue-9f8e7d")
	assert.Equal(t, tag, shape(tag))
}

func BenchmarkShape(b *testing.B) {
	for _, bb := range []struct{ name, in string }{
		{"phone", "380501234567"},
		{"email", "bob@example.com"},
		{"text", "Ivan Petrenko"},
	} {
		b.Run(bb.name, func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				_ = shape(bb.in)
			}
		})
	}
}
