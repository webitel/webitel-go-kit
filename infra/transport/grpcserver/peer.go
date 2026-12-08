package grpcserver

import (
	"context"
	"crypto/x509"
	"net/netip"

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

// unaryRealIP stores the client address for [ClientIP]: X-Forwarded-For, or
// X-Real-IP without it, when the peer is in trusted, else the peer address.
// realip stops at an absent X-Forwarded-For and never reads the headers after
// it, so a call without X-Forwarded-For goes to an interceptor that reads only
// X-Real-IP.
func unaryRealIP(trusted []netip.Prefix) grpc.UnaryServerInterceptor {
	forwarded := realip.UnaryServerInterceptorOpts(realIPOptions(trusted, realip.XForwardedFor, realip.XRealIp)...)
	xRealIP := realip.UnaryServerInterceptorOpts(realIPOptions(trusted, realip.XRealIp)...)
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if hasForwardedFor(ctx) {
			return forwarded(ctx, req, info, handler)
		}
		return xRealIP(ctx, req, info, handler)
	}
}

// streamRealIP is [unaryRealIP] for streams.
func streamRealIP(trusted []netip.Prefix) grpc.StreamServerInterceptor {
	forwarded := realip.StreamServerInterceptorOpts(realIPOptions(trusted, realip.XForwardedFor, realip.XRealIp)...)
	xRealIP := realip.StreamServerInterceptorOpts(realIPOptions(trusted, realip.XRealIp)...)
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		if hasForwardedFor(ss.Context()) {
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

func hasForwardedFor(ctx context.Context) bool {
	return len(metadata.ValueFromIncomingContext(ctx, realip.XForwardedFor)) > 0
}
