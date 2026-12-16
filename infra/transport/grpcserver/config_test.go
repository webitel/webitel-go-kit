package grpcserver

import (
	"context"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/webitel/webitel-go-kit/infra/transport/internal/tlstest"
)

func TestNew_Validation(t *testing.T) {
	ca := tlstest.NewCA(t)
	caFile, certFile, keyFile := ca.Write(t, t.TempDir(), "svc")
	auth := func(ctx context.Context) (context.Context, error) { return ctx, nil }

	tests := []struct {
		name    string
		cfg     Config
		opts    []Option
		wantErr string
	}{
		{
			name:    "empty Addr",
			cfg:     Config{},
			opts:    []Option{WithoutAuth()},
			wantErr: "Addr",
		},
		{
			name:    "Advertise without port",
			cfg:     Config{Addr: ":0", Advertise: "10.1.2.3"},
			opts:    []Option{WithoutAuth()},
			wantErr: "Advertise",
		},
		{
			name:    "Advertise without host",
			cfg:     Config{Addr: ":0", Advertise: ":9000"},
			opts:    []Option{WithoutAuth()},
			wantErr: "Advertise",
		},
		{
			name:    "negative MaxRecvMsgSize",
			cfg:     Config{Addr: ":0", MaxRecvMsgSize: -1},
			opts:    []Option{WithoutAuth()},
			wantErr: "grpcserver: Config.MaxRecvMsgSize must not be negative",
		},
		{
			name:    "negative MaxSendMsgSize",
			cfg:     Config{Addr: ":0", MaxSendMsgSize: -1},
			opts:    []Option{WithoutAuth()},
			wantErr: "grpcserver: Config.MaxSendMsgSize must not be negative",
		},
		{
			name:    "negative ShutdownTimeout",
			cfg:     Config{Addr: ":0", ShutdownTimeout: -time.Second},
			opts:    []Option{WithoutAuth()},
			wantErr: "grpcserver: Config.ShutdownTimeout must not be negative",
		},
		{
			name:    "unknown ClientAuth",
			cfg:     Config{Addr: ":0", TLS: TLS{ClientAuth: ClientCertRequire + 1}},
			opts:    []Option{WithoutAuth()},
			wantErr: "ClientAuth",
		},
		{
			name:    "TLS without Cert and Key",
			cfg:     Config{Addr: ":0", TLS: TLS{Enabled: true, CA: caFile}},
			opts:    []Option{WithoutAuth()},
			wantErr: "Cert",
		},
		{
			name:    "client certificates without CA",
			cfg:     Config{Addr: ":0", TLS: TLS{Enabled: true, Cert: certFile, Key: keyFile, ClientAuth: ClientCertRequire}},
			opts:    []Option{WithoutAuth()},
			wantErr: "CA",
		},
		{
			name:    "unreadable key pair",
			cfg:     Config{Addr: ":0", TLS: TLS{Enabled: true, Cert: filepath.Join(filepath.Dir(keyFile), "missing.pem"), Key: keyFile}},
			opts:    []Option{WithoutAuth()},
			wantErr: "load key pair",
		},
		{
			name:    "no auth option",
			cfg:     Config{Addr: ":0"},
			wantErr: "WithAuth or WithoutAuth",
		},
		{
			name:    "nil AuthFunc",
			cfg:     Config{Addr: ":0"},
			opts:    []Option{WithAuth(nil)},
			wantErr: "nil AuthFunc",
		},
		{
			name: "WithoutAuth overrides WithAuth",
			cfg:  Config{Addr: ":0"},
			opts: []Option{WithAuth(auth), WithoutAuth()},
		},
		{
			name: "WithAuth overrides WithoutAuth",
			cfg:  Config{Addr: ":0"},
			opts: []Option{WithoutAuth(), WithAuth(auth)},
		},
		{
			name: "server certificate without CA",
			cfg:  Config{Addr: ":0", TLS: TLS{Enabled: true, Cert: certFile, Key: keyFile, ClientAuth: ClientCertNone}},
			opts: []Option{WithoutAuth()},
		},
		{
			name: "mutual TLS",
			cfg:  Config{Addr: ":0", TLS: TLS{Enabled: true, CA: caFile, Cert: certFile, Key: keyFile, ClientAuth: ClientCertRequire}},
			opts: []Option{WithoutAuth()},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, err := New(tt.cfg, tt.opts...)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				require.Nil(t, s)

				return
			}

			require.NoError(t, err)
			require.NotNil(t, s)
			require.NoError(t, s.Stop(t.Context()))
		})
	}
}

func TestNew_Defaults(t *testing.T) {
	s, err := New(Config{Addr: ":0"}, WithoutAuth())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Stop(context.Background())) })

	require.Equal(t, 4<<20, s.cfg.MaxRecvMsgSize)
	require.Equal(t, 4<<20, s.cfg.MaxSendMsgSize)
	require.Equal(t, defaultShutdownTimeout, s.cfg.ShutdownTimeout)
}

func TestNew_NoNetwork(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	s, err := New(Config{Addr: ln.Addr().String()}, WithoutAuth())
	require.NoError(t, err)
	require.NoError(t, s.Stop(t.Context()))
}
