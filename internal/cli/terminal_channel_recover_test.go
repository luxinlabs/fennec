package cli

import (
	"context"
	"errors"
	"fennec/internal/connectivity"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// FEN-1132: the backoff tops out at 30 s, so a network that recovers without
// a route change reconnects within half a minute.
func TestTerminalChannelBackoffCapIsThirtySeconds(t *testing.T) {
	oldJitter := channelReconnectJitter
	channelReconnectJitter = func(d time.Duration) time.Duration { return d }
	t.Cleanup(func() { channelReconnectJitter = oldJitter })
	if got := channelBackoffDelay(20); got != 30*time.Second {
		t.Fatalf("delay(20) = %v, want 30s", got)
	}
}

// FEN-1132: Send or Retry skips the backoff for one attempt, at most once per
// channelRecoverInterval; a failure backs off again as before.
func TestTerminalChannelRecoverSkipsBackoffOncePerInterval(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	oldBase, oldMax, oldJitter, oldInterval := channelReconnectBackoffBase, channelReconnectBackoffMax, channelReconnectJitter, channelRecoverInterval
	channelReconnectBackoffBase = time.Minute
	channelReconnectBackoffMax = time.Minute
	channelReconnectJitter = func(d time.Duration) time.Duration { return d }
	channelRecoverInterval = 300 * time.Millisecond
	t.Cleanup(func() {
		channelReconnectBackoffBase, channelReconnectBackoffMax, channelReconnectJitter, channelRecoverInterval = oldBase, oldMax, oldJitter, oldInterval
	})

	var attempts atomic.Int32
	guestErr := errors.New("dial tcp: i/o timeout")
	channel := &terminalChannel{
		ctx:  ctx,
		wake: make(chan struct{}, 1),
		connect: func(context.Context) (*ssh.Client, error) {
			attempts.Add(1)
			return nil, guestErr
		},
	}
	if channel.recover() {
		t.Fatal("recover outside a backoff should do nothing")
	}
	if _, err := channel.get(ctx); !errors.Is(err, guestErr) {
		t.Fatalf("first get: %v", err)
	}
	if _, err := channel.get(ctx); !errors.Is(err, guestErr) || attempts.Load() != 1 {
		t.Fatalf("backoff not in force: err=%v attempts=%d", err, attempts.Load())
	}
	if !channel.recover() {
		t.Fatal("recover during a backoff should skip it")
	}
	select {
	case <-channel.wake:
	default:
		t.Fatal("recover did not wake the reconnect loop")
	}
	if _, err := channel.get(ctx); !errors.Is(err, guestErr) || attempts.Load() != 2 {
		t.Fatalf("recover did not dial at once: err=%v attempts=%d", err, attempts.Load())
	}
	// The skipped wait does not forgive the failures: the backoff keeps
	// growing until a connection succeeds.
	channel.mu.Lock()
	failures := channel.backoffFailures
	channel.mu.Unlock()
	if failures != 2 {
		t.Fatalf("backoffFailures = %d after a failed recovered attempt, want 2", failures)
	}
	// The failed attempt backs off again, and a second click right away is
	// limited.
	if channel.recover() {
		t.Fatal("second recover inside the interval should be refused")
	}
	if _, err := channel.get(ctx); !errors.Is(err, guestErr) || attempts.Load() != 2 {
		t.Fatalf("rate limit bypassed: attempts=%d", attempts.Load())
	}
	time.Sleep(channelRecoverInterval + 20*time.Millisecond)
	if !channel.recover() {
		t.Fatal("recover after the interval should skip the backoff again")
	}
	if _, err := channel.get(ctx); !errors.Is(err, guestErr) || attempts.Load() != 3 {
		t.Fatalf("recover after interval did not dial: attempts=%d", attempts.Load())
	}
}

// FEN-1132: a request that succeeded elsewhere (ReportReachable) makes the
// reconnect loop try at once instead of waiting out the backoff.
func TestTerminalChannelLoopReconnectsWhenNetworkProvesReachable(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	oldBase, oldMax, oldJitter, oldReach := channelReconnectBackoffBase, channelReconnectBackoffMax, channelReconnectJitter, connectivity.ReachableInterval
	channelReconnectBackoffBase = time.Minute
	channelReconnectBackoffMax = time.Minute
	channelReconnectJitter = func(d time.Duration) time.Duration { return d }
	connectivity.ReachableInterval = 0
	t.Cleanup(func() {
		channelReconnectBackoffBase, channelReconnectBackoffMax, channelReconnectJitter, connectivity.ReachableInterval = oldBase, oldMax, oldJitter, oldReach
	})
	network := connectivity.NewMonitor(func() bool { return true }, time.Hour)
	network.Start(ctx)
	var attempts atomic.Int32
	dialed := make(chan struct{}, 4)
	channel := &terminalChannel{
		ctx:     ctx,
		network: network,
		wake:    make(chan struct{}, 1),
		connect: func(context.Context) (*ssh.Client, error) {
			attempts.Add(1)
			dialed <- struct{}{}
			return nil, errors.New("dial tcp: i/o timeout")
		},
	}
	done := channel.start()
	t.Cleanup(func() {
		// Drain the reconnect attempt before restoring the shared backoff knobs.
		cancel()
		<-done
	})
	<-dialed
	// Let the loop settle into its minute-long backoff wait.
	time.Sleep(50 * time.Millisecond)
	network.ReportReachable()
	select {
	case <-dialed:
	case <-time.After(time.Second):
		t.Fatalf("reachable signal did not reconnect; attempts=%d", attempts.Load())
	}
}
