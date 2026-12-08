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

// ClientIP is the caller's address: the forwarded one when the peer is a
// trusted proxy, otherwise the peer's own.
func ClientIP(ctx context.Context) (netip.Addr, bool) {
	return realip.FromContext(ctx)
}

// VerifiedPeer is the leaf certificate of a client whose certificate chain
// was verified during the handshake.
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

// Forwarding headers as keys of incoming metadata.
const (
	headerForwardedFor = "x-forwarded-for"
	headerRealIP       = "x-real-ip"
)

// unaryRealIP stores the client address for [ClientIP]: X-Forwarded-For, or
// X-Real-IP without it, when the peer is in trusted, else the peer address.
// realip stops at an absent X-Forwarded-For and never reads the headers after
// it, so a call without X-Forwarded-For goes to an interceptor that reads only
// X-Real-IP.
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

// streamRealIP is [unaryRealIP] for streams.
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

// realIPContext returns the context for realip, which reads only the first
// value of a header: repeated X-Forwarded-For lines joined in order, as one
// comma-separated line, and the last of repeated X-Real-IP lines. md is the
// metadata of the call to restore for the handler, or nil when ctx needs no
// change. forwardedFor reports whether the call has X-Forwarded-For.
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
