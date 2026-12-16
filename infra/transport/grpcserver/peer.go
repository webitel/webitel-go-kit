package grpcserver

import (
	"context"
	"crypto/x509"
	"net/netip"
	"strings"

	middleware "github.com/grpc-ecosystem/go-grpc-middleware/v2"
	"github.com/grpc-ecosystem/go-grpc-middleware/v2/interceptors/realip"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
)

// ClientIP is the forwarded address when the peer is in TrustedProxies, else
// the peer address.
func ClientIP(ctx context.Context) (netip.Addr, bool) {
	return realip.FromContext(ctx)
}

func VerifiedPeer(ctx context.Context) (*x509.Certificate, bool) {
	p, ok := peer.FromContext(ctx)
	if !ok {
		return nil, false
	}

	info, ok := p.AuthInfo.(credentials.TLSInfo)
	if !ok || len(info.State.VerifiedChains) == 0 || len(info.State.VerifiedChains[0]) == 0 {
		return nil, false
	}

	return info.State.VerifiedChains[0][0], true
}

const (
	headerForwardedFor = "x-forwarded-for"
	headerRealIP       = "x-real-ip"
)

// realip stops at an absent X-Forwarded-For, so a call without it goes to an
// interceptor that reads only X-Real-IP.
func unaryRealIP(trusted []netip.Prefix) grpc.UnaryServerInterceptor {
	forwarded := realip.UnaryServerInterceptorOpts(realIPOptions(trusted, realip.XForwardedFor, realip.XRealIp)...)
	xRealIP := realip.UnaryServerInterceptorOpts(realIPOptions(trusted, realip.XRealIp)...)

	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		ipCtx, md, forwardedFor := realIPContext(ctx)
		if md != nil {
			next := handler
			handler = func(ctx context.Context, req any) (any, error) {
				return next(metadata.NewIncomingContext(ctx, md), req)
			}
		}

		if forwardedFor {
			return forwarded(ipCtx, req, info, handler)
		}

		return xRealIP(ipCtx, req, info, handler)
	}
}

func streamRealIP(trusted []netip.Prefix) grpc.StreamServerInterceptor {
	forwarded := realip.StreamServerInterceptorOpts(realIPOptions(trusted, realip.XForwardedFor, realip.XRealIp)...)
	xRealIP := realip.StreamServerInterceptorOpts(realIPOptions(trusted, realip.XRealIp)...)

	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		ipCtx, md, forwardedFor := realIPContext(ss.Context())
		if md != nil {
			ss = &middleware.WrappedServerStream{ServerStream: ss, WrappedContext: ipCtx}
			next := handler
			handler = func(srv any, ss grpc.ServerStream) error {
				return next(srv, &middleware.WrappedServerStream{
					ServerStream:   ss,
					WrappedContext: metadata.NewIncomingContext(ss.Context(), md),
				})
			}
		}

		if forwardedFor {
			return forwarded(srv, ss, info, handler)
		}

		return xRealIP(srv, ss, info, handler)
	}
}

func realIPOptions(trusted []netip.Prefix, headers ...string) []realip.Option {
	return []realip.Option{
		realip.WithTrustedPeers(trusted),
		realip.WithTrustedProxies(trusted),
		realip.WithHeaders(headers),
	}
}

// realIPContext folds repeated forwarding headers into one value, since realip
// reads only the first.
func realIPContext(ctx context.Context) (ipCtx context.Context, md metadata.MD, forwardedFor bool) {
	xff := metadata.ValueFromIncomingContext(ctx, headerForwardedFor)

	xri := metadata.ValueFromIncomingContext(ctx, headerRealIP)
	if len(xff) < 2 && len(xri) < 2 {
		return ctx, nil, len(xff) > 0
	}

	md, _ = metadata.FromIncomingContext(ctx)

	ipMD := md.Copy()
	if len(xff) > 1 {
		ipMD.Set(headerForwardedFor, strings.Join(xff, ","))
	}

	if len(xri) > 1 {
		ipMD.Set(headerRealIP, xri[len(xri)-1])
	}

	return metadata.NewIncomingContext(ctx, ipMD), md, len(xff) > 0
}
