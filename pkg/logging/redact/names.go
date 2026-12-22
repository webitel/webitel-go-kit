package redact

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	passwordSuffixes = []string{"password", "passwd", "pwd", "passphrase"}
	secretSuffixes   = []string{
		"token", "secret", "apikey", "secretkey", "privatekey", "accesskey", "authkey",
		"signature", "xwebitelaccess", "credential", "credentials", "credentialsjson",
		"proof", "apihash", "wbtpushfcm", "wbtpushapn",
	}
	secretNames = []string{
		"authorization", "proxyauthorization", "cookie", "setcookie", "jwt", "totp", "pkey",
	}
	// queryNames are secrets only in a URL, elsewhere they are too common.
	queryNames = []string{"code", "sig", "key"}
)

// normalizeName appends to dst the part of name after the last dot, in lower case and without "_" and "-".
func normalizeName(dst []byte, name string) []byte {
	for _, r := range name[strings.LastIndexByte(name, '.')+1:] {
		if r != '_' && r != '-' {
			dst = utf8.AppendRune(dst, unicode.ToLower(r))
		}
	}

	return dst
}

// IsSecretName reports whether values under name are hidden.
func IsSecretName(name string) bool {
	return nameIsSecret(normalizeName(nil, name))
}

// nameIsPassword reports whether even a number under the normalized name is a secret.
func nameIsPassword(name []byte) bool {
	return string(name) == "pass" || hasAnySuffix(name, passwordSuffixes)
}

func nameIsSecret(name []byte) bool {
	return nameIsPassword(name) || isAny(name, secretNames) || hasAnySuffix(name, secretSuffixes)
}

func isAny(name []byte, names []string) bool {
	return slices.ContainsFunc(names, func(s string) bool { return string(name) == s })
}

func hasAnySuffix(name []byte, suffixes []string) bool {
	return slices.ContainsFunc(suffixes, func(suffix string) bool {
		return len(name) >= len(suffix) && string(name[len(name)-len(suffix):]) == suffix
	})
}
