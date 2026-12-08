// Package listener passes a ready listener to Server.Start through its
// context, in place of listening on Config.Addr.
package listener

import (
	"context"
	"net"
)

type contextKey struct{}

// NewContext returns a copy of ctx that carries ln.
func NewContext(ctx context.Context, ln net.Listener) context.Context {
	return context.WithValue(ctx, contextKey{}, ln)
}

// FromContext returns the listener carried by ctx, if any.
func FromContext(ctx context.Context) (net.Listener, bool) {
	ln, ok := ctx.Value(contextKey{}).(net.Listener)

	return ln, ok
}
