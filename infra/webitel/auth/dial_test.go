package auth

import (
	"cmp"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	authgrpc "buf.build/gen/go/webitel/webitel-go/grpc/go/_gogrpc"
	authpb "buf.build/gen/go/webitel/webitel-go/protocolbuffers/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"

	"github.com/webitel/webitel-go-kit/infra/discovery"
	"github.com/webitel/webitel-go-kit/infra/transport/grpcclient"
	"github.com/webitel/webitel-go-kit/pkg/logging"
)

type authServer struct {
	authgrpc.UnimplementedAuthServer
	calls atomic.Int32
}

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func (s *authServer) UserInfo(ctx context.Context, _ *authpb.UserinfoRequest) (*authpb.Userinfo, error) {
	s.calls.Add(1)
	md, _ := metadata.FromIncomingContext(ctx)
	if len(md.Get(TokenHeader)) == 0 {
		return nil, assert.AnError
	}

	return testInfo(), nil
}

// stubDiscovery serves one instance for one service name and records the names asked for.
type stubDiscovery struct {
	discovery.Discovery
	service  string
	addr     string
	scheme   string // endpoint scheme, "grpc" when empty
	watching chan string
}

func (d *stubDiscovery) GetWatcher(_ context.Context, name string) (discovery.Watcher, error) {
	d.watching <- name
	w := &stubWatcher{stop: make(chan struct{})}
	if name == d.service {
		scheme := cmp.Or(d.scheme, "grpc")
		w.ins = []*discovery.ServiceInstance{{Id: "1", Name: name, Endpoints: []string{scheme + "://" + d.addr}}}
	}

	return w, nil
}

type stubWatcher struct {
	ins  []*discovery.ServiceInstance
	sent bool
	stop chan struct{}
}

func (w *stubWatcher) Next() ([]*discovery.ServiceInstance, error) {
	if !w.sent {
		w.sent = true

		return w.ins, nil
	}
	<-w.stop

	return nil, context.Canceled
}

func (w *stubWatcher) Stop() error {
	close(w.stop)

	return nil
}

func startServer(t *testing.T, opts ...grpc.ServerOption) (*authServer, string) {
	t.Helper()

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	srv := grpc.NewServer(opts...)
	s := &authServer{}
	authgrpc.RegisterAuthServer(srv, s)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	return s, lis.Addr().String()
}

func session(t *testing.T, c *Client) (*Session, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	return c.Session(ctx, "token")
}

func TestDial(t *testing.T) {
	tests := []struct {
		name    string
		opts    []DialOption
		service string // registered in discovery and expected as the target
	}{
		{"custom service", []DialOption{WithService("custom.app")}, "custom.app"},
		{"default service", nil, DefaultService},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, addr := startServer(t)
			d := &stubDiscovery{service: tt.service, addr: addr, watching: make(chan string, 4)}

			c, err := Dial(d, grpcclient.Config{}, tt.opts...)
			require.NoError(t, err)
			t.Cleanup(func() { _ = c.Close() })

			got, err := session(t, c)
			require.NoError(t, err, "round trip through the discovery resolver")
			assert.Equal(t, int64(3), got.DomainID)
			assert.Equal(t, tt.service, <-d.watching)
		})
	}
}

func TestDialOptions(t *testing.T) {
	_, addr := startServer(t)
	d := &stubDiscovery{service: DefaultService, addr: addr, watching: make(chan string, 4)}

	var intercepted atomic.Bool

	c, err := Dial(d, grpcclient.Config{},
		WithLogger(logging.New()),
		WithDialOptions(grpc.WithChainUnaryInterceptor(func(
			ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption,
		) error {
			intercepted.Store(true)

			return invoker(ctx, method, req, reply, cc, opts...)
		})),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })

	_, err = session(t, c)
	require.NoError(t, err)
	assert.True(t, intercepted.Load(), "WithDialOptions reaches the connection")
}

func TestDialTLS(t *testing.T) {
	caFile, serverCreds, clientCert, clientKey := newTLSFiles(t, DefaultService)
	_, addr := startServer(t, grpc.Creds(serverCreds))
	d := &stubDiscovery{service: DefaultService, scheme: "grpcs", addr: addr, watching: make(chan string, 4)}

	tests := []struct {
		name    string
		cfg     grpcclient.TLS
		wantErr bool
	}{
		{"server verified with the CA", grpcclient.TLS{Enabled: true, CA: caFile}, false},
		{"client certificate", grpcclient.TLS{Enabled: true, CA: caFile, Cert: clientCert, Key: clientKey}, false},
		{"wrong server name", grpcclient.TLS{Enabled: true, CA: caFile, ServerName: "other.app"}, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := Dial(d, grpcclient.Config{TLS: tt.cfg})
			require.NoError(t, err)
			t.Cleanup(func() { _ = c.Close() })

			_, err = session(t, c)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestDialTLSMissingCA(t *testing.T) {
	d := &stubDiscovery{service: DefaultService, watching: make(chan string, 4)}

	c, err := Dial(d, grpcclient.Config{TLS: grpcclient.TLS{Enabled: true}})
	require.Error(t, err)
	assert.Nil(t, c)
	assert.Contains(t, err.Error(), "auth: dial "+DefaultService+":")
}

func TestDialCachesAndCloses(t *testing.T) {
	s, addr := startServer(t)
	d := &stubDiscovery{service: DefaultService, addr: addr, watching: make(chan string, 4)}

	c, err := Dial(d, grpcclient.Config{})
	require.NoError(t, err)

	_, err = session(t, c)
	require.NoError(t, err)
	// the ristretto cache admits entries asynchronously: poll until a call is served from it
	require.Eventually(t, func() bool {
		before := s.calls.Load()
		_, err := session(t, c)

		return err == nil && s.calls.Load() == before
	}, 5*time.Second, 10*time.Millisecond, "a repeated call is served from the cache")

	require.NoError(t, c.Close())
	assert.NoError(t, c.Close(), "Close is idempotent")
	_, err = c.client.UserInfo(context.Background(), &authpb.UserinfoRequest{})
	assert.Error(t, err, "Close closes the connection")
}

func TestDialNilDiscovery(t *testing.T) {
	c, err := Dial(nil, grpcclient.Config{})
	assert.Error(t, err)
	assert.Nil(t, c)
}

func TestNewDoesNotCloseCallerConn(t *testing.T) {
	s, addr := startServer(t)
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	c := New(authgrpc.NewAuthClient(conn))
	require.NoError(t, c.Close())

	_, err = authgrpc.NewAuthClient(conn).UserInfo(
		metadata.AppendToOutgoingContext(context.Background(), TokenHeader, "t"), &authpb.UserinfoRequest{})
	require.NoError(t, err, "the caller's connection stays open")
	assert.EqualValues(t, 1, s.calls.Load())
}

// newTLSFiles writes a CA bundle and a client certificate to disk and returns them with the
// credentials of a server certificate for host.
func newTLSFiles(t *testing.T, host string) (caFile string, server credentials.TransportCredentials, certFile, keyFile string) {
	t.Helper()

	newKey := func() *ecdsa.PrivateKey {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(t, err)

		return k
	}
	sign := func(tpl *x509.Certificate, pub *ecdsa.PublicKey, parent *x509.Certificate, parentKey *ecdsa.PrivateKey) []byte {
		der, err := x509.CreateCertificate(rand.Reader, tpl, parent, pub, parentKey)
		require.NoError(t, err)

		return der
	}
	now := time.Now()
	template := func(serial int64, cn string, ca bool, usage x509.ExtKeyUsage) *x509.Certificate {
		tpl := &x509.Certificate{
			SerialNumber:          big.NewInt(serial),
			Subject:               pkix.Name{CommonName: cn},
			NotBefore:             now.Add(-time.Hour),
			NotAfter:              now.Add(time.Hour),
			KeyUsage:              x509.KeyUsageDigitalSignature,
			ExtKeyUsage:           []x509.ExtKeyUsage{usage},
			BasicConstraintsValid: true,
			IsCA:                  ca,
		}
		if ca {
			tpl.KeyUsage |= x509.KeyUsageCertSign
		}

		return tpl
	}
	dir := t.TempDir()
	write := func(name, typ string, der []byte) string {
		p := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(p, pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der}), 0o600))

		return p
	}

	caKey := newKey()
	caTpl := template(1, "test ca", true, x509.ExtKeyUsageServerAuth)
	caDER := sign(caTpl, &caKey.PublicKey, caTpl, caKey)
	caCert, err := x509.ParseCertificate(caDER)
	require.NoError(t, err)

	caFile = write("ca.pem", "CERTIFICATE", caDER)

	serverKey := newKey()
	serverTpl := template(2, host, false, x509.ExtKeyUsageServerAuth)
	serverTpl.DNSNames = []string{host}
	serverDER := sign(serverTpl, &serverKey.PublicKey, caCert, caKey)
	server = credentials.NewTLS(&tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{serverDER}, PrivateKey: serverKey}}})

	clientKey := newKey()
	clientDER := sign(template(3, "client", false, x509.ExtKeyUsageClientAuth), &clientKey.PublicKey, caCert, caKey)
	keyDER, err := x509.MarshalECPrivateKey(clientKey)
	require.NoError(t, err)

	return caFile, server, write("client.pem", "CERTIFICATE", clientDER), write("client.key", "EC PRIVATE KEY", keyDER)
}
