// Package tlsconfig builds TLS configurations for gRPC servers and clients from
// PEM files that are reloaded while the process runs.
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

// refreshDuration is how often a provider rereads the files.
const refreshDuration = time.Minute

// Files holds paths to PEM files. CA holds the certificates that verify the
// peer; Cert and Key hold the own certificate chain and its private key.
type Files struct {
	CA   string
	Cert string
	Key  string
}

// Check reads and parses the files once. Cert and Key must be set together
// and lie in one directory, and CA must contain at least one certificate.
//
// A provider skips files it cannot read or parse and waits for the first
// successful read, so Check is meant to run before [NewProvider].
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

// NewProvider returns a provider that rereads the files every minute. When a
// reread fails, the provider keeps the last valid key material. The caller
// must call Close on the provider to stop the reread goroutine.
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

// ServerConfig returns a server configuration with the current certificate
// and client CAs of p. It is meant for [tls.Config.GetConfigForClient], so
// every connection gets the key material that p holds at that moment.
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

// ClientCredentials returns client credentials that verify the server
// certificate chain and host name against the CA of p. With identity set, the
// client presents the certificate of p.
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
