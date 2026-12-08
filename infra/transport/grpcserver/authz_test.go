package grpcserver

import (
	"context"
	"crypto/tls"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	grpchealth "google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	testgrpc "google.golang.org/grpc/interop/grpc_testing"
	rpb "google.golang.org/grpc/reflection/grpc_reflection_v1"
	"google.golang.org/grpc/status"

	"github.com/webitel/webitel-go-kit/pkg/errors"

	"github.com/webitel/webitel-go-kit/infra/transport/internal/tlstest"
)

const (
	unaryCallMethod  = "/grpc.testing.TestService/UnaryCall"
	emptyCallMethod  = "/grpc.testing.TestService/EmptyCall"
	streamCallMethod = "/grpc.testing.TestService/StreamingOutputCall"
)

func TestAuthzPolicyJSON(t *testing.T) {
	tests := []struct {
		name   string
		policy AuthzPolicy
		want   string
	}{
		{
			name: "principals and methods",
			policy: AuthzPolicy{
				Name: "im-providers",
				Allow: []AuthzRule{{
					Name:       "gateway",
					Principals: []string{"im-gateway"},
					Methods:    []string{"/webitel.im.providers.v1.Providers/*"},
				}},
			},
			want: `{"name":"im-providers","allow_rules":[{"name":"gateway","source":{"principals":["im-gateway"]},"request":{"paths":["/webitel.im.providers.v1.Providers/*"]}}]}`,
		},
		{
			name: "call without certificate",
			policy: AuthzPolicy{
				Name:  "svc",
				Allow: []AuthzRule{{Name: "anon", Principals: []string{""}}},
			},
			want: `{"name":"svc","allow_rules":[{"name":"anon","source":{"principals":[""]}}]}`,
		},
		{
			name: "rule without principals and methods",
			policy: AuthzPolicy{
				Name:  "svc",
				Allow: []AuthzRule{{Name: "api"}},
			},
			want: `{"name":"svc","allow_rules":[{"name":"api"}]}`,
		},
		{
			name: "deny rules",
			policy: AuthzPolicy{
				Name:  "svc",
				Deny:  []AuthzRule{{Name: "block", Principals: []string{"im-gateway"}}},
				Allow: []AuthzRule{{Name: "api"}},
			},
			want: `{"name":"svc","allow_rules":[{"name":"api"}],"deny_rules":[{"name":"block","source":{"principals":["im-gateway"]}}]}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := authzJSON(tt.policy)
			require.NoError(t, err)
			assert.Equal(t, tt.want, string(got))
		})
	}
}

func TestAuthz(t *testing.T) {
	const deniedMsg = `{"id":"api.process.unauthorized","detail":"authz: unauthorized RPC request rejected","code":403,"status":"Forbidden"}`

	ca := tlstest.NewCA(t)
	caFile, certFile, keyFile := ca.Write(t, t.TempDir(), "svc")
	clientCreds := func(dnsName string) credentials.TransportCredentials {
		cfg := &tls.Config{RootCAs: ca.Pool(), ServerName: "svc"}
		if dnsName != "" {
			_, cert, key := ca.Write(t, t.TempDir(), dnsName)
			pair, err := tls.LoadX509KeyPair(cert, key)
			require.NoError(t, err)

			cfg.Certificates = []tls.Certificate{pair}
		}

		return credentials.NewTLS(cfg)
	}
	gateway, delivery, anonymous := clientCreds("im-gateway"), clientCreds("im-delivery"), clientCreds("")

	allow := []AuthzRule{
		{Name: "gateway", Principals: []string{"im-gateway"}, Methods: []string{unaryCallMethod, streamCallMethod}},
		{Name: "anon", Principals: []string{""}, Methods: []string{emptyCallMethod}},
	}
	deny := []AuthzRule{{Name: "block", Principals: []string{"im-gateway"}, Methods: []string{unaryCallMethod}}}

	unary := func(ctx context.Context, conn *grpc.ClientConn) error {
		return unaryCall(ctx, testgrpc.NewTestServiceClient(conn))
	}
	empty := func(ctx context.Context, conn *grpc.ClientConn) error {
		_, err := testgrpc.NewTestServiceClient(conn).EmptyCall(ctx, &testgrpc.Empty{})

		return err
	}
	stream := func(ctx context.Context, conn *grpc.ClientConn) error {
		return streamCall(ctx, testgrpc.NewTestServiceClient(conn))
	}
	unimplemented := func(ctx context.Context, conn *grpc.ClientConn) error {
		_, err := testgrpc.NewTestServiceClient(conn).UnimplementedCall(ctx, &testgrpc.Empty{})

		return err
	}
	healthCall := func(ctx context.Context, conn *grpc.ClientConn) error {
		_, err := healthpb.NewHealthClient(conn).Check(ctx, &healthpb.HealthCheckRequest{})

		return err
	}
	reflectionCall := func(ctx context.Context, conn *grpc.ClientConn) error {
		s, err := rpb.NewServerReflectionClient(conn).ServerReflectionInfo(ctx)
		if err != nil {
			return err
		}

		if err := s.Send(&rpb.ServerReflectionRequest{
			MessageRequest: &rpb.ServerReflectionRequest_ListServices{},
		}); err != nil {
			return err
		}

		_, err = s.Recv()

		return err
	}

	tests := []struct {
		name     string
		deny     []AuthzRule
		opts     []Option // after the defaults of the test
		creds    credentials.TransportCredentials
		call     func(context.Context, *grpc.ClientConn) error
		wantCode codes.Code
		wantMsg  string
	}{
		{
			name:     "allowed peer calls service method",
			creds:    gateway,
			call:     unary,
			wantCode: codes.OK,
		},
		{
			name:     "allowed peer calls service stream",
			creds:    gateway,
			call:     stream,
			wantCode: codes.OK,
		},
		{
			name:     "other peer calls service stream",
			creds:    delivery,
			call:     stream,
			wantCode: codes.PermissionDenied,
			wantMsg:  deniedMsg,
		},
		{
			name:     "other peer calls service method",
			creds:    delivery,
			call:     unary,
			wantCode: codes.PermissionDenied,
			wantMsg:  deniedMsg,
		},
		{
			name:     "no certificate, allowed method goes to auth",
			creds:    anonymous,
			call:     empty,
			wantCode: codes.Unauthenticated,
		},
		{
			name:     "peer calls method allowed only without certificate",
			creds:    delivery,
			call:     empty,
			wantCode: codes.PermissionDenied,
			wantMsg:  deniedMsg,
		},
		{
			name:     "no certificate calls service method",
			creds:    anonymous,
			call:     unary,
			wantCode: codes.PermissionDenied,
			wantMsg:  deniedMsg,
		},
		{
			name:     "method in no rule",
			creds:    gateway,
			call:     unimplemented,
			wantCode: codes.PermissionDenied,
			wantMsg:  deniedMsg,
		},
		{
			name:     "deny rule",
			deny:     deny,
			creds:    gateway,
			call:     unary,
			wantCode: codes.PermissionDenied,
			wantMsg:  deniedMsg,
		},
		{
			name:     "no certificate calls allowed public method",
			opts:     []Option{WithPublicMethods(emptyCallMethod)},
			creds:    anonymous,
			call:     empty,
			wantCode: codes.OK,
		},
		{
			name:     "peer calls public method the policy does not allow",
			opts:     []Option{WithPublicMethods(emptyCallMethod)},
			creds:    delivery,
			call:     empty,
			wantCode: codes.PermissionDenied,
			wantMsg:  deniedMsg,
		},
		{
			name:     "without auth, no certificate calls allowed method",
			opts:     []Option{WithoutAuth()},
			creds:    anonymous,
			call:     empty,
			wantCode: codes.OK,
		},
		{
			name:     "without auth, other peer calls service method",
			opts:     []Option{WithoutAuth()},
			creds:    delivery,
			call:     unary,
			wantCode: codes.PermissionDenied,
			wantMsg:  deniedMsg,
		},
		{
			name:     "health without certificate",
			creds:    anonymous,
			call:     healthCall,
			wantCode: codes.OK,
		},
		{
			name:     "reflection without certificate",
			creds:    anonymous,
			call:     reflectionCall,
			wantCode: codes.OK,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rejectAll := func(context.Context) (context.Context, error) {
				return nil, errors.Unauthenticated("token is missing")
			}
			cfg := Config{
				Addr:       "127.0.0.1:0",
				Reflection: true,
				TLS: TLS{
					Enabled: true, CA: caFile, Cert: certFile, Key: keyFile,
					ClientAuth: ClientCertVerifyIfGiven,
				},
			}
			s, err := New(cfg, append([]Option{
				WithAuth(rejectAll),
				WithServiceMethods(unaryCallMethod, streamCallMethod),
				WithAuthzPolicy(AuthzPolicy{Name: "svc", Allow: allow, Deny: tt.deny}),
			}, tt.opts...)...)
			require.NoError(t, err)
			testgrpc.RegisterTestServiceServer(s, &testService{
				streamingOutputCall: func(_ *testgrpc.StreamingOutputCallRequest, ss grpc.ServerStreamingServer[testgrpc.StreamingOutputCallResponse]) error {
					return ss.Send(&testgrpc.StreamingOutputCallResponse{})
				},
			})
			healthpb.RegisterHealthServer(s, grpchealth.NewServer())
			require.NoError(t, s.Start(t.Context()))
			t.Cleanup(func() { _ = s.Stop(context.Background()) })

			err = tt.call(t.Context(), dial(t, s, tt.creds))
			st := status.Convert(err)
			require.Equal(t, tt.wantCode, st.Code(), "error: %v", err)

			if tt.wantMsg != "" {
				require.JSONEq(t, tt.wantMsg, st.Message())
			}
		})
	}
}

func TestNew_Authz(t *testing.T) {
	ca := tlstest.NewCA(t)
	caFile, certFile, keyFile := ca.Write(t, t.TempDir(), "svc")
	tlsCfg := func(a ClientAuth) Config {
		return Config{Addr: ":0", TLS: TLS{Enabled: true, CA: caFile, Cert: certFile, Key: keyFile, ClientAuth: a}}
	}
	gateway := AuthzRule{Name: "gateway", Principals: []string{"im-gateway"}, Methods: []string{"/pkg.S/*"}}
	api := AuthzRule{Name: "api", Methods: []string{"/pkg.S/M"}}

	tests := []struct {
		name    string
		cfg     Config
		opts    []Option
		wantErr string
	}{
		{
			name: "policy without principals and TLS",
			cfg:  Config{Addr: ":0"},
			opts: []Option{WithAuthzPolicy(AuthzPolicy{Name: "svc", Allow: []AuthzRule{api}})},
		},
		{
			name: "service methods and policy",
			cfg:  tlsCfg(ClientCertRequire),
			opts: []Option{
				WithServiceMethods("/pkg.S/M"),
				WithAuthzPolicy(AuthzPolicy{Name: "svc", Allow: []AuthzRule{gateway}}),
			},
		},
		{
			name: "principals with client certificate if given",
			cfg:  tlsCfg(ClientCertVerifyIfGiven),
			opts: []Option{WithAuthzPolicy(AuthzPolicy{Name: "svc", Allow: []AuthzRule{gateway}})},
		},
		{
			name: "service method rule with principal prefix",
			cfg:  tlsCfg(ClientCertRequire),
			opts: []Option{
				WithServiceMethods("/pkg.S/M"),
				WithAuthzPolicy(AuthzPolicy{Name: "svc", Allow: []AuthzRule{
					{Name: "im", Principals: []string{"im-*"}, Methods: []string{"/pkg.S/*"}},
				}}),
			},
		},
		{
			name: "rule without principals that does not cover service method",
			cfg:  tlsCfg(ClientCertVerifyIfGiven),
			opts: []Option{
				WithServiceMethods("/pkg.S/M"),
				WithAuthzPolicy(AuthzPolicy{Name: "svc", Allow: []AuthzRule{
					gateway,
					{Name: "api", Principals: []string{""}, Methods: []string{"/pkg.S/N", "/pkg.Other/*"}},
				}}),
			},
		},
		{
			name: "spec example of service methods",
			cfg:  tlsCfg(ClientCertVerifyIfGiven),
			opts: []Option{
				WithServiceMethods("/webitel.kb.service.Indexing/ResolveSpaceEmbedding"),
				WithAuthzPolicy(AuthzPolicy{
					Name: "webitel-kb",
					Allow: []AuthzRule{
						{Name: "indexing", Principals: []string{"webitel-kb-indexer"}, Methods: []string{"/webitel.kb.service.Indexing/*"}},
						{Name: "api", Methods: []string{"/webitel.kb.Articles/*", "/webitel.kb.Spaces/*"}},
					},
				}),
			},
		},
		{
			name: "service methods without TLS",
			cfg:  Config{Addr: ":0"},
			opts: []Option{
				WithServiceMethods("/pkg.S/M"),
				WithAuthzPolicy(AuthzPolicy{Name: "svc", Allow: []AuthzRule{api}}),
			},
			wantErr: "grpcserver: WithServiceMethods requires TLS with client certificates",
		},
		{
			name: "service methods without client certificates",
			cfg:  tlsCfg(ClientCertNone),
			opts: []Option{
				WithServiceMethods("/pkg.S/M"),
				WithAuthzPolicy(AuthzPolicy{Name: "svc", Allow: []AuthzRule{api}}),
			},
			wantErr: "grpcserver: WithServiceMethods requires TLS with client certificates",
		},
		{
			name: "service method rule matches call without certificate",
			cfg:  tlsCfg(ClientCertVerifyIfGiven),
			opts: []Option{
				WithServiceMethods("/pkg.S/M"),
				WithAuthzPolicy(AuthzPolicy{Name: "svc", Allow: []AuthzRule{
					{Name: "anon", Principals: []string{"im-gateway", ""}, Methods: []string{"/pkg.S/M"}},
				}}),
			},
			wantErr: `grpcserver: WithAuthzPolicy: rule "anon" allows calls without a client certificate to service method "/pkg.S/M"`,
		},
		{
			name: "service method rule matches call without certificate under client certificate required",
			cfg:  tlsCfg(ClientCertRequire),
			opts: []Option{
				WithServiceMethods("/pkg.S/M"),
				WithAuthzPolicy(AuthzPolicy{Name: "svc", Allow: []AuthzRule{
					{Name: "anon", Principals: []string{""}, Methods: []string{"/pkg.S/M"}},
				}}),
			},
			wantErr: `grpcserver: WithAuthzPolicy: rule "anon" allows calls without a client certificate to service method "/pkg.S/M"`,
		},
		{
			name: "service method rule without principals or methods under client certificate if given",
			cfg:  tlsCfg(ClientCertVerifyIfGiven),
			opts: []Option{
				WithServiceMethods("/pkg.S/M"),
				WithAuthzPolicy(AuthzPolicy{Name: "svc", Allow: []AuthzRule{gateway, {Name: "any"}}}),
			},
			wantErr: `grpcserver: WithAuthzPolicy: rule "any" must list the principals that may call service method "/pkg.S/M"`,
		},
		{
			name: "service method rule without principals under client certificate if given",
			cfg:  tlsCfg(ClientCertVerifyIfGiven),
			opts: []Option{
				WithServiceMethods("/pkg.S/M"),
				WithAuthzPolicy(AuthzPolicy{Name: "svc", Allow: []AuthzRule{{Name: "api", Methods: []string{"/pkg.S/*"}}}}),
			},
			wantErr: `grpcserver: WithAuthzPolicy: rule "api" must list the principals that may call service method "/pkg.S/M"`,
		},
		{
			name: "service method rule without principals under client certificate required",
			cfg:  tlsCfg(ClientCertRequire),
			opts: []Option{
				WithServiceMethods("/pkg.S/M"),
				WithAuthzPolicy(AuthzPolicy{Name: "svc", Allow: []AuthzRule{{Name: "api", Methods: []string{"/pkg.S/*"}}}}),
			},
			wantErr: `grpcserver: WithAuthzPolicy: rule "api" must list the principals that may call service method "/pkg.S/M"`,
		},
		{
			name: "service method rule with any principal",
			cfg:  tlsCfg(ClientCertRequire),
			opts: []Option{
				WithServiceMethods("/pkg.S/M"),
				WithAuthzPolicy(AuthzPolicy{Name: "svc", Allow: []AuthzRule{
					{Name: "all", Principals: []string{"im-gateway", "*"}, Methods: []string{"/pkg.S/M"}},
				}}),
			},
			wantErr: `grpcserver: WithAuthzPolicy: rule "all" allows any client certificate to call service method "/pkg.S/M"`,
		},
		{
			name: "method both public and service",
			cfg:  tlsCfg(ClientCertRequire),
			opts: []Option{
				WithPublicMethods("/pkg.S/M"),
				WithServiceMethods("/pkg.S/M"),
				WithAuthzPolicy(AuthzPolicy{Name: "svc", Allow: []AuthzRule{gateway}}),
			},
			wantErr: `grpcserver: method "/pkg.S/M" is passed to both WithPublicMethods and WithServiceMethods`,
		},
		{
			name:    "service methods without policy",
			cfg:     Config{Addr: ":0"},
			opts:    []Option{WithServiceMethods("/pkg.S/M")},
			wantErr: "grpcserver: WithServiceMethods requires WithAuthzPolicy",
		},
		{
			name: "service method wildcard",
			cfg:  Config{Addr: ":0"},
			opts: []Option{
				WithServiceMethods("/pkg.S/*"),
				WithAuthzPolicy(AuthzPolicy{Name: "svc", Allow: []AuthzRule{api}}),
			},
			wantErr: `grpcserver: WithServiceMethods: method "/pkg.S/*" is not "/pkg.Service/Method"`,
		},
		{
			name:    "principals without TLS",
			cfg:     Config{Addr: ":0"},
			opts:    []Option{WithAuthzPolicy(AuthzPolicy{Name: "svc", Allow: []AuthzRule{gateway}})},
			wantErr: `grpcserver: WithAuthzPolicy: rule "gateway" has Principals, which need TLS with client certificates`,
		},
		{
			name:    "principals without client certificates",
			cfg:     tlsCfg(ClientCertNone),
			opts:    []Option{WithAuthzPolicy(AuthzPolicy{Name: "svc", Allow: []AuthzRule{gateway}})},
			wantErr: `grpcserver: WithAuthzPolicy: rule "gateway" has Principals, which need TLS with client certificates`,
		},
		{
			name: "deny principals without TLS",
			cfg:  Config{Addr: ":0"},
			opts: []Option{WithAuthzPolicy(AuthzPolicy{
				Name:  "svc",
				Allow: []AuthzRule{api},
				Deny:  []AuthzRule{{Name: "block", Principals: []string{""}}},
			})},
			wantErr: `grpcserver: WithAuthzPolicy: rule "block" has Principals, which need TLS with client certificates`,
		},
		{
			name:    "empty allow",
			cfg:     Config{Addr: ":0"},
			opts:    []Option{WithAuthzPolicy(AuthzPolicy{Name: "svc"})},
			wantErr: `grpcserver: WithAuthzPolicy: "allow_rules" is not present`,
		},
		{
			name:    "rule without name",
			cfg:     Config{Addr: ":0"},
			opts:    []Option{WithAuthzPolicy(AuthzPolicy{Name: "svc", Allow: []AuthzRule{{Methods: []string{"/pkg.S/M"}}}})},
			wantErr: `grpcserver: WithAuthzPolicy: "allow_rules" 0: "name" is not present`,
		},
		{
			name:    "policy without name",
			cfg:     Config{Addr: ":0"},
			opts:    []Option{WithAuthzPolicy(AuthzPolicy{Allow: []AuthzRule{api}})},
			wantErr: `grpcserver: WithAuthzPolicy: "name" is not present`,
		},
		{
			name: "duplicate rule name",
			cfg:  Config{Addr: ":0"},
			opts: []Option{WithAuthzPolicy(AuthzPolicy{
				Name:  "svc",
				Allow: []AuthzRule{api},
				Deny:  []AuthzRule{{Name: "block", Methods: []string{"/pkg.S/A"}}, {Name: "block", Methods: []string{"/pkg.S/B"}}},
			})},
			wantErr: `grpcserver: WithAuthzPolicy: rule name "block" is used twice`,
		},
		{
			name: "rule method without leading slash",
			cfg:  Config{Addr: ":0"},
			opts: []Option{WithAuthzPolicy(AuthzPolicy{
				Name:  "svc",
				Allow: []AuthzRule{{Name: "api", Methods: []string{"pkg.S/M"}}},
			})},
			wantErr: `grpcserver: WithAuthzPolicy: rule "api": method "pkg.S/M" is not "/pkg.Service/Method" or "/pkg.Service/*"`,
		},
		{
			name: "rule method with service prefix",
			cfg:  Config{Addr: ":0"},
			opts: []Option{WithAuthzPolicy(AuthzPolicy{
				Name:  "svc",
				Allow: []AuthzRule{{Name: "api", Methods: []string{"/pkg.*"}}},
			})},
			wantErr: `grpcserver: WithAuthzPolicy: rule "api": method "/pkg.*" is not "/pkg.Service/Method" or "/pkg.Service/*"`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, err := New(tt.cfg, append([]Option{WithoutAuth()}, tt.opts...)...)
			if tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)

				return
			}

			require.NoError(t, err)
			require.NoError(t, s.Stop(t.Context()))
		})
	}
}
