package rabbitmqfx

import (
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"

	"github.com/webitel/webitel-go-kit/infra/health"
	healthfx "github.com/webitel/webitel-go-kit/infra/health/fx"
	"github.com/webitel/webitel-go-kit/infra/pubsub/rabbitmq"
)

func TestConfigOptions(t *testing.T) {
	cfg := Config{
		URL:            "amqp://guest:guest@localhost/",
		ConnectTimeout: 5 * time.Second,
		WriteTimeout:   2 * time.Second,
		LazyConnect:    true,
	}

	opts := cfg.options(nil)
	built, err := rabbitmq.NewConfig(cfg.URL, opts...)
	if err != nil {
		t.Fatalf("NewConfig: %v", err)
	}

	if built.ConnectTimeout != 5*time.Second {
		t.Errorf("ConnectTimeout = %v, want 5s", built.ConnectTimeout)
	}
	if built.WriteTimeout != 2*time.Second {
		t.Errorf("WriteTimeout = %v, want 2s", built.WriteTimeout)
	}
	if !built.LazyConnect {
		t.Error("LazyConnect = false, want true")
	}
}

func TestConfigOptionsLeavesZeroTimeouts(t *testing.T) {
	opts := Config{URL: "amqp://guest:guest@localhost/"}.options(nil)
	built, err := rabbitmq.NewConfig("amqp://guest:guest@localhost/", opts...)
	if err != nil {
		t.Fatalf("NewConfig: %v", err)
	}

	if built.ConnectTimeout != 10*time.Second {
		t.Fatalf("ConnectTimeout = %v, want rabbitmq default 10s", built.ConnectTimeout)
	}
	if built.WriteTimeout != 0 {
		t.Fatalf("WriteTimeout = %v, want 0", built.WriteTimeout)
	}
	if built.LazyConnect {
		t.Fatal("LazyConnect = true, want false by default")
	}
}

func TestModule_RequiresURL(t *testing.T) {
	app := fx.New(
		fx.NopLogger,
		Module(Config{}),
	)

	if err := app.Err(); err == nil || !strings.Contains(err.Error(), "URL is required") {
		t.Fatalf("app.Err() = %v, want URL required from NewConfig", err)
	}
}

func TestModule_ProvidesWithLazyConnect(t *testing.T) {
	var (
		conn *rabbitmq.Connection
		pub  rabbitmq.Publisher
	)

	app := fxtest.New(t,
		Module(Config{
			URL:         "amqp://guest:guest@127.0.0.1:1/",
			LazyConnect: true,
		}),
		fx.Populate(&conn, &pub),
	)
	defer app.RequireStop()

	app.RequireStart()

	if conn == nil {
		t.Fatal("Connection was not provided")
	}
	if pub == nil {
		t.Fatal("Publisher was not provided")
	}
}

func TestModule_RegisterHealthOptional(t *testing.T) {
	var registry *health.Registry

	app := fx.New(
		fx.NopLogger,
		fx.Supply(slog.New(slog.NewTextHandler(io.Discard, nil))),
		healthfx.Module(healthfx.Config{}),
		Module(Config{
			URL:            "amqp://guest:guest@127.0.0.1:1/",
			LazyConnect:    true,
			RegisterHealth: true,
		}),
		fx.Populate(&registry),
	)

	if err := app.Err(); err != nil {
		t.Fatalf("app.Err() = %v, want nil", err)
	}
	if registry == nil {
		t.Fatal("health registry was not provided")
	}

	found := false
	for _, c := range registry.Snapshot().Checks {
		if c.System == health.SystemRabbitMQ {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("checks = %+v, want rabbitmq informational check", registry.Snapshot().Checks)
	}
}

func TestModule_RegisterHealthSkippedWithoutFlag(t *testing.T) {
	var registry *health.Registry

	app := fx.New(
		fx.NopLogger,
		fx.Supply(slog.New(slog.NewTextHandler(io.Discard, nil))),
		healthfx.Module(healthfx.Config{}),
		Module(Config{
			URL:         "amqp://guest:guest@127.0.0.1:1/",
			LazyConnect: true,
		}),
		fx.Populate(&registry),
	)

	if err := app.Err(); err != nil {
		t.Fatalf("app.Err() = %v, want nil", err)
	}

	for _, c := range registry.Snapshot().Checks {
		if c.System == health.SystemRabbitMQ {
			t.Fatal("rabbitmq check registered without RegisterHealth")
		}
	}
}
