package grpcserver

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"time"

	"github.com/webitel/webitel-go-kit/infra/transport/internal/tlsconfig"
)

const (
	defaultMaxMsgSize      = 4 << 20
	defaultShutdownTimeout = 10 * time.Second
)

type Config struct {
	Addr string
	// Advertise defaults to the listen address, with an unspecified host
	// replaced by the node's private IPv4.
	Advertise      string
	TLS            TLS
	MaxRecvMsgSize int
	MaxSendMsgSize int
	// ShutdownTimeout bounds GracefulStop before a forced Stop.
	ShutdownTimeout time.Duration
	// Keep Reflection off on listeners reachable from outside the installation.
	Reflection bool
	// TrustedProxies are the peers whose X-Forwarded-For and X-Real-IP ClientIP trusts.
	TrustedProxies []netip.Prefix
}

type TLS struct {
	Enabled bool
	// CA, Cert and Key are PEM file paths.
	CA         string
	Cert       string
	Key        string
	ClientAuth ClientAuth
}

// ClientAuth values that accept a client certificate verify it against CA.
type ClientAuth uint8

const (
	ClientCertNone ClientAuth = iota
	ClientCertVerifyIfGiven
	ClientCertRequire
)

func (a ClientAuth) tlsType() tls.ClientAuthType {
	switch a {
	case ClientCertVerifyIfGiven:
		return tls.VerifyClientCertIfGiven
	case ClientCertRequire:
		return tls.RequireAndVerifyClientCert
	case ClientCertNone:
		return tls.NoClientCert
	default:
		return tls.NoClientCert
	}
}

func (c Config) withDefaults() Config {
	if c.MaxRecvMsgSize == 0 {
		c.MaxRecvMsgSize = defaultMaxMsgSize
	}

	if c.MaxSendMsgSize == 0 {
		c.MaxSendMsgSize = defaultMaxMsgSize
	}

	if c.ShutdownTimeout == 0 {
		c.ShutdownTimeout = defaultShutdownTimeout
	}

	return c
}

func (c Config) validate() error {
	if c.Addr == "" {
		return errors.New("grpcserver: Config.Addr is required")
	}

	if c.Advertise != "" {
		if err := checkHostPort(c.Advertise); err != nil {
			return fmt.Errorf("grpcserver: Config.Advertise: %w", err)
		}
	}

	if c.MaxRecvMsgSize < 0 {
		return errors.New("grpcserver: Config.MaxRecvMsgSize must not be negative")
	}

	if c.MaxSendMsgSize < 0 {
		return errors.New("grpcserver: Config.MaxSendMsgSize must not be negative")
	}

	if c.ShutdownTimeout < 0 {
		return errors.New("grpcserver: Config.ShutdownTimeout must not be negative")
	}

	if c.TLS.ClientAuth > ClientCertRequire {
		return fmt.Errorf("grpcserver: unknown Config.TLS.ClientAuth %d", c.TLS.ClientAuth)
	}

	if !c.TLS.Enabled {
		return nil
	}

	if c.TLS.Cert == "" || c.TLS.Key == "" {
		return errors.New("grpcserver: Config.TLS.Cert and Config.TLS.Key are required with TLS enabled")
	}

	if c.TLS.CA == "" && c.TLS.ClientAuth != ClientCertNone {
		return errors.New("grpcserver: Config.TLS.CA is required to verify client certificates")
	}

	if err := tlsconfig.Check(c.TLS.files()); err != nil {
		return fmt.Errorf("grpcserver: %w", err)
	}

	return nil
}

func (t TLS) files() tlsconfig.Files {
	return tlsconfig.Files{CA: t.CA, Cert: t.Cert, Key: t.Key}
}

func checkHostPort(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}

	if host == "" {
		return fmt.Errorf("address %s: missing host", addr)
	}

	if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
		return fmt.Errorf("address %s: invalid port", addr)
	}

	return nil
}
