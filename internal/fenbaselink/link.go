package fenbaselink

import (
	"context"
	"encoding/json"
	"errors"
	"fennec/fenbase"
	"fennec/internal/agentservice"
	"fennec/internal/control"
	"strings"
	"sync"
	"time"
)

// Connection states reported by Status.
const (
	StateConnecting   = "connecting"
	StateConnected    = "connected"
	StateDisconnected = "disconnected"
	// StateFailed is terminal until the connection string changes: the
	// server rejected the credentials or does not speak control/1.
	StateFailed = "failed"
	StateClosed = "closed"
)

// Status is safe to return over RPC: it never includes the password.
type Status struct {
	State     string    `json:"state"`
	Context   string    `json:"context,omitempty"`
	Target    string    `json:"target"`
	User      string    `json:"user"`
	Workspace string    `json:"workspace,omitempty"`
	Source    string    `json:"source,omitempty"`
	Origin    string    `json:"origin,omitempty"`
	Error     string    `json:"error,omitempty"`
	Since     time.Time `json:"since"`
}

const (
	firstRetry  = time.Second
	lastRetry   = 10 * time.Second
	subscriberQ = 256
)

// Link keeps one authenticated connection to a Fenbase server and replaces
// it after a failure with capped backoff, matching the existing Fenbase
// reference client. Calls wait for a connection; session followers resume
// from their last applied sequence after every reconnect.
type Link struct {
	settings Settings
	target   fenbase.ConnectionURI

	mu          sync.Mutex
	client      *fenbase.Client
	state       string
	failure     error
	since       time.Time
	changed     chan struct{}
	subscribers map[string]map[chan agentservice.SessionEvent]struct{}
	cancel      context.CancelFunc
	finished    chan struct{}
}

// New validates the connection string. Call Start to connect.
func New(settings Settings) (*Link, error) {
	target, err := settings.Target()
	if err != nil {
		return nil, err
	}
	return &Link{settings: settings, target: target, state: StateDisconnected, since: time.Now(), changed: make(chan struct{}), subscribers: map[string]map[chan agentservice.SessionEvent]struct{}{}}, nil
}

// Start connects in the background until Close or ctx ends.
func (link *Link) Start(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	link.mu.Lock()
	link.cancel = cancel
	link.finished = make(chan struct{})
	finished := link.finished
	link.mu.Unlock()
	go func() {
		defer close(finished)
		link.run(ctx)
	}()
}

// Close stops reconnecting and closes the current connection.
func (link *Link) Close() {
	link.mu.Lock()
	cancel, finished := link.cancel, link.finished
	link.mu.Unlock()
	if cancel != nil {
		cancel()
		<-finished
	}
}

// Fatal reports errors that retrying with the same connection string cannot fix.
func Fatal(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, fenbase.ErrAuthentication) || strings.Contains(err.Error(), "does not support") || strings.Contains(err.Error(), "invalid challenge")
}

func (link *Link) WaitReady(ctx context.Context, session string) error {
	return waitReady(ctx, func(status any) error {
		return link.Call(ctx, "session.runtime", session, nil, status)
	})
}

func waitReady(ctx context.Context, read func(any) error) error {
	for {
		var status struct {
			Loaded bool `json:"loaded"`
			Ready  bool `json:"ready"`
		}
		if err := read(&status); err != nil {
			return err
		}
		if !status.Loaded {
			return errors.New("session runtime stopped before becoming ready")
		}
		if status.Ready {
			return nil
		}
		if !sleep(ctx, 100*time.Millisecond) {
			return ctx.Err()
		}
	}
}

// firstAttempt bounds one attempt to connect (FEN-1395). An attempt begun
// while packets are silently dropped used to hang for its whole handshake
// timeout, 20 to 45 seconds, after the path was back. Connecting through the
// gateway takes about 4 seconds; an attempt that runs out of time is given
// twice as long the next time, up to lastAttempt, so a slow connection is
// not cancelled for ever.
var (
	firstAttempt = 10 * time.Second
	lastAttempt  = 20 * time.Second
)

// dialWithin is dialTarget given up after limit. The abandoned attempt ends
// by itself; a connection it still makes is closed.
func dialWithin(ctx context.Context, limit time.Duration, settings Settings, target fenbase.ConnectionURI) (*fenbase.Client, error) {
	attempt, cancel := context.WithTimeout(ctx, limit)
	type outcome struct {
		client *fenbase.Client
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		client, err := dialTarget(attempt, settings, target)
		done <- outcome{client, err}
	}()
	select {
	case result := <-done:
		cancel()
		return result.client, result.err
	case <-attempt.Done():
		cancel()
		go func() {
			if result := <-done; result.client != nil {
				result.client.Close()
			}
		}()
		return nil, attempt.Err()
	}
}

func (link *Link) run(ctx context.Context) {
	delay := firstRetry
	limit := firstAttempt
	for ctx.Err() == nil {
		link.set(StateConnecting, nil, nil)
		client, err := dialWithin(ctx, limit, link.settings, link.target)
		if errors.Is(err, context.DeadlineExceeded) {
			limit = min(2*limit, lastAttempt)
		} else {
			limit = firstAttempt
		}
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			if Fatal(err) {
				link.set(StateFailed, nil, err)
				return
			}
			link.set(StateDisconnected, nil, err)
			if !sleep(ctx, delay) {
				break
			}
			delay = min(2*delay, lastRetry)
			continue
		}
		delay = firstRetry
		link.set(StateConnected, client, nil)
		link.pump(ctx, client)
		client.Close()
		link.dropSubscribers()
		if ctx.Err() == nil {
			link.set(StateDisconnected, nil, errors.New("connection lost"))
			if !sleep(ctx, firstRetry) {
				break
			}
		}
	}
	link.set(StateClosed, nil, nil)
}

func sleep(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// pump delivers session notifications to followers until the connection ends.
func (link *Link) pump(ctx context.Context, client *fenbase.Client) {
	for {
		select {
		case <-ctx.Done():
			return
		case message, open := <-client.Events():
			if !open {
				return
			}
			if message.Type != "session.output" || message.Session == "" {
				continue
			}
			var event agentservice.SessionEvent
			if json.Unmarshal(message.Data, &event) != nil {
				continue
			}
			link.mu.Lock()
			for subscriber := range link.subscribers[message.Session] {
				select {
				case subscriber <- event:
				default:
					// A follower that falls behind re-attaches from its cursor.
					delete(link.subscribers[message.Session], subscriber)
					close(subscriber)
				}
			}
			link.mu.Unlock()
		}
	}
}

func (link *Link) set(state string, client *fenbase.Client, failure error) {
	link.mu.Lock()
	defer link.mu.Unlock()
	link.state, link.client, link.failure, link.since = state, client, failure, time.Now()
	close(link.changed)
	link.changed = make(chan struct{})
}

func (link *Link) dropSubscribers() {
	link.mu.Lock()
	defer link.mu.Unlock()
	for session, set := range link.subscribers {
		for subscriber := range set {
			close(subscriber)
		}
		delete(link.subscribers, session)
	}
}

// Status describes the connection without secrets.
func (link *Link) Status() Status {
	link.mu.Lock()
	defer link.mu.Unlock()
	status := Status{State: link.state, Context: link.settings.Context, Target: Redact(link.settings.URI), User: link.target.Username, Workspace: link.target.Workspace, Source: link.settings.Source, Origin: link.settings.Origin, Since: link.since}
	if link.failure != nil {
		status.Error = link.failure.Error()
	}
	return status
}

// Wait blocks until the link is connected, has failed for good, or ctx ends.
func (link *Link) Wait(ctx context.Context) (*fenbase.Client, error) {
	for {
		link.mu.Lock()
		client, state, failure, changed := link.client, link.state, link.failure, link.changed
		link.mu.Unlock()
		switch {
		case client != nil:
			return client, nil
		case state == StateFailed:
			return nil, failure
		case state == StateClosed:
			return nil, errors.New("Fenbase connection closed")
		}
		select {
		case <-ctx.Done():
			if failure != nil {
				return nil, failure
			}
			return nil, ctx.Err()
		case <-changed:
		}
	}
}

// Call runs one Fenbase operation once a connection is available. Mutations
// are never retried here: an uncertain outcome comes back as an error that
// names the operation ID to query with session.operation.
func (link *Link) Call(ctx context.Context, operation, session string, input, output any) error {
	client, err := link.Wait(ctx)
	if err != nil {
		return err
	}
	return client.Call(ctx, operation, session, input, output)
}

func (link *Link) subscribe(session string) chan agentservice.SessionEvent {
	subscriber := make(chan agentservice.SessionEvent, subscriberQ)
	link.mu.Lock()
	defer link.mu.Unlock()
	if link.subscribers[session] == nil {
		link.subscribers[session] = map[chan agentservice.SessionEvent]struct{}{}
	}
	link.subscribers[session][subscriber] = struct{}{}
	return subscriber
}

func (link *Link) unsubscribe(session string, subscriber chan agentservice.SessionEvent) {
	link.mu.Lock()
	defer link.mu.Unlock()
	if _, ok := link.subscribers[session][subscriber]; ok {
		delete(link.subscribers[session], subscriber)
		close(subscriber)
	}
}

// Follow handles a session's durable events in order. OnAttach runs after
// each (re)attach with the server's metadata; OnEvent runs for every event
// after the applied cursor, which advances only once OnEvent returns nil.
// OnDetach runs when the connection drops and Follow is about to re-attach.
type Follow struct {
	Session  string
	After    uint64
	OnAttach func(agentservice.AttachResult)
	OnEvent  func(agentservice.SessionEvent) error
	OnDetach func(cursor uint64)
}

// Follow returns when ctx ends, OnEvent fails, the server rejects the attach
// with a non-retryable fault, or the link fails for good. It returns the last
// applied sequence.
func (link *Link) Follow(ctx context.Context, follow Follow) (uint64, error) {
	cursor := follow.After
	for {
		if _, err := link.Wait(ctx); err != nil {
			if ctx.Err() != nil {
				return cursor, nil
			}
			return cursor, err
		}
		// Subscribe before attaching: the server answers before it replays.
		events := link.subscribe(follow.Session)
		callCtx, stop := context.WithTimeout(ctx, 20*time.Second)
		var attached agentservice.AttachResult
		err := link.Call(callCtx, "session.attach", follow.Session, agentservice.AttachParams{After: cursor}, &attached)
		stop()
		if err != nil {
			link.unsubscribe(follow.Session, events)
			if ctx.Err() != nil {
				return cursor, nil
			}
			var fault *control.Fault
			if errors.As(err, &fault) && !fault.Retryable {
				return cursor, err
			}
			if !sleep(ctx, firstRetry) {
				return cursor, nil
			}
			continue
		}
		if follow.OnAttach != nil {
			follow.OnAttach(attached)
		}
		resync, err := consume(ctx, events, &cursor, follow.OnEvent)
		link.unsubscribe(follow.Session, events)
		if err != nil || ctx.Err() != nil {
			return cursor, err
		}
		if follow.OnDetach != nil && !resync {
			follow.OnDetach(cursor)
		}
	}
}

// consume applies events in sequence. It returns resync=true on a gap so the
// caller re-attaches from the applied cursor instead of skipping events.
func consume(ctx context.Context, events <-chan agentservice.SessionEvent, cursor *uint64, handle func(agentservice.SessionEvent) error) (bool, error) {
	for {
		select {
		case <-ctx.Done():
			return false, nil
		case event, open := <-events:
			if !open {
				return false, nil
			}
			if event.Sequence <= *cursor {
				continue
			}
			if event.Sequence != *cursor+1 {
				return true, nil
			}
			if handle != nil {
				if err := handle(event); err != nil {
					return false, err
				}
			}
			*cursor = event.Sequence
		}
	}
}
