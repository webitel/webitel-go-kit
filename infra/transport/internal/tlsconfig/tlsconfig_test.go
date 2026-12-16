package tlsconfig

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/tls/certprovider"

	"github.com/webitel/webitel-go-kit/infra/transport/internal/tlstest"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func TestCheck(t *testing.T) {
	tests := []struct {
		name    string
		files   func(t *testing.T, dir string) Files
		wantErr string
	}{
		{
			name: "CA and key pair",
			files: func(t *testing.T, dir string) Files {
				t.Helper()

				caFile, certFile, keyFile := tlstest.NewCA(t).Write(t, dir, "svc")

				return Files{CA: caFile, Cert: certFile, Key: keyFile}
			},
		},
		{
			name: "CA only",
			files: func(t *testing.T, dir string) Files {
				t.Helper()

				caFile, _, _ := tlstest.NewCA(t).Write(t, dir, "svc")

				return Files{CA: caFile}
			},
		},
		{
			name:    "no files",
			files:   func(*testing.T, string) Files { return Files{} },
			wantErr: "no files",
		},
		{
			name: "cert without key",
			files: func(t *testing.T, dir string) Files {
				t.Helper()

				_, certFile, _ := tlstest.NewCA(t).Write(t, dir, "svc")

				return Files{Cert: certFile}
			},
			wantErr: "together",
		},
		{
			name: "key in another directory",
			files: func(t *testing.T, dir string) Files {
				t.Helper()

				_, certFile, keyFile := tlstest.NewCA(t).Write(t, dir, "svc")
				other := filepath.Join(t.TempDir(), "key.pem")
				require.NoError(t, os.Rename(keyFile, other))

				return Files{Cert: certFile, Key: other}
			},
			wantErr: "one directory",
		},
		{
			name: "garbage in cert",
			files: func(t *testing.T, dir string) Files {
				t.Helper()

				_, certFile, keyFile := tlstest.NewCA(t).Write(t, dir, "svc")
				require.NoError(t, os.WriteFile(certFile, []byte("garbage"), 0o600))

				return Files{Cert: certFile, Key: keyFile}
			},
			wantErr: "key pair",
		},
		{
			name: "CA without certificates",
			files: func(t *testing.T, dir string) Files {
				t.Helper()

				caFile := filepath.Join(dir, "ca.pem")
				require.NoError(t, os.WriteFile(caFile, []byte("not a cert"), 0o600))

				return Files{CA: caFile}
			},
			wantErr: "no certificates",
		},
		{
			name: "missing file",
			files: func(t *testing.T, dir string) Files {
				t.Helper()

				return Files{CA: filepath.Join(dir, "ca.pem")}
			},
			wantErr: "read CA",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Check(tt.files(t, t.TempDir()))
			if tt.wantErr == "" {
				require.NoError(t, err)

				return
			}

			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}

func TestProviderReload(t *testing.T) {
	ca := tlstest.NewCA(t)
	dir := t.TempDir()
	caFile, certFile, keyFile := ca.Write(t, dir, "svc")
	p, err := newProviderWithRefresh(Files{CA: caFile, Cert: certFile, Key: keyFile}, 20*time.Millisecond)
	require.NoError(t, err)
	t.Cleanup(p.Close)

	require.Equal(t, leafSerial(t, certFile), currentSerial(t, p))

	_, newCertFile, newKeyFile := ca.Write(t, t.TempDir(), "svc")
	want := leafSerial(t, newCertFile)
	replaceFile(t, keyFile, readFile(t, newKeyFile))
	replaceFile(t, certFile, readFile(t, newCertFile))

	require.Eventually(t, func() bool {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()

		km, err := p.KeyMaterial(ctx)

		return err == nil && km.Certs[0].Leaf.SerialNumber.String() == want
	}, 2*time.Second, 10*time.Millisecond)
}

func TestProviderKeepsLastGoodPair(t *testing.T) {
	const refresh = 20 * time.Millisecond

	ca := tlstest.NewCA(t)
	dir := t.TempDir()
	caFile, certFile, keyFile := ca.Write(t, dir, "svc")
	p, err := newProviderWithRefresh(Files{CA: caFile, Cert: certFile, Key: keyFile}, refresh)
	require.NoError(t, err)
	t.Cleanup(p.Close)

	want := leafSerial(t, certFile)
	require.Equal(t, want, currentSerial(t, p))

	// A new certificate next to the old key does not form a valid pair.
	_, otherCertFile, _ := ca.Write(t, t.TempDir(), "svc")
	replaceFile(t, certFile, readFile(t, otherCertFile))
	time.Sleep(5 * refresh)
	assert.Equal(t, want, currentSerial(t, p))

	replaceFile(t, caFile, []byte("garbage"))
	time.Sleep(5 * refresh)

	km := keyMaterial(t, p)
	_, err = km.Certs[0].Leaf.Verify(x509.VerifyOptions{
		Roots:     km.Roots,
		DNSName:   "svc",
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	})
	assert.NoError(t, err)
}

func TestHandshake(t *testing.T) {
	ca := tlstest.NewCA(t)
	serverCA, serverCert, serverKey := ca.Write(t, t.TempDir(), "svc")
	clientCA, clientCert, clientKey := ca.Write(t, t.TempDir(), "client")

	serverProvider, err := NewProvider(Files{CA: serverCA, Cert: serverCert, Key: serverKey})
	require.NoError(t, err)
	t.Cleanup(serverProvider.Close)

	tests := []struct {
		name           string
		auth           tls.ClientAuthType
		clientIdentity bool
		authority      string
		wantErr        string
	}{
		{
			name:           "client certificate required and given",
			auth:           tls.RequireAndVerifyClientCert,
			clientIdentity: true,
			authority:      "svc",
		},
		{
			name:           "authority not in server certificate",
			auth:           tls.RequireAndVerifyClientCert,
			clientIdentity: true,
			authority:      "other",
			wantErr:        "not other",
		},
		{
			name:      "client certificate required and missing",
			auth:      tls.RequireAndVerifyClientCert,
			authority: "svc",
			wantErr:   "certificate required",
		},
		{
			name:      "client certificate verified if given",
			auth:      tls.VerifyClientCertIfGiven,
			authority: "svc",
		},
		{
			name:      "no client certificate",
			auth:      tls.NoClientCert,
			authority: "svc",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			files := Files{CA: clientCA}
			if tt.clientIdentity {
				files.Cert, files.Key = clientCert, clientKey
			}

			clientProvider, err := NewProvider(files)
			require.NoError(t, err)
			t.Cleanup(clientProvider.Close)

			clientCreds, err := ClientCredentials(clientProvider, tt.clientIdentity)
			require.NoError(t, err)

			serverCreds := credentials.NewTLS(&tls.Config{
				GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
					return ServerConfig(hello.Context(), serverProvider, tt.auth)
				},
			})

			err = handshake(t, serverCreds, clientCreds, tt.authority)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)

				return
			}

			require.NoError(t, err)
		})
	}
}

// The server sends a byte after the handshake, so a rejected client
// certificate fails the client's read.
func handshake(t *testing.T, server, client credentials.TransportCredentials, authority string) error {
	t.Helper()

	serverConn, clientConn := net.Pipe()
	serverErr := make(chan error, 1)

	go func() {
		defer serverConn.Close()

		conn, _, err := server.ServerHandshake(serverConn)
		if err == nil {
			_, err = conn.Write([]byte{1})
		}

		serverErr <- err
	}()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	conn, _, err := client.ClientHandshake(ctx, authority, clientConn)
	if err == nil {
		_, err = io.ReadFull(conn, make([]byte, 1))
	}

	clientConn.Close()

	return errors.Join(err, <-serverErr)
}

func keyMaterial(t *testing.T, p certprovider.Provider) *certprovider.KeyMaterial {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()

	km, err := p.KeyMaterial(ctx)
	require.NoError(t, err)
	require.Len(t, km.Certs, 1)

	return km
}

func currentSerial(t *testing.T, p certprovider.Provider) string {
	t.Helper()

	return keyMaterial(t, p).Certs[0].Leaf.SerialNumber.String()
}

func leafSerial(t *testing.T, certFile string) string {
	t.Helper()

	block, _ := pem.Decode(readFile(t, certFile))
	require.NotNil(t, block)
	cert, err := x509.ParseCertificate(block.Bytes)
	require.NoError(t, err)

	return cert.SerialNumber.String()
}

func readFile(t *testing.T, name string) []byte {
	t.Helper()

	data, err := os.ReadFile(name)
	require.NoError(t, err)

	return data
}

func replaceFile(t *testing.T, name string, data []byte) {
	t.Helper()

	tmp := name + ".tmp"
	require.NoError(t, os.WriteFile(tmp, data, 0o600))
	require.NoError(t, os.Rename(tmp, name))
}

// emptySystemPool makes tests trust only the CA of the provider.
func emptySystemPool(t *testing.T) {
	t.Helper()

	orig := systemCertPool
	systemCertPool = func() (*x509.CertPool, error) { return x509.NewCertPool(), nil }
	t.Cleanup(func() { systemCertPool = orig })
}

// startTLSServer starts a TLS server with a certificate from ca and a localhost URL.
func startTLSServer(t *testing.T, ca *tlstest.CA, clientCAs *x509.CertPool, dnsNames ...string) (*httptest.Server, string) {
	t.Helper()

	_, certFile, keyFile := ca.Write(t, t.TempDir(), dnsNames...)
	pair, err := tls.LoadX509KeyPair(certFile, keyFile)
	require.NoError(t, err)

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.TLS.PeerCertificates) > 0 {
			_, _ = io.WriteString(w, r.TLS.PeerCertificates[0].SerialNumber.String())
		}
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
	if clientCAs != nil {
		srv.TLS.ClientCAs = clientCAs
		srv.TLS.ClientAuth = tls.RequireAndVerifyClientCert
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)

	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	return srv, "https://localhost:" + u.Port()
}

func httpClient(cfg *tls.Config) *http.Client {
	tr := &http.Transport{TLSClientConfig: cfg}
	return &http.Client{Transport: tr, Timeout: 5 * time.Second}
}

func get(t *testing.T, c *http.Client, target string) (string, error) {
	t.Helper()

	t.Cleanup(c.CloseIdleConnections)
	resp, err := c.Get(target)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	return string(body), err
}

func TestHTTPClientConfig_VerifiesWithCA(t *testing.T) {
	emptySystemPool(t)

	ca := tlstest.NewCA(t)
	caFile, _, _ := ca.Write(t, t.TempDir(), "client")
	p, err := newProviderWithRefresh(Files{CA: caFile}, time.Minute)
	require.NoError(t, err)
	t.Cleanup(p.Close)
	c := httpClient(HTTPClientConfig(p, true))

	tests := []struct {
		name     string
		issuer   *tlstest.CA
		dnsNames []string
		wantErr  bool
	}{
		{name: "same CA and host", issuer: ca, dnsNames: []string{"localhost"}},
		{name: "another CA", issuer: tlstest.NewCA(t), dnsNames: []string{"localhost"}, wantErr: true},
		{name: "other host name", issuer: ca, dnsNames: []string{"other.test"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, target := startTLSServer(t, tt.issuer, nil, tt.dnsNames...)
			_, err := get(t, c, target)
			if tt.wantErr {
				require.Error(t, err)
				assert.ErrorAs(t, err, new(*tls.CertificateVerificationError))
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestHTTPClientConfig_ReloadsCA(t *testing.T) {
	emptySystemPool(t)

	oldCA, newCA := tlstest.NewCA(t), tlstest.NewCA(t)
	caFile, _, _ := oldCA.Write(t, t.TempDir(), "client")
	p, err := newProviderWithRefresh(Files{CA: caFile}, 10*time.Millisecond)
	require.NoError(t, err)
	t.Cleanup(p.Close)
	c := httpClient(HTTPClientConfig(p, true))

	_, target := startTLSServer(t, newCA, nil, "localhost")
	_, err = get(t, c, target)
	require.Error(t, err)

	newCAFile, _, _ := newCA.Write(t, t.TempDir(), "client")
	replaceFile(t, caFile, readFile(t, newCAFile))

	require.Eventually(t, func() bool {
		c.CloseIdleConnections()
		_, err := get(t, c, target)
		return err == nil
	}, 2*time.Second, 10*time.Millisecond)
}

func TestHTTPClientConfig_ClientCert(t *testing.T) {
	emptySystemPool(t)

	ca := tlstest.NewCA(t)
	caFile, certFile, keyFile := ca.Write(t, t.TempDir(), "client")
	p, err := newProviderWithRefresh(Files{CA: caFile, Cert: certFile, Key: keyFile}, time.Minute)
	require.NoError(t, err)
	t.Cleanup(p.Close)

	_, target := startTLSServer(t, ca, ca.Pool(), "localhost")
	got, err := get(t, httpClient(HTTPClientConfig(p, true)), target)
	require.NoError(t, err)
	assert.Equal(t, leafSerial(t, certFile), got)
}

func TestHTTPClientConfig_NoCA(t *testing.T) {
	ca := tlstest.NewCA(t)
	_, certFile, keyFile := ca.Write(t, t.TempDir(), "client")
	p, err := newProviderWithRefresh(Files{Cert: certFile, Key: keyFile}, time.Minute)
	require.NoError(t, err)
	t.Cleanup(p.Close)

	cfg := HTTPClientConfig(p, false)
	assert.False(t, cfg.InsecureSkipVerify)
	assert.Nil(t, cfg.VerifyConnection)
	assert.Equal(t, uint16(tls.VersionTLS12), cfg.MinVersion)

	// The system pool does not hold the test CA, so the standard check fails.
	_, target := startTLSServer(t, ca, nil, "localhost")
	_, err = get(t, httpClient(cfg), target)
	var verr *tls.CertificateVerificationError
	require.ErrorAs(t, err, &verr)
}

func TestHTTPClientConfig_SystemRoots(t *testing.T) {
	// The server certificate comes from a CA that only the system pool trusts.
	systemCA := tlstest.NewCA(t)
	orig := systemCertPool
	systemCertPool = func() (*x509.CertPool, error) { return systemCA.Pool(), nil }
	t.Cleanup(func() { systemCertPool = orig })

	providerCA := tlstest.NewCA(t)
	caFile, _, _ := providerCA.Write(t, t.TempDir(), "client")
	p, err := newProviderWithRefresh(Files{CA: caFile}, time.Minute)
	require.NoError(t, err)
	t.Cleanup(p.Close)

	_, target := startTLSServer(t, systemCA, nil, "localhost")
	_, err = get(t, httpClient(HTTPClientConfig(p, true)), target)
	require.NoError(t, err)
}

func TestHTTPClientConfig_RefusesIPTarget(t *testing.T) {
	emptySystemPool(t)

	// The certificate carries the IP address, yet the name cannot be verified.
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "ip test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	require.NoError(t, err)
	caCert, err := x509.ParseCertificate(caDER)
	require.NoError(t, err)

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	leafDER, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "ip test leaf"},
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}, caCert, &leafKey.PublicKey, caKey)
	require.NoError(t, err)

	caFile := filepath.Join(t.TempDir(), "ca.pem")
	require.NoError(t, os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), 0o600))
	p, err := newProviderWithRefresh(Files{CA: caFile}, time.Minute)
	require.NoError(t, err)
	t.Cleanup(p.Close)

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{leafDER}, PrivateKey: leafKey}}}
	srv.StartTLS()
	t.Cleanup(srv.Close)

	_, err = get(t, httpClient(HTTPClientConfig(p, true)), "https://127.0.0.1:"+mustPort(t, srv.URL))
	require.ErrorContains(t, err, "server name is required")
	assert.ErrorAs(t, err, new(*tls.CertificateVerificationError))
}

func mustPort(t *testing.T, rawURL string) string {
	t.Helper()

	u, err := url.Parse(rawURL)
	require.NoError(t, err)
	return u.Port()
}
