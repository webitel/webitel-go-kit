package resolver

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/log"
	"go.uber.org/goleak"
	"google.golang.org/grpc/resolver"

	"github.com/webitel/webitel-go-kit/infra/discovery"
	"github.com/webitel/webitel-go-kit/pkg/logging"
	"github.com/webitel/webitel-go-kit/pkg/logging/logtest"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

type fakeWatcher struct {
	updates chan []*discovery.ServiceInstance
	stopped chan struct{}
	once    sync.Once
}

func newFakeWatcher() *fakeWatcher {
	return &fakeWatcher{
		updates: make(chan []*discovery.ServiceInstance, 8),
		stopped: make(chan struct{}),
	}
}

func (w *fakeWatcher) Next() ([]*discovery.ServiceInstance, error) {
	select {
	case in := <-w.updates:
		return in, nil
	case <-w.stopped:
		return nil, context.Canceled
	}
}

func (w *fakeWatcher) Stop() error {
	w.once.Do(func() { close(w.stopped) })

	return nil
}

type fakeDiscovery struct {
	watcher *fakeWatcher
	err     error
	service string
}

func (d *fakeDiscovery) GetService(context.Context, string) ([]*discovery.ServiceInstance, error) {
	return nil, errors.New("not used")
}

func (d *fakeDiscovery) GetWatcher(_ context.Context, name string) (discovery.Watcher, error) {
	d.service = name
	if d.err != nil {
		return nil, d.err
	}

	return d.watcher, nil
}

type fakeConn struct {
	resolver.ClientConn

	states chan resolver.State
}

func newFakeConn() *fakeConn {
	return &fakeConn{states: make(chan resolver.State, 16)}
}

func (c *fakeConn) UpdateState(s resolver.State) error {
	c.states <- s

	return nil
}

func (c *fakeConn) ReportError(error) {}

func (c *fakeConn) next(t *testing.T) resolver.State {
	t.Helper()

	select {
	case s := <-c.states:
		return s
	case <-time.After(5 * time.Second):
		t.Fatal("no state update")

		return resolver.State{}
	}
}

func build(t *testing.T, d discovery.Discovery, tls bool, l *logging.Logger, sel discovery.Selector, target string) (resolver.Resolver, *fakeConn, error) {
	t.Helper()

	cc := newFakeConn()

	r, err := NewBuilder(d, tls, l, sel).Build(parseTarget(t, target), cc, resolver.BuildOptions{})
	if err == nil {
		t.Cleanup(r.Close)
	}

	return r, cc, err
}

func parseTarget(t *testing.T, s string) resolver.Target {
	t.Helper()

	u, err := url.Parse(s)
	require.NoError(t, err)

	return resolver.Target{URL: *u}
}

func addrs(s resolver.State) []string {
	out := []string{}

	for _, ep := range s.Endpoints {
		for _, a := range ep.Addresses {
			out = append(out, a.Addr)
		}
	}

	return out
}

func recorderLogger(rec *logtest.Recorder) *logging.Logger {
	return logging.New(logging.WithProvider(rec), logging.WithLevel(logging.LevelDebug))
}

func TestResolver_Update(t *testing.T) {
	tests := []struct {
		name      string
		tls       bool
		instances []*discovery.ServiceInstance
		want      []string
		wantError bool
	}{
		{
			name:      "plain grpc",
			instances: []*discovery.ServiceInstance{{Id: "a", Endpoints: []string{"grpc://10.0.0.1:8080"}}},
			want:      []string{"10.0.0.1:8080"},
		},
		{
			name:      "tls prefers grpcs",
			tls:       true,
			instances: []*discovery.ServiceInstance{{Id: "a", Endpoints: []string{"grpc://10.0.0.1:8080", "grpcs://10.0.0.1:8443"}}},
			want:      []string{"10.0.0.1:8443"},
		},
		{
			name:      "tls falls back to grpc",
			tls:       true,
			instances: []*discovery.ServiceInstance{{Id: "a", Endpoints: []string{"grpc://10.0.0.1:8080"}}},
			want:      []string{"10.0.0.1:8080"},
		},
		{
			name:      "no tls skips grpcs only instance",
			instances: []*discovery.ServiceInstance{{Id: "a", Endpoints: []string{"grpcs://10.0.0.1:8443"}}},
			want:      []string{},
			wantError: true,
		},
		{
			name:      "other schemes are ignored",
			instances: []*discovery.ServiceInstance{{Id: "a", Endpoints: []string{"http://10.0.0.1:8080"}}},
			want:      []string{},
		},
		{
			name: "duplicate addresses collapse",
			instances: []*discovery.ServiceInstance{
				{Id: "a", Endpoints: []string{"grpc://10.0.0.1:8080"}},
				{Id: "b", Endpoints: []string{"grpc://10.0.0.1:8080"}},
			},
			want: []string{"10.0.0.1:8080"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := logtest.NewRecorder()
			w := newFakeWatcher()
			d := &fakeDiscovery{watcher: w}
			_, cc, err := build(t, d, tt.tls, recorderLogger(rec), nil, "discovery:///svc")
			require.NoError(t, err)
			assert.Equal(t, "svc", d.service)

			w.updates <- tt.instances

			state := cc.next(t)
			assert.Equal(t, tt.want, addrs(state))
			assert.Nil(t, state.Attributes)

			if len(tt.want) > 0 {
				in, ok := Instance(state.Endpoints[0])
				require.True(t, ok)
				assert.Equal(t, tt.instances[0].Id, in.Id)
			}

			var errs int

			for _, r := range rec.Records() {
				if strings.HasPrefix(r.Severity().String(), "ERROR") {
					errs++
				}
			}

			if tt.wantError {
				assert.Equal(t, 1, errs)
			} else {
				assert.Zero(t, errs)
			}
		})
	}
}

func TestResolver_EmptyList(t *testing.T) {
	w := newFakeWatcher()
	_, cc, err := build(t, &fakeDiscovery{watcher: w}, false, logging.New(), nil, "discovery:///svc")
	require.NoError(t, err)

	w.updates <- []*discovery.ServiceInstance{{Id: "a", Endpoints: []string{"grpc://10.0.0.1:8080"}}}

	assert.Equal(t, []string{"10.0.0.1:8080"}, addrs(cc.next(t)))

	w.updates <- nil

	assert.Empty(t, cc.next(t).Endpoints)
}

func TestResolver_SelectorAttribute(t *testing.T) {
	w := newFakeWatcher()
	_, cc, err := build(t, &fakeDiscovery{watcher: w}, false, logging.New(), discovery.InstanceID("a"), "discovery:///svc")
	require.NoError(t, err)

	w.updates <- []*discovery.ServiceInstance{{Id: "a", Endpoints: []string{"grpc://10.0.0.1:8080"}}}

	state := cc.next(t)

	sel, ok := Selector(state.Attributes)
	require.True(t, ok)

	a, b := &discovery.ServiceInstance{Id: "a"}, &discovery.ServiceInstance{Id: "b"}
	assert.Equal(t, []*discovery.ServiceInstance{a}, sel([]*discovery.ServiceInstance{a, b}))

	_, ok = Selector(nil)
	assert.False(t, ok)
}

func TestResolver_Close(t *testing.T) {
	w := newFakeWatcher()
	r, _, err := build(t, &fakeDiscovery{watcher: w}, false, logging.New(), nil, "discovery:///svc")
	require.NoError(t, err)

	r.Close()

	select {
	case <-w.stopped:
	default:
		t.Fatal("watcher not stopped")
	}

	r.ResolveNow(resolver.ResolveNowOptions{})
}

func TestResolver_BuildError(t *testing.T) {
	boom := errors.New("boom")

	tests := []struct {
		name    string
		d       *fakeDiscovery
		target  string
		wantErr error
	}{
		{name: "get watcher fails", d: &fakeDiscovery{err: boom}, target: "discovery:///svc", wantErr: boom},
		{name: "empty service", d: &fakeDiscovery{watcher: newFakeWatcher()}, target: "discovery:///"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := build(t, tt.d, false, logging.New(), nil, tt.target)
			require.Error(t, err)

			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
			}
		})
	}
}

func TestResolver_UpdatedEvent(t *testing.T) {
	one := []*discovery.ServiceInstance{{Id: "a", Endpoints: []string{"grpc://10.0.0.1:8080"}}}
	two := []*discovery.ServiceInstance{
		{Id: "b", Endpoints: []string{"grpc://10.0.0.2:8080"}},
		{Id: "a", Endpoints: []string{"grpc://10.0.0.1:8080"}},
	}
	twoReordered := []*discovery.ServiceInstance{two[1], two[0]}

	tests := []struct {
		name    string
		updates [][]*discovery.ServiceInstance
		want    []event
	}{
		{
			name:    "first update",
			updates: [][]*discovery.ServiceInstance{one},
			want:    []event{{count: 1, warn: false}},
		},
		{
			name:    "first update empty",
			updates: [][]*discovery.ServiceInstance{nil},
			want:    []event{{count: 0, warn: true}},
		},
		{
			name:    "change",
			updates: [][]*discovery.ServiceInstance{one, two},
			want:    []event{{count: 1}, {count: 2}},
		},
		{
			name:    "change to empty",
			updates: [][]*discovery.ServiceInstance{one, nil},
			want:    []event{{count: 1}, {count: 0, warn: true}},
		},
		{
			name:    "unchanged set is not recorded",
			updates: [][]*discovery.ServiceInstance{two, twoReordered, two},
			want:    []event{{count: 2}},
		},
		{
			name:    "unchanged empty set is not recorded",
			updates: [][]*discovery.ServiceInstance{nil, nil},
			want:    []event{{count: 0, warn: true}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := logtest.NewRecorder()
			w := newFakeWatcher()
			_, cc, err := build(t, &fakeDiscovery{watcher: w}, false, recorderLogger(rec), nil, "discovery:///svc")
			require.NoError(t, err)

			for _, u := range tt.updates {
				w.updates <- u

				cc.next(t)
			}

			var got []event

			for _, r := range rec.Records() {
				if r.EventName() != "webitel.grpc.resolver.updated" {
					continue
				}

				var e event

				for _, kv := range r.Attributes() {
					switch kv.Key {
					case "service.peer.name":
						assert.Equal(t, "svc", kv.Value.AsString())
					case "webitel.grpc.resolver.endpoint.count":
						e.count = int(kv.Value.AsInt64())
					}
				}

				e.warn = r.Severity() == log.SeverityWarn
				if !e.warn {
					assert.Equal(t, log.SeverityInfo, r.Severity())
				}

				got = append(got, e)
			}

			assert.Equal(t, tt.want, got)
		})
	}
}

type event struct {
	count int
	warn  bool
}
