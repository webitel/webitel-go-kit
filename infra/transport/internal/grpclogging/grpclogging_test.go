package grpclogging

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"google.golang.org/grpc/credentials/tls/certprovider/pemfile"
	"google.golang.org/grpc/grpclog"

	"github.com/webitel/webitel-go-kit/pkg/logging"
	"github.com/webitel/webitel-go-kit/pkg/logging/logtest"

	"github.com/webitel/webitel-go-kit/infra/transport/internal/tlstest"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

// useRecorder installs a logger writing to a new recorder for the test.
func useRecorder(t *testing.T) *logtest.Recorder {
	t.Helper()

	rec := logtest.NewRecorder()
	grpclog.SetLoggerV2(newLogger(logging.New(logging.WithProvider(rec))))
	t.Cleanup(install)
	return rec
}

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

func TestRedactsPEMFileKeyPair(t *testing.T) {
	rec := useRecorder(t)

	dir := t.TempDir()
	ca := tlstest.NewCA(t)
	_, certFile, _ := ca.Write(t, dir, "svc")
	_, _, otherKey := ca.Write(t, t.TempDir(), "other")
	keyPEM, err := os.ReadFile(otherKey)
	require.NoError(t, err)
	keyFile := filepath.Join(dir, "mismatched-key.pem")
	require.NoError(t, os.WriteFile(keyFile, keyPEM, 0o600))
	certPEM, err := os.ReadFile(certFile)
	require.NoError(t, err)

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

func TestPassesOtherMessages(t *testing.T) {
	tests := []struct {
		name string
		log  func()
		want string
	}{
		{
			name: "other pemfile warning",
			log: func() {
				grpclog.Component("pemfile").Warningf("certFile (%s) read failed: %v", "/tls/cert.pem", "no such file")
			},
			want: "certFile (/tls/cert.pem) read failed: no such file",
		},
		{
			name: "key pair text in another component",
			log:  func() { grpclog.Component("transport").Warningf("tls.X509KeyPair(%q) failed", "x") },
			want: `tls.X509KeyPair("x") failed`,
		},
		{
			name: "error without component",
			log:  func() { grpclog.Errorf("server failed: %d", 1) },
			want: "server failed: 1",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := useRecorder(t)

			tt.log()

			records := rec.Records()
			require.Len(t, records, 1)
			assert.Equal(t, tt.want, records[0].Body().AsString())
		})
	}
}

// pemBody returns the first base64 line of a PEM block.
func pemBody(pem []byte) string {
	return strings.Split(string(pem), "\n")[1]
}
