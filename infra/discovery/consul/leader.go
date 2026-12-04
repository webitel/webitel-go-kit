package consul

import (
	"context"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/hashicorp/consul/api"

	"github.com/webitel/webitel-go-kit/infra/discovery"
)

// LeadershipElector runs leader-only work on exactly one instance of a service.
// onStart must return once its context is canceled: the term is released only
// after it does, and onStop then reports the release.
type LeadershipElector interface {
	Run(ctx context.Context, onStart func(ctx context.Context) error, onStop func())
}

var _ LeadershipElector = (*LeaderElector)(nil)

// Defaults of the leader session. Consul invalidates a TTL session at up to
// twice its TTL and then holds the key for the lock delay, so those two bound
// how long a dead instance keeps leadership.
const (
	DefaultSessionTTL      = 15 * time.Second
	DefaultRetryInterval   = 10 * time.Second
	DefaultErrorCooldown   = 5 * time.Second
	DefaultMonitorInterval = 5 * time.Second
	DefaultCallTimeout     = 10 * time.Second
)

// LeaderElector elects one instance of a service through Consul.
type LeaderElector struct {
	client *api.Client
	log    *slog.Logger
	key    string
	nodeID string

	sessionName     string
	sessionTTL      time.Duration
	lockDelay       time.Duration
	retryInterval   time.Duration
	errCooldown     time.Duration
	monitorInterval time.Duration
	callTimeout     time.Duration

	// Unix nanoseconds of the last turn or leadership check.
	heartbeat atomic.Int64
}

// NewLeaderElector builds an elector that holds nodeID in the leader key of
// serviceName; discovery.GenerateInstanceID gives a suitable node id.
func NewLeaderElector(
	consulAddr, serviceName, nodeID string,
	log *slog.Logger,
	opts ...discovery.Option[*LeaderElector],
) (*LeaderElector, error) {
	cfg := api.DefaultConfig()
	cfg.Address = consulAddr

	client, err := api.NewClient(cfg)
	if err != nil {
		return nil, fmt.Errorf("consul client init failed: %w", err)
	}

	if log == nil {
		log = slog.Default()
	}

	le := &LeaderElector{
		client:          client,
		key:             LeaderKey(serviceName),
		nodeID:          nodeID,
		sessionName:     serviceName + "-leader-lock",
		sessionTTL:      DefaultSessionTTL,
		retryInterval:   DefaultRetryInterval,
		errCooldown:     DefaultErrorCooldown,
		monitorInterval: DefaultMonitorInterval,
		callTimeout:     DefaultCallTimeout,
	}

	for _, opt := range opts {
		opt(le)
	}

	le.log = log.With("component", "leader-elector", "key", le.key)

	return le, nil
}

// LeaderKey returns the KV key a service elects on.
func LeaderKey(serviceName string) string {
	return fmt.Sprintf("service/%s/leader", serviceName)
}

// Run blocks and keeps trying to acquire leadership until ctx is done.
func (le *LeaderElector) Run(ctx context.Context, onStart func(ctx context.Context) error, onStop func()) {
	defer le.heartbeat.Store(0)

	for {
		select {
		case <-ctx.Done():
			le.log.Info("stopping leader election: context canceled")

			return
		default:
			le.heartbeat.Store(time.Now().UnixNano())
			le.attemptLeadership(ctx, onStart, onStop)
		}
	}
}

// HealthCheck fails when the election loop has not moved for longer than its own
// cadence allows, as when a term's work does not return once canceled. It passes
// before Run and after Run returns.
func (le *LeaderElector) HealthCheck(context.Context) error {
	ns := le.heartbeat.Load()
	if ns == 0 {
		return nil
	}

	// The longest a working loop goes between heartbeats: three calls and every pause of a turn.
	stall := 3*le.callTimeout + le.retryInterval + le.errCooldown + le.monitorInterval
	if idle := time.Since(time.Unix(0, ns)); idle > stall {
		return fmt.Errorf("leader election stalled for %s", idle.Round(time.Second))
	}

	return nil
}

func (le *LeaderElector) attemptLeadership(
	ctx context.Context,
	onStart func(ctx context.Context) error,
	onStop func(),
) {
	sessionID, err := le.createSession(ctx)
	if err != nil {
		le.log.Error("failed to create session", "err", err)
		le.wait(ctx, le.errCooldown)

		return
	}

	defer le.destroySession(ctx, sessionID)

	acquired, err := le.acquireLock(ctx, sessionID)
	if err != nil {
		le.log.Error("error during lock acquisition", "err", err)
		le.wait(ctx, le.errCooldown)

		return
	}

	if !acquired {
		le.log.Debug("leader lock held by another instance")
		le.wait(ctx, le.retryInterval)

		return
	}

	le.log.Info("node promoted to leader", "node_id", le.nodeID, "session", sessionID)

	// leaderCtx bounds the leader-only work to this term.
	leaderCtx, cancelLeader := context.WithCancel(ctx)
	defer cancelLeader()

	stopRenew, renewResult := le.renewSession(ctx, sessionID, cancelLeader)

	workResult := make(chan error, 1)

	go func() {
		err := onStart(leaderCtx)
		if err != nil {
			le.log.Error("leader task execution failed", "err", err)
			cancelLeader()
		}

		workResult <- err
	}()

	le.monitorLeadership(leaderCtx, sessionID)

	// Stop the work before the session goes away, otherwise a demoted instance
	// keeps working while the next one already leads.
	cancelLeader()
	workErr := <-workResult

	stopRenew()
	renewErr := <-renewResult

	le.log.Warn("node demoted: releasing leadership")
	onStop()

	// Without this a failed term is retried as fast as Consul answers.
	if workErr != nil || renewErr != nil {
		le.wait(ctx, le.errCooldown)
	}
}

// renewSession keeps the session alive until stop is called; result then carries
// a failure, or nil for a stop.
func (le *LeaderElector) renewSession(
	ctx context.Context,
	sessionID string,
	cancelLeader context.CancelFunc,
) (context.CancelFunc, <-chan error) {
	ctx, stop := context.WithCancel(ctx)
	result := make(chan error, 1)

	go func() {
		// The canceled context ends a hung renewal too; the deferred destroy frees the key.
		err := le.client.Session().RenewPeriodic(le.sessionTTL.String(), sessionID, (&api.WriteOptions{}).WithContext(ctx), nil)
		if ctx.Err() != nil {
			err = nil
		}

		if err != nil {
			le.log.Error("consul session renewal failed, stepping down", "err", err)
			cancelLeader()
		}

		result <- err
	}()

	return stop, result
}

// sessionEntry describes the leader session; the lock delay is sent explicitly
// because Consul reads a missing one as its own default.
func (le *LeaderElector) sessionEntry() *api.SessionEntry {
	return &api.SessionEntry{
		Name:      le.sessionName,
		TTL:       le.sessionTTL.String(),
		LockDelay: le.lockDelay,
		Behavior:  api.SessionBehaviorRelease,
	}
}

func (le *LeaderElector) createSession(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, le.callTimeout)
	defer cancel()

	sessionID, _, err := le.client.Session().Create(le.sessionEntry(), (&api.WriteOptions{}).WithContext(ctx))

	return sessionID, err
}

func (le *LeaderElector) acquireLock(ctx context.Context, sessionID string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, le.callTimeout)
	defer cancel()

	kv := &api.KVPair{
		Key:     le.key,
		Value:   []byte(le.nodeID),
		Session: sessionID,
	}

	acquired, _, err := le.client.KV().Acquire(kv, (&api.WriteOptions{}).WithContext(ctx))

	return acquired, err
}

// monitorLeadership returns as soon as the key stops naming our session.
func (le *LeaderElector) monitorLeadership(ctx context.Context, sessionID string) {
	ticker := time.NewTicker(le.monitorInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !le.holdsKey(ctx, sessionID) {
				le.log.Debug("leadership check failed or session changed")

				return
			}

			le.heartbeat.Store(time.Now().UnixNano())
		}
	}
}

func (le *LeaderElector) holdsKey(ctx context.Context, sessionID string) bool {
	ctx, cancel := context.WithTimeout(ctx, le.callTimeout)
	defer cancel()

	pair, _, err := le.client.KV().Get(le.key, (&api.QueryOptions{}).WithContext(ctx))

	return err == nil && pair != nil && pair.Session == sessionID
}

// destroySession frees the key at once rather than after the TTL; it runs on
// shutdown too, so it outlives ctx but not the call timeout.
func (le *LeaderElector) destroySession(ctx context.Context, sessionID string) {
	if sessionID == "" {
		return
	}

	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), le.callTimeout)
	defer cancel()

	_, _ = le.client.Session().Destroy(sessionID, (&api.WriteOptions{}).WithContext(ctx))
}

func (le *LeaderElector) wait(ctx context.Context, d time.Duration) {
	select {
	case <-time.After(d):
	case <-ctx.Done():
	}
}
