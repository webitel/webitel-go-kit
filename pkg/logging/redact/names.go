package redact

import (
	"slices"
	"strings"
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

	nameSeparators = strings.NewReplacer("_", "", "-", "")
)

// normalizeName returns the part of name after the last dot, in lower case and without "_" and "-".
func normalizeName(name string) string {
	return nameSeparators.Replace(strings.ToLower(name[strings.LastIndexByte(name, '.')+1:]))
}

// isPassword reports whether even a number under the normalized name is a secret.
func isPassword(name string) bool {
	return name == "pass" || hasAnySuffix(name, passwordSuffixes)
}

func isSecret(name string) bool {
	return isPassword(name) || slices.Contains(secretNames, name) || hasAnySuffix(name, secretSuffixes)
}

func hasAnySuffix(s string, suffixes []string) bool {
	return slices.ContainsFunc(suffixes, func(suffix string) bool {
		return strings.HasSuffix(s, suffix)
	})
}
