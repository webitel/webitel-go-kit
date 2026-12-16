package httpclient

import (
	"fmt"
	"time"
)

const (
	defaultDialTimeout           = 10 * time.Second
	defaultTLSHandshakeTimeout   = 10 * time.Second
	defaultResponseHeaderTimeout = 30 * time.Second
	defaultIdleConnTimeout       = 90 * time.Second
)

type Config struct {
	TLS TLS

	DialTimeout time.Duration

	TLSHandshakeTimeout time.Duration

	ResponseHeaderTimeout time.Duration

	IdleConnTimeout time.Duration
}

type TLS struct {
	CA string

	Cert string
	Key  string
}

func (t TLS) enabled() bool {
	return t.CA != "" || t.Cert != "" || t.Key != ""
}

func (c Config) withDefaults() (Config, error) {
	for _, f := range []struct {
		name string
		v    *time.Duration
		def  time.Duration
	}{
		{"DialTimeout", &c.DialTimeout, defaultDialTimeout},
		{"TLSHandshakeTimeout", &c.TLSHandshakeTimeout, defaultTLSHandshakeTimeout},
		{"ResponseHeaderTimeout", &c.ResponseHeaderTimeout, defaultResponseHeaderTimeout},
		{"IdleConnTimeout", &c.IdleConnTimeout, defaultIdleConnTimeout},
	} {
		if *f.v < 0 {
			return c, fmt.Errorf("httpclient: %s must not be negative", f.name)
		}
		if *f.v == 0 {
			*f.v = f.def
		}
	}

	return c, nil
}
