package redact

import (
	"net/url"
	"regexp"
	"strings"
)

var (
	// reURL matches a URL without its scheme, or a path.
	reURL = regexp.MustCompile(`(?::/)?/[^\s"'\\<>]*`)
	// rePort matches what follows a host and a colon, maybe with punctuation or more hosts after the port.
	rePort = regexp.MustCompile(`^\d+(?:$|[/?#]|[,.;:!)\]}][^@]*$)`)
)

// maskURLs hides passwords and secret query parameters of the URLs in s.
func maskURLs(s string) string {
	return reURL.ReplaceAllStringFunc(s, func(u string) string {
		return maskQuery(maskPasswords(u))
	})
}

// maskPasswords hides the password of a URL and of the URLs inside it.
func maskPasswords(u string) string {
	parts := strings.Split(u, "://")

	for i, part := range parts[1:] {
		colon := strings.IndexAny(part, ":/?#")
		if colon < 0 || part[colon] != ':' || part[0] == '[' || rePort.MatchString(part[colon+1:]) {
			continue
		}

		password, host := part[colon+1:], ""

		beforeQuery, _, _ := strings.Cut(password, "?")

		at := strings.LastIndexByte(beforeQuery, '@')
		if at < 0 {
			at = strings.LastIndexByte(password, '@')
		}

		if at >= 0 {
			password, host = password[:at], password[at:]
		}

		parts[i+1] = part[:colon+1] + secretTag(password) + host
	}

	return strings.Join(parts, "://")
}

// maskQuery hides secret query parameters of a URL.
func maskQuery(u string) string {
	p := patch{src: u}
	name := -1

	for i := 0; i < len(u); i++ {
		switch u[i] {
		case '?', '&', '#':
			name = i + 1
		case '=':
			if name >= 0 && isSecretParam(u[name:i]) {
				end := len(u)
				if n := strings.IndexAny(u[i:], "&#"); n >= 0 {
					end = i + n
				}

				p.replace(i+1, end, secretTag(u[i+1:end]))
				i = end - 1
			}

			name = -1
		}
	}

	return p.String()
}

func isSecretParam(name string) bool {
	if decoded, err := url.QueryUnescape(name); err == nil {
		name = decoded
	}

	var buf [64]byte

	normalized := normalizeName(buf[:0], name)

	return nameIsSecret(normalized) || isAny(normalized, queryNames)
}
