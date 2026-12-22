package redact

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	hidden = "***"

	tagBytes  = 3
	tagMinLen = 16 // a shorter secret is easy to guess by its tag
)

var (
	tagKey = sync.OnceValue(func() []byte {
		key := make([]byte, sha256.Size)
		_, _ = rand.Read(key) // never returns an error

		return key
	})

	reTag = regexp.MustCompile(`^\*{3}(?:[0-9a-f]{6})?$`)
)

// secretTag returns "***", for a long secret with a suffix that is the same for equal secrets of one process.
func secretTag(secret string) string {
	if secret == "" || reTag.MatchString(secret) {
		return secret
	}

	if utf8.RuneCountInString(secret) < tagMinLen {
		return hidden
	}

	mac := hmac.New(sha256.New, tagKey())
	mac.Write([]byte(secret))

	return hidden + hex.EncodeToString(mac.Sum(nil)[:tagBytes])
}

// namedSecretTag is [secretTag] that keeps the scheme of an Authorization header.
func namedSecretTag(secret string) string {
	scheme, value, ok := strings.Cut(secret, " ")
	if ok && (strings.EqualFold(scheme, "Bearer") || strings.EqualFold(scheme, "Basic")) {
		return scheme + " " + secretTag(strings.TrimLeft(value, " "))
	}

	return secretTag(secret)
}
