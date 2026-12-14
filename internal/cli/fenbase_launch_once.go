package cli

import (
	"context"
	"errors"
	"strings"
	"time"

	"fennec/internal/agentservice"
	"fennec/internal/control"
	"fennec/internal/fenbaselink"
)

// FEN-1388: one New session, one session. A client names each launch with a
// request identifier. The daemon answers a repeated identifier with the
// launch it already has, the server creates at most one session for it, and
// a launch that fails or times out after its session was created removes
// that session instead of leaving it in the list.

const (
	fenbaseLaunchKept      = 10 * time.Minute
	fenbaseLaunchesKept    = 256
	fenbaseDiscardDeadline = 10 * time.Minute
)

// fenbaseLaunch is one sessions.start the daemon is carrying out or has
// answered successfully.
type fenbaseLaunch struct {
	done     chan struct{}
	value    any
	err      error
	finished time.Time
}

func validFenbaseLaunchRequest(request string) bool {
	return len(request) <= 128 && !strings.ContainsAny(request, "\x00\r\n")
}

// launchOnce runs start for the first caller of request and gives every
// other caller of the same request its result. A failed launch is forgotten
// so the same request can be tried again; the server's own record of the
// request keeps that retry from creating a second session.
func (h *fenbaseControl) launchOnce(ctx context.Context, request string, start func() (any, error)) (any, error) {
	h.mu.Lock()
	if h.launches == nil {
		h.launches = map[string]*fenbaseLaunch{}
	}
	now := time.Now()
	for key, launch := range h.launches {
		if !launch.finished.IsZero() && (now.Sub(launch.finished) > fenbaseLaunchKept || len(h.launches) > fenbaseLaunchesKept) {
			delete(h.launches, key)
		}
	}
	if launch := h.launches[request]; launch != nil {
		h.mu.Unlock()
		select {
		case <-launch.done:
			return launch.value, launch.err
		case <-ctx.Done():
			return nil, fenbaseFault("launch_failed", ctx.Err())
		}
	}
	launch := &fenbaseLaunch{done: make(chan struct{})}
	h.launches[request] = launch
	h.mu.Unlock()

	launch.value, launch.err = start()
	h.mu.Lock()
	launch.finished = time.Now()
	if launch.err != nil && h.launches[request] == launch {
		delete(h.launches, request)
	}
	h.mu.Unlock()
	close(launch.done)
	return launch.value, launch.err
}

// fenbaseCreateRejected reports that the server answered session.create with
// a refusal, so no session exists for the request. Any other failure (a
// timeout, a dropped connection) leaves the outcome unknown.
func fenbaseCreateRejected(err error) bool {
	var fault *control.Fault
	return errors.As(err, &fault) && fault.Code != "operation_uncertain"
}

// discardFailedLaunch removes the session a failed launch left on the
// server, in the background and with retries: the failure is often the
// server being slow or restarting, when a single attempt would fail too.
// With no session ID (session.create itself had no answer) it asks again
// with the same request identifier, which returns the session that request
// made, and removes that.
func (h *fenbaseControl) discardFailedLaunch(link *fenbaselink.Link, runCtx context.Context, id string, createParams map[string]any) {
	go func() {
		deadline := time.Now().Add(fenbaseDiscardDeadline)
		for delay := time.Second; ; delay = min(2*delay, 30*time.Second) {
			ctx, cancel := h.operationContext(context.Background(), runCtx, 20*time.Second)
			err := discardFenbaseSession(ctx, link, &id, createParams)
			cancel()
			if err == nil {
				h.notifyChanged()
				return
			}
			if time.Now().After(deadline) {
				return
			}
			wait := time.NewTimer(delay)
			if runCtx == nil {
				<-wait.C
				continue
			}
			select {
			case <-wait.C:
			case <-runCtx.Done():
				wait.Stop()
				return
			}
		}
	}()
}

func discardFenbaseSession(ctx context.Context, link *fenbaselink.Link, id *string, createParams map[string]any) error {
	if *id == "" {
		var created agentservice.Session
		if err := link.Call(ctx, "session.create", "", createParams, &created); err != nil {
			if fenbaseCreateRejected(err) {
				return nil
			}
			return err
		}
		*id = created.ID
	}
	_ = link.Call(ctx, "session.stop", *id, nil, nil)
	err := link.Call(ctx, "session.delete", *id, nil, nil)
	if err != nil && strings.Contains(err.Error(), "session not found") {
		return nil
	}
	return err
}
