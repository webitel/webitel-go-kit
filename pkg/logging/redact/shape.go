package redact

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxShortDigits = 5 // an extension or a small number
	minPhoneDigits = 10
)

var (
	reUUID   = regexp.MustCompile(`^[0-9a-fA-F]{8}(?:-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)
	reShaped = regexp.MustCompile(`^str\(\d{1,9}\)$`)
	reDomain = regexp.MustCompile(`^(?:[A-Za-z0-9-]+\.)+[A-Za-z]{2,}$`)

	timeLayouts = []string{time.RFC3339, time.DateTime, "2006-01-02T15:04:05", time.DateOnly, time.TimeOnly}
)

// shape returns the form of s: 38******4567, ***@example.com or str(13).
// Short numbers, UUIDs, dates and booleans stay.
func shape(s string) string {
	switch {
	case s == "", s == "true", s == "false", reUUID.MatchString(s), isTime(s), reShaped.MatchString(s), reTag.MatchString(s):
		return s
	}

	if digits, ok := shapeDigits(s); ok {
		return digits
	}

	if i := strings.LastIndexByte(s, '@'); i > 0 && reDomain.MatchString(s[i+1:]) {
		return hidden + s[i:]
	}

	return fmt.Sprintf("str(%d)", utf8.RuneCountInString(s))
}

func isTime(s string) bool {
	// A failed parse allocates.
	if len(s) < len(time.TimeOnly) || s[4] != '-' && s[2] != ':' {
		return false
	}

	return slices.ContainsFunc(timeLayouts, func(layout string) bool {
		_, err := time.Parse(layout, s)

		return err == nil
	})
}

// shapeDigits hides digits and keeps separators. It reports false when s has other characters.
func shapeDigits(s string) (string, bool) {
	n := 0

	for i := range len(s) {
		switch c := s[i]; {
		case '0' <= c && c <= '9', c == '*': // hidden earlier
			n++
		case !strings.ContainsRune("+-(). ", rune(c)):
			return "", false
		}
	}

	if n <= maxShortDigits {
		return s, true
	}

	first, last := 0, 2
	if n >= minPhoneDigits {
		first, last = 2, 4
	}

	out := []byte(s)
	seen := 0

	for i, c := range out {
		if '0' <= c && c <= '9' || c == '*' {
			if seen >= first && seen < n-last {
				out[i] = '*'
			}

			seen++
		}
	}

	return string(out), true
}
