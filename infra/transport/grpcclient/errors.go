package grpcclient

import (
	"context"
	"io"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/webitel/webitel-go-kit/pkg/errors"
)

// convertError keeps err as the cause, so errors.Is still finds egress.ErrDenied.
func convertError(err error) error {
	if err == nil || err == io.EOF {
		return err
	}

	if _, ok := errors.Lookup(err, errors.ErrKeyCode); ok {
		return err
	}

	var s interface{ GRPCStatus() *status.Status }
	if !errors.As(err, &s) {
		return err
	}

	conv := errors.FromStatus(s.GRPCStatus())
	if conv == nil {
		return err
	}

	return errors.Wrap(conv, errors.WithCause(err))
}

func unaryErrors(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
	return convertError(invoker(ctx, method, req, reply, cc, opts...))
}

func streamErrors(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, streamer grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
	cs, err := streamer(ctx, desc, cc, method, opts...)
	if err != nil {
		return nil, convertError(err)
	}

	return errorsStream{cs}, nil
}

type errorsStream struct {
	grpc.ClientStream
}

func (s errorsStream) Header() (md metadata.MD, err error) {
	md, err = s.ClientStream.Header()

	return md, convertError(err)
}

func (s errorsStream) SendMsg(m any) error { return convertError(s.ClientStream.SendMsg(m)) }

func (s errorsStream) RecvMsg(m any) error { return convertError(s.ClientStream.RecvMsg(m)) }

func (s errorsStream) CloseSend() error { return convertError(s.ClientStream.CloseSend()) }
