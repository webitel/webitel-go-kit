package consul

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/consul/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/webitel/webitel-go-kit/infra/discovery"
)

func testElector(t *testing.T, opts ...discovery.Option[*LeaderElector]) *LeaderElector {
	t.Helper()

	le, err := NewLeaderElector(
		"127.0.0.1:8500",
		"webitel-kb",
		"webitel-kb@host-1",
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		opts...,
	)
	require.NoError(t, err)

	return le
}

func TestLeaderKey(t *testing.T) {
	assert.Equal(t, "service/webitel-kb/leader", LeaderKey("webitel-kb"))
}

func TestNewLeaderElectorDefaults(t *testing.T) {
	le := testElector(t)

	assert.Equal(t, "service/webitel-kb/leader", le.key)
	assert.Equal(t, "webitel-kb@host-1", le.nodeID)
	assert.Equal(t, "webitel-kb-leader-lock", le.sessionName)
	assert.Equal(t, DefaultSessionTTL, le.sessionTTL)
	assert.Equal(t, DefaultRetryInterval, le.retryInterval)
	assert.Equal(t, DefaultErrorCooldown, le.errCooldown)
	assert.Equal(t, DefaultMonitorInterval, le.monitorInterval)
	assert.Equal(t, DefaultCallTimeout, le.callTimeout)
	assert.Zero(t, le.lockDelay, "zero leaves the consul default")
}

func TestLeaderElectorOptions(t *testing.T) {
	le := testElector(t,
		WithSessionTTL(10*time.Second),
		WithLockDelay(time.Millisecond),
		WithRetryInterval(3*time.Second),
		WithErrorCooldown(2*time.Second),
		WithMonitorInterval(time.Second),
		WithCallTimeout(4*time.Second),
	)

	assert.Equal(t, 4*time.Second, le.callTimeout)
	assert.Equal(t, 10*time.Second, le.sessionTTL)
	assert.Equal(t, time.Millisecond, le.lockDelay)
	assert.Equal(t, 3*time.Second, le.retryInterval)
	assert.Equal(t, 2*time.Second, le.errCooldown)
	assert.Equal(t, time.Second, le.monitorInterval)
}

// A zero interval would panic the monitor ticker.
func TestLeaderElectorOptionsRejectNonPositive(t *testing.T) {
	le := testElector(t,
		WithSessionTTL(0),
		WithRetryInterval(-time.Second),
		WithErrorCooldown(0),
		WithMonitorInterval(0),
		WithCallTimeout(0),
	)

	assert.Equal(t, DefaultCallTimeout, le.callTimeout)
	assert.Equal(t, "service/webitel-kb/leader", le.key)
	assert.Equal(t, "webitel-kb-leader-lock", le.sessionName)
	assert.Equal(t, DefaultSessionTTL, le.sessionTTL)
	assert.Equal(t, DefaultRetryInterval, le.retryInterval)
	assert.Equal(t, DefaultErrorCooldown, le.errCooldown)
	assert.Equal(t, DefaultMonitorInterval, le.monitorInterval)
}

// The session shape decides how long a dead instance keeps leadership.
func TestSessionEntry(t *testing.T) {
	entry := testElector(t,
		WithSessionTTL(10*time.Second),
		WithLockDelay(time.Millisecond),
	).sessionEntry()

	assert.Equal(t, "webitel-kb-leader-lock", entry.Name)
	assert.Equal(t, "10s", entry.TTL)
	assert.Equal(t, time.Millisecond, entry.LockDelay)
	assert.Equal(t, api.SessionBehaviorRelease, entry.Behavior)
}

func TestSessionEntryDefaultTTL(t *testing.T) {
	entry := testElector(t).sessionEntry()

	assert.Equal(t, "15s", entry.TTL)
	assert.Zero(t, entry.LockDelay)
}

func TestRunReturnsOnCanceledContext(t *testing.T) {
	defer goleak.VerifyNone(t)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	le := testElector(t)
	le.heartbeat.Store(time.Now().Add(-time.Minute).UnixNano())

	started := false
	le.Run(ctx, func(context.Context) error { started = true; return nil }, func() {})

	assert.False(t, started, "no leader work without leadership")
	assert.NoError(t, le.HealthCheck(t.Context()), "a stopped election is not a stalled one")
}

// fakeConsulElector points an elector at h; once the test ends nothing it started may be left running.
func fakeConsulElector(t *testing.T, h http.HandlerFunc, opts ...discovery.Option[*LeaderElector]) *LeaderElector {
	t.Helper()

	running := goleak.IgnoreCurrent()
	t.Cleanup(func() { goleak.VerifyNone(t, running) })

	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)

	le, err := NewLeaderElector(ts.Listener.Addr().String(), "webitel-kb", "webitel-kb@host-1",
		slog.New(slog.NewTextHandler(io.Discard, nil)), opts...)
	require.NoError(t, err)

	return le
}

// runElector runs le until the test ends and waits for Run to return.
func runElector(t *testing.T, le *LeaderElector, onStart func(context.Context) error) {
	t.Helper()

	done := make(chan struct{})

	go func() {
		defer close(done)

		le.Run(t.Context(), onStart, func() {})
	}()

	t.Cleanup(func() {
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("Run did not return once the test ended")
		}
	})
}

// hang holds a request until the client gives up on it or the test ends.
func hang(t *testing.T, r *http.Request) {
	select {
	case <-r.Context().Done():
	case <-t.Context().Done():
	}
}

// consulTerm answers as a Consul where the key goes to the session and then names holder.
func consulTerm(t *testing.T, holder string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body := `true` // acquire and destroy
		switch {
		case r.URL.Path == "/v1/session/create":
			body = `{"ID":"s1"}`
		case strings.HasPrefix(r.URL.Path, "/v1/session/renew/"):
			body = `[{"ID":"s1"}]`
		case r.Method == http.MethodGet:
			body = `[{"Key":"service/webitel-kb/leader","Session":"` + holder + `"}]`
		}

		_, _ = io.WriteString(w, body)
	}
}

func TestHeartbeatDuringATerm(t *testing.T) {
	le := fakeConsulElector(t, consulTerm(t, "s1"), WithMonitorInterval(10*time.Millisecond))

	assert.Zero(t, le.heartbeat.Load(), "no heartbeat before Run")
	assert.NoError(t, le.HealthCheck(t.Context()), "healthy before Run")

	started := make(chan int64, 1)

	runElector(t, le, func(ctx context.Context) error {
		started <- le.heartbeat.Load()
		<-ctx.Done()

		return nil
	})

	var first int64
	select {
	case first = <-started:
	case <-time.After(time.Second):
		t.Fatal("the term did not start")
	}

	assert.NotZero(t, first, "a turn beats before the term starts")
	assert.Eventually(t, func() bool { return le.heartbeat.Load() > first }, time.Second, 5*time.Millisecond,
		"a leadership check beats during the term")
}

// A hung Consul call of a turn fails at the call timeout, and the loop goes on.
func TestHungConsulCallTimesOut(t *testing.T) {
	for call, hangs := range map[string]func(*http.Request) bool{
		"session create": func(r *http.Request) bool { return r.URL.Path == "/v1/session/create" },
		"key acquire": func(r *http.Request) bool {
			return r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/v1/kv/")
		},
	} {
		t.Run(call, func(t *testing.T) {
			term := consulTerm(t, "s1")
			le := fakeConsulElector(t, func(w http.ResponseWriter, r *http.Request) {
				if hangs(r) {
					hang(t, r)

					return
				}

				term(w, r)
			}, WithCallTimeout(20*time.Millisecond), WithErrorCooldown(time.Millisecond))

			runElector(t, le, func(context.Context) error { return nil })

			require.Eventually(t, func() bool { return le.heartbeat.Load() != 0 }, time.Second, time.Millisecond)
			first := le.heartbeat.Load()

			assert.Eventually(t, func() bool { return le.heartbeat.Load() > first }, time.Second, 5*time.Millisecond,
				"the next turn after the call timed out")
		})
	}
}

// Shutdown does not wait for a hung Consul call.
func TestRunReturnsWhileConsulHangs(t *testing.T) {
	requested := make(chan struct{}, 1)
	le := fakeConsulElector(t, func(_ http.ResponseWriter, r *http.Request) {
		select {
		case requested <- struct{}{}:
		default:
		}

		hang(t, r)
	})

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})

	go func() {
		defer close(done)

		le.Run(ctx, func(context.Context) error { return nil }, func() {})
	}()

	select {
	case <-requested:
	case <-time.After(time.Second):
		t.Fatal("no call to consul")
	}

	cancel()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run waited for the hung call")
	}
}

// Shutdown during a term still frees the key at once, not after the TTL.
func TestShutdownDestroysTheSession(t *testing.T) {
	var destroyed atomic.Bool

	term := consulTerm(t, "s1")
	le := fakeConsulElector(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1/session/destroy/") {
			destroyed.Store(true)
		}

		term(w, r)
	})

	ctx, cancel := context.WithCancel(t.Context())
	started, done := make(chan struct{}), make(chan struct{})

	go func() {
		defer close(done)

		le.Run(ctx, func(ctx context.Context) error {
			close(started)
			<-ctx.Done()

			return nil
		}, func() {})
	}()

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("the term did not start")
	}

	cancel()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run did not return")
	}

	assert.True(t, destroyed.Load(), "the session is destroyed on shutdown")
}

// A term ends and the next one starts while its renewal hangs.
func TestTermEndsWhileRenewalHangs(t *testing.T) {
	term := consulTerm(t, "another")
	le := fakeConsulElector(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1/session/renew/") {
			hang(t, r)

			return
		}

		term(w, r)
	}, WithSessionTTL(20*time.Millisecond), WithMonitorInterval(50*time.Millisecond), WithRetryInterval(time.Millisecond))

	var terms atomic.Int32

	runElector(t, le, func(ctx context.Context) error {
		terms.Add(1)
		<-ctx.Done()

		return nil
	})

	assert.Eventually(t, func() bool { return terms.Load() >= 2 }, time.Second, 5*time.Millisecond,
		"a second term after the first ended with its renewal hung")
}

// A leadership check that hangs ends the term at the call timeout, as a lost key does.
func TestTermEndsWhenTheLeadershipCheckHangs(t *testing.T) {
	term := consulTerm(t, "s1")
	le := fakeConsulElector(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			hang(t, r)

			return
		}

		term(w, r)
	}, WithCallTimeout(20*time.Millisecond), WithMonitorInterval(10*time.Millisecond), WithRetryInterval(time.Millisecond))

	var terms atomic.Int32

	runElector(t, le, func(ctx context.Context) error {
		terms.Add(1)
		<-ctx.Done()

		return nil
	})

	assert.Eventually(t, func() bool { return terms.Load() >= 2 }, time.Second, 5*time.Millisecond,
		"a second term after the check of the first timed out")
}

// A term's work that does not return once canceled holds the loop, and the check catches it.
func TestHealthCheckFailsWhileATermDoesNotReturn(t *testing.T) {
	le := fakeConsulElector(t, consulTerm(t, "another"), WithCallTimeout(10*time.Millisecond),
		WithRetryInterval(10*time.Millisecond), WithErrorCooldown(10*time.Millisecond), WithMonitorInterval(10*time.Millisecond))

	started := make(chan struct{})

	runElector(t, le, func(context.Context) error {
		close(started)
		<-t.Context().Done()

		return nil
	})

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("the term did not start")
	}

	assert.Eventually(t, func() bool { return le.HealthCheck(t.Context()) != nil }, time.Second, 10*time.Millisecond,
		"the check fails once the loop stays past its cadence")
}

func TestHealthCheck(t *testing.T) {
	le := testElector(t)

	le.heartbeat.Store(time.Now().Add(-40 * time.Second).UnixNano())
	assert.NoError(t, le.HealthCheck(t.Context()), "three slow calls and a retry pause are still a turn")

	le.heartbeat.Store(time.Now().Add(-time.Minute).UnixNano())
	assert.Error(t, le.HealthCheck(t.Context()), "a minute without a turn or a check")
}
