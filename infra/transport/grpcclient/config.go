package grpcclient

import (
	"errors"
	"fmt"
	"time"

	"google.golang.org/grpc/codes"

	"github.com/webitel/webitel-go-kit/infra/transport/internal/tlsconfig"
)

const (
	defaultTimeout        = 10 * time.Second
	defaultMaxRecvMsgSize = 4 << 20
)

type Config struct {
	TLS TLS
	// Timeout applies to unary calls without a deadline; streams get none.
	Timeout        time.Duration
	MaxRecvMsgSize int
}

type TLS struct {
	Enabled bool
	// CA, Cert and Key are PEM file paths, re-read every minute.
	CA   string
	Cert string
	Key  string
	// ServerName replaces the target host in certificate verification and
	// in :authority.
	ServerName string
}

func (c Config) withDefaults() Config {
	if c.Timeout == 0 {
		c.Timeout = defaultTimeout
	}

	if c.MaxRecvMsgSize == 0 {
		c.MaxRecvMsgSize = defaultMaxRecvMsgSize
	}

	return c
}

func (c Config) validate() error {
	if c.Timeout < 0 {
		return errors.New("grpcclient: Config.Timeout must not be negative")
	}

	if c.MaxRecvMsgSize < 0 {
		return errors.New("grpcclient: Config.MaxRecvMsgSize must not be negative")
	}

	if !c.TLS.Enabled {
		if c.TLS.ServerName != "" {
			return errors.New("grpcclient: Config.TLS.ServerName needs TLS enabled")
		}

		return nil
	}

	if c.TLS.CA == "" {
		return errors.New("grpcclient: tls: ca is required")
	}

	files := tlsconfig.Files{CA: c.TLS.CA, Cert: c.TLS.Cert, Key: c.TLS.Key}
	if err := tlsconfig.Check(files); err != nil {
		return fmt.Errorf("grpcclient: tls: %w", err)
	}

	return nil
}

type RetryPolicy struct {
	// MaxAttempts is the total number of attempts, the first one included;
	// 1 turns retries off.
	MaxAttempts       int
	InitialBackoff    time.Duration
	MaxBackoff        time.Duration
	BackoffMultiplier float64
	Codes             []codes.Code
}
