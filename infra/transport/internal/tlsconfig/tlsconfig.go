// Package tlsconfig builds gRPC TLS configurations from PEM files reloaded at run time.
package tlsconfig

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/tls/certprovider"
	"google.golang.org/grpc/credentials/tls/certprovider/pemfile"
	"google.golang.org/grpc/security/advancedtls"
)

const refreshDuration = time.Minute

// Files holds PEM file paths.
type Files struct {
	CA   string
	Cert string
	Key  string
}

// Check fails on bad files, where [NewProvider] would wait for valid ones.
func Check(f Files) error {
	if f.CA == "" && f.Cert == "" && f.Key == "" {
		return errors.New("tlsconfig: no files")
	}

	if (f.Cert == "") != (f.Key == "") {
		return errors.New("tlsconfig: cert and key must be set together")
	}

	if f.Cert != "" {
		if filepath.Dir(f.Cert) != filepath.Dir(f.Key) {
			return errors.New("tlsconfig: cert and key must be in one directory")
		}

		if _, err := tls.LoadX509KeyPair(f.Cert, f.Key); err != nil {
			return fmt.Errorf("tlsconfig: load key pair: %w", err)
		}
	}

	if f.CA != "" {
		pem, err := os.ReadFile(f.CA)
		if err != nil {
			return fmt.Errorf("tlsconfig: read CA: %w", err)
		}

		if !x509.NewCertPool().AppendCertsFromPEM(pem) {
			return fmt.Errorf("tlsconfig: CA file %s has no certificates", f.CA)
		}
	}

	return nil
}

// NewProvider keeps the last valid key material when a reread fails.
func NewProvider(f Files) (certprovider.Provider, error) {
	return newProviderWithRefresh(f, refreshDuration)
}

func newProviderWithRefresh(f Files, refresh time.Duration) (certprovider.Provider, error) {
	p, err := pemfile.NewProvider(pemfile.Options{
		CertFile:        f.Cert,
		KeyFile:         f.Key,
		RootFile:        f.CA,
		RefreshDuration: refresh,
	})
	if err != nil {
		return nil, fmt.Errorf("tlsconfig: %w", err)
	}

	return p, nil
}

func ServerConfig(ctx context.Context, p certprovider.Provider, auth tls.ClientAuthType) (*tls.Config, error) {
	km, err := p.KeyMaterial(ctx)
	if err != nil {
		return nil, fmt.Errorf("tlsconfig: get key material: %w", err)
	}

	return &tls.Config{
		Certificates: km.Certs,
		ClientCAs:    km.Roots,
		ClientAuth:   auth,
		MinVersion:   tls.VersionTLS12,
		NextProtos:   []string{"h2"},
	}, nil
}

// With identity set, the client presents the certificate of p.
func ClientCredentials(p certprovider.Provider, identity bool) (credentials.TransportCredentials, error) {
	opts := &advancedtls.Options{
		RootOptions:      advancedtls.RootCertificateOptions{RootProvider: p},
		VerificationType: advancedtls.CertAndHostVerification,
		MinTLSVersion:    tls.VersionTLS12,
		// advancedtls rejects MinTLSVersion when MaxTLSVersion is unset.
		MaxTLSVersion: tls.VersionTLS13,
	}
	if identity {
		opts.IdentityOptions = advancedtls.IdentityCertificateOptions{IdentityProvider: p}
	}

	creds, err := advancedtls.NewClientCreds(opts)
	if err != nil {
		return nil, fmt.Errorf("tlsconfig: %w", err)
	}

	return creds, nil
}

var systemCertPool = x509.SystemCertPool

func HTTPClientConfig(p certprovider.Provider, hasCA bool) *tls.Config {
	cfg := &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetClientCertificate: func(cri *tls.CertificateRequestInfo) (*tls.Certificate, error) {
			km, err := p.KeyMaterial(cri.Context())
			if err != nil {
				return nil, fmt.Errorf("tlsconfig: get key material: %w", err)
			}
			if len(km.Certs) == 0 {
				return &tls.Certificate{}, nil
			}
			return &km.Certs[0], nil
		},
	}
	if !hasCA {
		return cfg
	}

	system, err := systemCertPool()
	if err != nil {
		system = x509.NewCertPool()
	}
	// VerifyConnection, not RootCAs: RootCAs is read once, the CA of p changes.
	cfg.InsecureSkipVerify = true
	cfg.VerifyConnection = func(cs tls.ConnectionState) error {
		if len(cs.PeerCertificates) == 0 {
			return &tls.CertificateVerificationError{
				UnverifiedCertificates: cs.PeerCertificates,
				Err:                    errors.New("tlsconfig: server sent no certificate"),
			}
		}
		if cs.ServerName == "" {
			return &tls.CertificateVerificationError{
				UnverifiedCertificates: cs.PeerCertificates,
				Err:                    errors.New("tlsconfig: server name is required to verify against the CA; use a host name, not an IP address"),
			}
		}
		km, err := p.KeyMaterial(context.Background())
		if err != nil {
			return fmt.Errorf("tlsconfig: get key material: %w", err)
		}
		intermediates := x509.NewCertPool()
		for _, c := range cs.PeerCertificates[1:] {
			intermediates.AddCert(c)
		}
		opts := x509.VerifyOptions{
			DNSName:       cs.ServerName,
			Roots:         km.Roots,
			Intermediates: intermediates,
			KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		}
		_, err = cs.PeerCertificates[0].Verify(opts)
		if err == nil {
			return nil
		}
		opts.Roots = system
		if _, sysErr := cs.PeerCertificates[0].Verify(opts); sysErr == nil {
			return nil
		}
		return &tls.CertificateVerificationError{UnverifiedCertificates: cs.PeerCertificates, Err: err}
	}
	return cfg
}
