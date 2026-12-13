package localssh

import (
	"context"
	"sync"
	"time"

	"fennec/internal/connectivity"
)

// A paused or stopped cloud computer stays unreachable until someone resumes
// it, which can be hours. Link used to keep reconnecting every 5 s through
// all of it: hundreds of rounds a night that could not succeed (FEN-1350,
// FEN-1366). RuntimePause lets the daemon, which already reads the runtime's
// status on each of its own reconnects, tell Link to wait instead (FEN-1367).
var (
	// runtimePauseFresh is how long one reading of "paused" stands. The daemon
	// reads the status at least every 30 s while it is online, so a reading
	// older than this means the reads stopped and the state is unknown.
	runtimePauseFresh = 2 * time.Minute
	// runtimePauseRecheck is how often a waiting Link looks again without
	// being woken, so a missed wake or a stale reading cannot hold it.
	runtimePauseRecheck = time.Minute
)

// RuntimePause is the latest known answer to "is the runtime paused or
// stopped". Unknown counts as not paused. Methods are safe for concurrent use
// and a nil receiver is always unknown.
type RuntimePause struct {
	mu      sync.Mutex
	paused  bool
	at      time.Time
	changed chan struct{}
	now     func() time.Time
}

func NewRuntimePause() *RuntimePause {
	return &RuntimePause{changed: make(chan struct{}), now: time.Now}
}

// Observe records one reading. paused is true only when the runtime's own
// status was read and is paused or stopped; a runtime that is running or
// starting, a connection that succeeded and a read that failed are all false.
// Leaving paused wakes every waiting Link at once.
func (p *RuntimePause) Observe(paused bool) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	was := p.paused
	p.paused, p.at = paused, p.now()
	if was && !paused {
		close(p.changed)
		p.changed = make(chan struct{})
	}
}

// State reports whether the runtime is known to be paused or stopped right
// now, and a channel that is closed when it stops being so.
func (p *RuntimePause) State() (bool, <-chan struct{}) {
	if p == nil {
		return false, nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.paused && p.now().Sub(p.at) <= runtimePauseFresh, p.changed
}

// waitRuntimeResumed holds a reconnect while the runtime is known to be
// paused or stopped. It returns true as soon as the runtime resumes, the
// reading goes stale or this Mac goes offline (Link's own offline wait takes
// over), and false when ctx ends. It starts no reconnect round and sends
// nothing while it waits.
func waitRuntimeResumed(ctx context.Context, pause *RuntimePause, network *connectivity.Monitor) bool {
	for {
		paused, resumed := pause.State()
		if !paused {
			return true
		}
		var netChanged <-chan struct{}
		if network != nil {
			netChanged = network.Changes()
			if !network.Online() {
				return true
			}
		}
		timer := time.NewTimer(runtimePauseRecheck)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-resumed:
			timer.Stop()
			return true
		case <-netChanged:
			timer.Stop()
		case <-timer.C:
		}
	}
}
