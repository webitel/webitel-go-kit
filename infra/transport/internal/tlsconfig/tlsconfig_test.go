package tlsconfig

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"net"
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

// handshake runs both sides of a TLS handshake over net.Pipe. After a
// successful handshake the server sends one byte, so a client certificate
// rejected by the server fails the client's read.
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

// replaceFile writes data to a temporary file next to name and renames it
// over name.
func replaceFile(t *testing.T, name string, data []byte) {
	t.Helper()

	tmp := name + ".tmp"
	require.NoError(t, os.WriteFile(tmp, data, 0o600))
	require.NoError(t, os.Rename(tmp, name))
}
