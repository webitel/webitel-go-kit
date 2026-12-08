package grpcclient

import (
	"context"
	"io"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/webitel/webitel-go-kit/pkg/errors"
)

// convertError turns the gRPC status error of a failed call into a
// pkg/errors value with the code, the ID and the detail the server sent.
// The result keeps err as its cause, so errors.Is still finds what a status
// made on the client side wraps, such as an egress refusal. Errors that
// already have a code, io.EOF and errors that are not a status are returned
// as is.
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

// errorsStream converts the errors of the stream calls.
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
