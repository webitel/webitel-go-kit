package grpcadapter

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/credentials/tls/certprovider/pemfile"
	"google.golang.org/grpc/grpclog"

	"github.com/webitel/webitel-go-kit/pkg/logging"
	"github.com/webitel/webitel-go-kit/pkg/logging/logtest"
)

// recordText returns the body and attribute values of every record.
func recordText(rec *logtest.Recorder) string {
	var b strings.Builder
	for _, r := range rec.Records() {
		b.WriteString(r.Body().AsString())
		for _, kv := range r.Attributes() {
			b.WriteString(" " + kv.Value.String())
		}
		b.WriteString("\n")
	}
	return b.String()
}

func newKeyPair(t *testing.T) (certPEM, keyPEM []byte) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	keyDER, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
}

func pemBody(b []byte) string {
	return strings.Split(string(b), "\n")[1]
}

func TestRedactsPEMFileKeyPair(t *testing.T) {
	rec := logtest.NewRecorder()
	grpclog.SetLoggerV2(New(logging.New(logging.WithProvider(rec))))

	dir := t.TempDir()
	certPEM, _ := newKeyPair(t)
	_, keyPEM := newKeyPair(t)
	certFile := filepath.Join(dir, "cert.pem")
	keyFile := filepath.Join(dir, "key.pem")
	require.NoError(t, os.WriteFile(certFile, certPEM, 0o600))
	require.NoError(t, os.WriteFile(keyFile, keyPEM, 0o600))

	p, err := pemfile.NewProvider(pemfile.Options{CertFile: certFile, KeyFile: keyFile, RefreshDuration: time.Hour})
	require.NoError(t, err)
	t.Cleanup(p.Close)

	require.Eventually(t, func() bool { return len(rec.Records()) > 0 }, 5*time.Second, 10*time.Millisecond)

	text := recordText(rec)
	assert.NotContains(t, text, "BEGIN")
	assert.NotContains(t, text, pemBody(certPEM))
	assert.NotContains(t, text, pemBody(keyPEM))

	records := rec.Records()
	require.Len(t, records, 1)
	assert.Equal(t, logging.LevelWarn.Severity(), records[0].Severity())
	assert.Equal(t, redactedKeyPair, records[0].Body().AsString())
	assert.Contains(t, text, "pemfile")
}

func TestRedactsKeyPairInAllVariants(t *testing.T) {
	certPEM, keyPEM := newKeyPair(t)
	msg := "tls.X509KeyPair(" + string(certPEM) + ", " + string(keyPEM) + ") failed: bad"

	tests := []struct {
		name string
		log  func(l grpclog.DepthLoggerV2)
	}{
		{"Info", func(l grpclog.DepthLoggerV2) { l.Info("[pemfile]", msg) }},
		{"Infoln", func(l grpclog.DepthLoggerV2) { l.Infoln("[pemfile]", msg) }},
		{"InfoDepth", func(l grpclog.DepthLoggerV2) { l.InfoDepth(1, "[pemfile]", msg) }},
		{"Warning", func(l grpclog.DepthLoggerV2) { l.Warning("[pemfile]", msg) }},
		{"Warningln", func(l grpclog.DepthLoggerV2) { l.Warningln("[pemfile]", msg) }},
		{"WarningDepth", func(l grpclog.DepthLoggerV2) { l.WarningDepth(1, "[pemfile]", msg) }},
		{"Error", func(l grpclog.DepthLoggerV2) { l.Error("[pemfile]", msg) }},
		{"Errorln", func(l grpclog.DepthLoggerV2) { l.Errorln("[pemfile]", msg) }},
		{"ErrorDepth", func(l grpclog.DepthLoggerV2) { l.ErrorDepth(1, "[pemfile]", msg) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := logtest.NewRecorder()
			tt.log(New(logging.New(logging.WithProvider(rec))))

			require.Len(t, rec.Records(), 1)
			text := recordText(rec)
			assert.NotContains(t, text, "BEGIN")
			assert.NotContains(t, text, pemBody(certPEM))
			assert.NotContains(t, text, pemBody(keyPEM))
			assert.Contains(t, text, redactedKeyPair)
		})
	}
}

func TestPassesOtherMessages(t *testing.T) {
	tests := []struct {
		name string
		log  func(l grpclog.DepthLoggerV2)
		want string
	}{
		{
			name: "other pemfile warning",
			log: func(l grpclog.DepthLoggerV2) {
				l.WarningDepth(1, "[pemfile]", "certFile (/tls/cert.pem) read failed: no such file")
			},
			want: "certFile (/tls/cert.pem) read failed: no such file",
		},
		{
			name: "key pair text in another component",
			log: func(l grpclog.DepthLoggerV2) {
				l.WarningDepth(1, "[transport]", `tls.X509KeyPair("x") failed`)
			},
			want: `tls.X509KeyPair("x") failed`,
		},
		{
			name: "no component",
			log:  func(l grpclog.DepthLoggerV2) { l.Errorf("server failed: %d", 1) },
			want: "server failed: 1",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := logtest.NewRecorder()
			tt.log(New(logging.New(logging.WithProvider(rec))))

			records := rec.Records()
			require.Len(t, records, 1)
			assert.Equal(t, tt.want, records[0].Body().AsString())
		})
	}
}
