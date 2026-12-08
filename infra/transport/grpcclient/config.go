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

// Config is the deployment side of a gRPC client. Zero fields take defaults.
type Config struct {
	TLS TLS
	// Timeout is the deadline of a unary call that has none; zero means 10s.
	// Streams get no deadline.
	Timeout time.Duration
	// MaxRecvMsgSize is in bytes; zero means 4 MiB.
	MaxRecvMsgSize int
}

// TLS configures the connection security.
type TLS struct {
	// Enabled turns TLS on. CA is then required.
	Enabled bool
	CA      string // path to PEM bundle that verifies the server certificate
	Cert    string // path to PEM client certificate, for mutual TLS
	Key     string // path to PEM client private key
	// ServerName is the host name the server certificate is verified for.
	// Empty means the host of the target: the service name for
	// "discovery:///name", the host for "dns:///host:port".
	ServerName string
}

// withDefaults returns c with zero fields set to their defaults.
func (c Config) withDefaults() Config {
	if c.Timeout == 0 {
		c.Timeout = defaultTimeout
	}

	if c.MaxRecvMsgSize == 0 {
		c.MaxRecvMsgSize = defaultMaxRecvMsgSize
	}

	return c
}

// validate checks c and, with TLS enabled, its files.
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

// RetryPolicy is the retry policy of the service config. Zero fields take
// defaults: 3 attempts, 100ms initial and 1s maximum backoff, multiplier 2
// and retries on Unavailable.
type RetryPolicy struct {
	// MaxAttempts is the total number of attempts, the first one included;
	// 1 turns retries off. gRPC caps it at 5: a larger value is treated as 5.
	MaxAttempts       int
	InitialBackoff    time.Duration
	MaxBackoff        time.Duration
	BackoffMultiplier float64
	// Codes are the status codes that are retried.
	Codes []codes.Code
}
