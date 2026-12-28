package aifx

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"
	"google.golang.org/grpc/codes"

	aipb "buf.build/gen/go/webitel/ai/protocolbuffers/go/v1"

	"github.com/webitel/webitel-go-kit/infra/discovery"
	"github.com/webitel/webitel-go-kit/infra/transport/grpcclient"
	"github.com/webitel/webitel-go-kit/infra/webitel/ai"
	"github.com/webitel/webitel-go-kit/pkg/errors"
)

type noDiscovery struct{ discovery.DiscoveryProvider }

func provideDiscovery() fx.Option {
	return fx.Provide(func() discovery.DiscoveryProvider { return noDiscovery{} })
}

func TestModuleClosesTheClientOnStop(t *testing.T) {
	var client *ai.Client

	app := fxtest.New(t, provideDiscovery(), Module(Config{}), fx.Populate(&client))
	app.RequireStart()
	app.RequireStop()

	_, err := client.GenerateText(context.Background(), &aipb.GenerateTextRequest{})
	assert.Equal(t, codes.Canceled, errors.Code(err), "%v", err)
}

func TestModuleReportsABadConfig(t *testing.T) {
	app := fx.New(fx.NopLogger, provideDiscovery(),
		Module(Config{Service: "hub", TLS: grpcclient.TLS{Enabled: true}}), fx.Invoke(func(*ai.Client) {}))
	require.ErrorContains(t, app.Err(), "ai: dial hub:")
}
