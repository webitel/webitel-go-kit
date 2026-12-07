// Package grpclogging routes the internal logs of grpc-go to pkg/logging at
// Warn and above. Import it for its side effect before any other gRPC call; a
// later [grpcadapter.Use] in main overrides it.
package grpclogging

import (
	"strings"

	"google.golang.org/grpc/grpclog"

	"github.com/webitel/webitel-go-kit/pkg/logging"
	grpcadapter "github.com/webitel/webitel-go-kit/pkg/logging/adapters/grpc"
)

// redactedKeyPair replaces the pemfile warning that quotes the certificate
// and private key files.
const redactedKeyPair = "certificate and key do not match or are invalid; keeping the last good pair"

func init() {
	install()
}

func install() {
	grpclog.SetLoggerV2(newLogger(logging.New(logging.WithLevel(logging.LevelWarn))))
}

func newLogger(l *logging.Logger) grpclog.DepthLoggerV2 {
	return redactor{grpcadapter.New(l)}
}

// redactor drops the PEM contents that pemfile writes when the certificate
// and key cannot be paired.
type redactor struct {
	grpclog.DepthLoggerV2
}

func (r redactor) InfoDepth(depth int, args ...any) {
	r.DepthLoggerV2.InfoDepth(depth+1, redact(args)...)
}

func (r redactor) WarningDepth(depth int, args ...any) {
	r.DepthLoggerV2.WarningDepth(depth+1, redact(args)...)
}

func (r redactor) ErrorDepth(depth int, args ...any) {
	r.DepthLoggerV2.ErrorDepth(depth+1, redact(args)...)
}

// redact replaces the message of a pemfile component log that quotes
// tls.X509KeyPair arguments. Component loggers of grpclog pass the
// "[component]" prefix as the first argument and the formatted message as the
// second.
func redact(args []any) []any {
	if len(args) < 2 || args[0] != "[pemfile]" {
		return args
	}
	if msg, ok := args[1].(string); !ok || !strings.HasPrefix(msg, "tls.X509KeyPair(") {
		return args
	}
	return []any{args[0], redactedKeyPair}
}
