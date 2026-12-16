package httpclient

import (
	"net/url"
	"strings"
)

const redacted = "REDACTED"

func redactURL(u *url.URL) string {
	if u == nil {
		return ""
	}

	r := *u
	if r.User != nil {
		if _, ok := r.User.Password(); ok {
			r.User = url.UserPassword(redacted, redacted)
		} else {
			r.User = url.User(redacted)
		}
	}
	r.RawQuery = redactQuery(r.RawQuery)

	return r.String()
}

// redactQuery replaces the values of q and its parts without "=", which may be values too.
func redactQuery(q string) string {
	if q == "" {
		return q
	}

	parts := strings.Split(q, "&")
	for i, p := range parts {
		key, value, ok := strings.Cut(p, "=")
		switch {
		case !ok && p != "":
			parts[i] = redacted
		case value != "":
			parts[i] = key + "=" + redacted
		}
	}

	return strings.Join(parts, "&")
}

func redactError(err error) error {
	ue, ok := err.(*url.Error)
	if !ok {
		return err
	}

	link := redacted
	if u, perr := url.Parse(ue.URL); perr == nil {
		link = redactURL(u)
	}

	return &url.Error{Op: ue.Op, URL: link, Err: ue.Err}
}
