// Package listener hands Server.Start a ready listener in place of Config.Addr.
package listener

import (
	"context"
	"net"
)

type contextKey struct{}

func NewContext(ctx context.Context, ln net.Listener) context.Context {
	return context.WithValue(ctx, contextKey{}, ln)
}

func FromContext(ctx context.Context) (net.Listener, bool) {
	ln, ok := ctx.Value(contextKey{}).(net.Listener)

	return ln, ok
}
