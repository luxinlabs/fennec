package localssh

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"fennec/internal/runta"
	"fennec/internal/telemetry"
	"golang.org/x/crypto/ssh"
)

type pauseEvent struct {
	name   string
	fields telemetry.Fields
}

// pauseRecorder keeps every event with its fields.
type pauseRecorder struct {
	mu     sync.Mutex
	events []pauseEvent
}

func (r *pauseRecorder) record(name string, f telemetry.Fields) {
	fields := telemetry.Fields{}
	for k, v := range f {
		fields[k] = v
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, pauseEvent{name, fields})
}

func (r *pauseRecorder) take() []pauseEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	events := r.events
	r.events = nil
	return events
}

// pausedLinkConfig is a daemon-style Link whose shared connection fails with
// the runtime's paused status until paused is cleared; calls counts rounds.
func pausedLinkConfig(t *testing.T, paused *atomic.Bool, calls *atomic.Int32) LinkConfig {
	t.Helper()
	directory := t.TempDir()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.MarshalPrivateKey(private, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(directory, "host_key"), pem.EncodeToMemory(key), 0600); err != nil {
		t.Fatal(err)
	}
	identity := newSigner(t)
	config := LinkConfig{Directory: directory, RuntimeID: "owned", VerifiedOwner: "owner", Name: "Mac.local", LocalAddress: "127.0.0.1:1"}
	config.SharedSSH = func(context.Context) (*ssh.Client, error) {
		calls.Add(1)
		if paused.Load() {
			return nil, fmt.Errorf("reconnect: %w", &runta.NotReadyError{Status: "paused"})
		}
		return &ssh.Client{}, nil
	}
	config.Bootstrap = func(context.Context, LinkBootstrap) (LinkBootstrapResult, error) {
		return LinkBootstrapResult{Ready: true, BridgePort: 1234, AgentPort: 1235, PublicKey: string(ssh.MarshalAuthorizedKey(identity.PublicKey()))}, nil
	}
	config.RelayDial = func(c context.Context, _ string, _ int) (net.Conn, error) {
		a, b := net.Pipe()
		context.AfterFunc(c, func() { b.Close() })
		return a, nil
	}
	config.Health = func(context.Context, LinkHealth) error { return nil }
	return config
}

// A runtime known to be paused holds the Relay link: after the round that
// found it, no further round starts and telemetry gets one waiting event
// instead of failed rounds. The moment the runtime resumes, the link
// reconnects at once, without waiting out a backoff (FEN-1367).
func TestLinkWaitsWhileRuntimePausedAndReconnectsAtOnceOnResume(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var paused atomic.Bool
	var calls atomic.Int32
	paused.Store(true)
	config := pausedLinkConfig(t, &paused, &calls)
	recorder := &pauseRecorder{}
	config.Metrics = newRelayLinkMetrics(filepath.Join(t.TempDir(), "relay-link.json"), nil, recorder.record, time.Now)
	config.Metrics.Connected()
	config.Metrics.Ended(fmt.Errorf("%w: exit status 255", errMacUnreachable))
	recorder.take()
	config.Pause = NewRuntimePause()
	config.Pause.Observe(true)

	connected := make(chan time.Time, 1)
	done := make(chan error, 1)
	go func() {
		done <- Link(ctx, nil, config, func(stage, _ string) {
			if stage == "connected" {
				select {
				case connected <- time.Now():
				default:
				}
				cancel()
			}
		})
	}()

	// The ordinary backoff would start rounds at 0 s, 1 s and 3 s.
	select {
	case <-connected:
		t.Fatal("connected while the runtime was paused")
	case <-time.After(3500 * time.Millisecond):
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("rounds while paused = %d, want 1", got)
	}
	var waiting, failed int
	for _, event := range recorder.take() {
		if event.name != relayLinkEventReconnectStep {
			continue
		}
		if event.fields["step"] == RelayStepWaitingPaused {
			waiting++
			if event.fields["outcome"] != "ok" || event.fields["error"] != nil || event.fields["attempts"] != 1 || event.fields["run_id"] == nil {
				t.Errorf("waiting event = %v", event.fields)
			}
		} else if event.fields["outcome"] != "ok" {
			failed++
		}
	}
	if waiting != 1 || failed != 1 {
		t.Fatalf("while paused: waiting events = %d, failed stage events = %d, want 1 and 1", waiting, failed)
	}

	paused.Store(false)
	resumed := time.Now()
	config.Pause.Observe(false)
	select {
	case at := <-connected:
		// Well inside the 1 s the shortest backoff step would add.
		if took := at.Sub(resumed); took > 700*time.Millisecond {
			t.Fatalf("reconnected %v after resume, want at once", took)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("did not reconnect after the runtime resumed")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("rounds = %d, want 2", got)
	}
}

// Without a reading that says paused, the link keeps its ordinary backoff,
// even when the round's own error carries a paused status: a state nobody
// has read lately is unknown and must never stop reconnects (FEN-1367).
func TestLinkKeepsBackoffWhenRuntimeStateUnknown(t *testing.T) {
	for name, pause := range map[string]func() *RuntimePause{
		"no pause source": func() *RuntimePause { return nil },
		"never read":      NewRuntimePause,
		"read failed": func() *RuntimePause {
			p := NewRuntimePause()
			p.Observe(true)
			p.Observe(false)
			return p
		},
		"stale reading": func() *RuntimePause {
			p := NewRuntimePause()
			p.Observe(true)
			p.now = func() time.Time { return time.Now().Add(runtimePauseFresh + time.Second) }
			return p
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), 3500*time.Millisecond)
			defer cancel()
			var paused atomic.Bool
			var calls atomic.Int32
			paused.Store(true)
			config := pausedLinkConfig(t, &paused, &calls)
			config.Pause = pause()
			if err := Link(ctx, nil, config, func(string, string) {}); err != nil {
				t.Fatal(err)
			}
			// Rounds at 0 s, 1 s and 3 s: reconnects went on, no faster than before.
			if got := calls.Load(); got < 2 || got > 3 {
				t.Fatalf("rounds in 3.5 s = %d, want 2 or 3", got)
			}
		})
	}
}

func TestRuntimePauseStateAndWake(t *testing.T) {
	var none *RuntimePause
	none.Observe(true)
	if paused, _ := none.State(); paused {
		t.Fatal("nil pause reported paused")
	}
	clock := newRelayClock()
	p := NewRuntimePause()
	p.now = clock.now
	if paused, _ := p.State(); paused {
		t.Fatal("unread pause reported paused")
	}
	p.Observe(true)
	paused, resumed := p.State()
	if !paused {
		t.Fatal("paused reading was not kept")
	}
	// Repeated paused readings keep it fresh and wake nobody.
	clock.advance(runtimePauseFresh - time.Second)
	p.Observe(true)
	clock.advance(runtimePauseFresh - time.Second)
	if paused, _ = p.State(); !paused {
		t.Fatal("a refreshed reading went stale")
	}
	select {
	case <-resumed:
		t.Fatal("woken while still paused")
	default:
	}
	// A reading older than runtimePauseFresh is unknown.
	clock.advance(2 * time.Second)
	if paused, _ = p.State(); paused {
		t.Fatal("stale reading still reported paused")
	}
	p.Observe(true)
	p.Observe(false)
	select {
	case <-resumed:
	default:
		t.Fatal("leaving paused did not wake waiters")
	}
	if paused, _ = p.State(); paused {
		t.Fatal("still paused after a not-paused reading")
	}
}

func TestWaitRuntimeResumedReleasesOnResumeStaleAndCancel(t *testing.T) {
	old := runtimePauseRecheck
	runtimePauseRecheck = 20 * time.Millisecond
	t.Cleanup(func() { runtimePauseRecheck = old })

	p := NewRuntimePause()
	p.Observe(true)
	released := make(chan bool, 1)
	go func() { released <- waitRuntimeResumed(context.Background(), p, nil) }()
	select {
	case <-released:
		t.Fatal("released while paused")
	case <-time.After(100 * time.Millisecond):
	}
	p.Observe(false)
	select {
	case ok := <-released:
		if !ok {
			t.Fatal("resume reported as canceled")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("resume did not release the wait")
	}

	// Readings stop arriving: the next recheck finds the state unknown.
	var stale atomic.Bool
	p = NewRuntimePause()
	p.now = func() time.Time {
		if stale.Load() {
			return time.Now().Add(runtimePauseFresh + time.Second)
		}
		return time.Now()
	}
	p.Observe(true)
	go func() { released <- waitRuntimeResumed(context.Background(), p, nil) }()
	stale.Store(true)
	select {
	case ok := <-released:
		if !ok {
			t.Fatal("stale reading reported as canceled")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stale reading did not release the wait")
	}

	p = NewRuntimePause()
	p.Observe(true)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { released <- waitRuntimeResumed(ctx, p, nil) }()
	cancel()
	select {
	case ok := <-released:
		if ok {
			t.Fatal("canceled wait reported a resume")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancel did not end the wait")
	}
}

func TestRelayWaitingPausedIsSentOncePerOutage(t *testing.T) {
	recorder := &pauseRecorder{}
	clock := newRelayClock()
	m := newRelayLinkMetrics(filepath.Join(t.TempDir(), "relay-link.json"), nil, recorder.record, clock.now)
	count := func() (n int, last telemetry.Fields) {
		for _, event := range recorder.take() {
			if event.name == relayLinkEventReconnectStep && event.fields["step"] == RelayStepWaitingPaused {
				n++
				last = event.fields
			}
		}
		return n, last
	}
	// Not in an outage (first start): nothing to report.
	m.WaitingPaused()
	if n, _ := count(); n != 0 {
		t.Fatalf("waiting events before any outage = %d", n)
	}
	m.Connected()
	clock.advance(time.Minute)
	m.Ended(fmt.Errorf("%w: exit status 255", errMacUnreachable))
	for i := 0; i < 3; i++ {
		round := m.StartRound()
		round.RecordStep(RelayStepSSH, 0, &runta.NotReadyError{Status: "paused"})
		round.End()
	}
	for i := 0; i < 4; i++ {
		m.WaitingPaused()
		clock.advance(time.Minute)
	}
	n, fields := count()
	if n != 1 {
		t.Fatalf("waiting events in one outage = %d, want 1", n)
	}
	if fields["outcome"] != "ok" || fields["attempts"] != 3 || fields["error"] != nil || fields["duration_ms"] != nil {
		t.Fatalf("waiting event = %v", fields)
	}
	// The next outage reports its own wait.
	m.Connected()
	clock.advance(time.Minute)
	m.Ended(fmt.Errorf("%w: exit status 255", errMacUnreachable))
	m.WaitingPaused()
	if n, _ = count(); n != 1 {
		t.Fatalf("waiting events in the next outage = %d, want 1", n)
	}
}
