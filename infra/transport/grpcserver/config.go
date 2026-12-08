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

// Config is the deployment side of a gRPC server. Zero fields take defaults.
type Config struct {
	// Addr is the listen address, "host:port". A host of "", "0.0.0.0" or "::"
	// listens on every interface; port 0 picks a free port.
	Addr string
	// Advertise is the "host:port" registered in service discovery. Empty means
	// the listen address, with an unspecified host replaced by the node's
	// private IPv4.
	Advertise string
	TLS       TLS
	// MaxRecvMsgSize and MaxSendMsgSize are in bytes; zero means 4 MiB.
	MaxRecvMsgSize int
	MaxSendMsgSize int
	// ShutdownTimeout bounds GracefulStop before Stop; zero means 10s.
	ShutdownTimeout time.Duration
	// Reflection registers the reflection service. Keep it off on listeners
	// reachable from outside the installation.
	Reflection bool
	// TrustedProxies are the peers whose X-Forwarded-For and X-Real-IP are
	// trusted by ClientIP. Empty trusts none.
	TrustedProxies []netip.Prefix
}

// TLS configures the server certificate and client certificate checks.
type TLS struct {
	// Enabled turns TLS on. Cert and Key are then required, and CA too unless
	// ClientAuth is ClientCertNone.
	Enabled    bool
	CA         string // path to PEM bundle that verifies client certificates
	Cert       string // path to PEM certificate
	Key        string // path to PEM private key
	ClientAuth ClientAuth
}

// ClientAuth is how the server treats client certificates. Every value that
// accepts a certificate also verifies it against CA.
type ClientAuth uint8

const (
	ClientCertNone          ClientAuth = iota // no client certificate asked
	ClientCertVerifyIfGiven                   // optional; verified when sent
	ClientCertRequire                         // mutual TLS
)

// tlsType returns the crypto/tls policy for a.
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

// withDefaults returns c with zero fields set to their defaults.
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

// validate checks c and, with TLS enabled, reads and parses its files.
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

// checkHostPort reports whether addr is "host:port" with a non-empty host and
// a port in 1..65535.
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
