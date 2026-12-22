package redact

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsSecret(t *testing.T) {
	for _, name := range []string{
		"token", "access_token", "accessToken", "password", "PASSWD", "db_pwd", "client_secret", "api-key",
		"secretKey", "private_key", "access_key_id.access_key", "X-Amz-Signature", "X-Webitel-Access",
		"credential", "credentials", "credentials_json", "passphrase", "auth_key", "proof", "api_hash",
		"wbt_push_fcm", "wbt_push_apn", "Authorization", "http.request.header.authorization",
		"Proxy-Authorization", "cookie", "Set-Cookie", "jwt", "totp", "pass", "pkey",
		strings.Repeat("long_", 50) + "token",
	} {
		assert.True(t, nameIsSecret(normalizeName(nil, name)), name)
	}

	for _, name := range []string{
		"", "token_type", "tokens", "code", "sig", "key", "bypass", "compass", "cookies", "name", "token.id",
	} {
		assert.False(t, nameIsSecret(normalizeName(nil, name)), name)
	}
}

func TestIsPassword(t *testing.T) {
	for _, name := range []string{"password", "smtp_password", "passwd", "pwd", "passphrase", "pass"} {
		assert.True(t, nameIsPassword(normalizeName(nil, name)), name)
	}

	for _, name := range []string{"token", "secret", "totp", "authorization"} {
		assert.False(t, nameIsPassword(normalizeName(nil, name)), name)
	}
}
