package cli

import (
	"context"
	"encoding/json"
	"fennec/internal/account"
	"fennec/internal/cloudops"
	"fennec/internal/control"
	"fennec/internal/controlplane"
	"fennec/internal/launcher"
	"fennec/internal/terminalstream"
	"log"
	"path/filepath"
	"time"
)

func (s *daemonServices) session(ctx context.Context, _ account.Principal, runtimeID, operation string, params controlplane.SessionParams) (any, error) {
	s.mu.Lock()
	channel := s.channel
	config := s.config
	ready := s.brokerReady
	s.mu.Unlock()
	if channel == nil || !ready || runtimeID != config.RuntimeID {
		return nil, &control.Fault{Code: "not_ready", Message: "Runtime services are not ready", Retryable: true}
	}
	if operation == "list" {
		return channel.cachedListing(true), nil
	}
	if operation == "launch" {
		receipt, err := launcher.RequestLaunch(ctx, config.Socket, launcher.LaunchIntent{RequestID: params.SessionID, Agent: params.Agent, Directory: params.Directory, Arguments: params.Arguments})
		if err != nil {
			// The broker's reasons are written for the user (run location,
			// preparation, an unknown outcome to inspect); keep them. A refusal
			// before anything started is launch_refused; launch_failed leaves the
			// outcome unknown.
			if launcher.IsNotStarted(err) {
				return nil, &control.Fault{Code: "launch_refused", Message: err.Error()}
			}
			return nil, &control.Fault{Code: "launch_failed", Message: err.Error()}
		}
		if err := launcher.SaveReceipt(filepath.Join(s.home, ".config/fennec/launches"), receipt); err != nil {
			return nil, err
		}
		channel.cachedListing(true)
		return receipt, nil
	}
	channel.mu.Lock()
	service := channel.service
	channel.mu.Unlock()
	if operation == "refresh" {
		if s.network != nil && !s.network.Online() {
			return channel.cachedListing(false), nil
		}
		service.update(ctx)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if s.network != nil && !s.network.Online() {
			return channel.cachedListing(false), nil
		}
		service.mu.Lock()
		problem := service.problem
		service.mu.Unlock()
		if problem != "" {
			return nil, &control.Fault{Code: "refresh_failed", Message: "Session refresh failed", Retryable: true}
		}
		return channel.cachedListing(false), nil
	}
	if operation == "attach" || operation == "resume" {
		reply := service.handle(ctx, fenServiceRequest{Operation: operation, SessionID: params.SessionID, RuntimeID: runtimeID, Address: params.Address})
		if reply.Error != "" {
			return nil, &control.Fault{Code: "attach_failed", Message: reply.Error}
		}
		return reply, nil
	}
	if operation == "stop" {
		reply := service.handle(ctx, fenServiceRequest{Operation: "kill", RuntimeID: runtimeID, SessionID: params.SessionID, Address: params.Address})
		if reply.Error != "" {
			return nil, &control.Fault{Code: "stop_unconfirmed", Message: reply.Error}
		}
		return map[string]any{"state": "finished", "session_id": params.SessionID, "timings_ms": reply.Timings}, nil
	}
	address := params.Address
	if address == "" {
		service.mu.Lock()
		for _, session := range service.sessions {
			if session.Receipt.SessionID == params.SessionID {
				address = session.Receipt.Address
				break
			}
		}
		service.mu.Unlock()
	}
	if address == "" {
		if receipt, err := launcher.ReadReceipt(filepath.Join(s.home, ".config/fennec/launches"), params.SessionID); err == nil && receipt.RuntimeID == runtimeID {
			address = receipt.Address
		}
	}
	transport, err := channel.get(ctx)
	if err != nil {
		return nil, err
	}
	result, err := measuredSessionOperation(ctx, transport, cloudops.Operation{Kind: operation, Address: address, SessionID: params.SessionID, Text: params.Text})
	if err != nil {
		return nil, err
	}
	return json.RawMessage(result), nil
}

// Keep nested timing boundaries in internal diagnostics, never input contents.
// This distinguishes a slow remote operation from write contention and WAN RTT.
func measuredSessionOperation(ctx context.Context, transport *terminalstream.Transport, operation cloudops.Operation) (json.RawMessage, error) {
	raw, timings, err := transport.OperateMeasured(ctx, operation)
	if err != nil {
		return nil, err
	}
	var result map[string]json.RawMessage
	if err := json.Unmarshal(raw, &result); err != nil || result == nil {
		return raw, nil
	}
	existing := map[string]float64{}
	_ = json.Unmarshal(result["timings_ms"], &existing)
	if existing == nil {
		existing = map[string]float64{}
	}
	for key, value := range timings {
		existing[key] = value
	}
	result["timings_ms"], _ = json.Marshal(existing)
	return json.Marshal(result)
}

// dispatchSession serves `fen attach`/`resume`/`kill`. Their failures go to
// the daemon log, so an exported log says why Fennec Terminal could not show
// a cloud session (FEN-33: it only said "try again").
func (s *daemonServices) dispatchSession(ctx context.Context, raw json.RawMessage) (any, error) {
	var request fenServiceRequest
	if json.Unmarshal(raw, &request) != nil {
		return nil, &control.Fault{Code: "invalid_params", Message: "Invalid session request"}
	}
	reply, err := s.dispatchSessionRequest(ctx, request)
	if request.Operation != "list" && request.Operation != "refresh" {
		if err != nil {
			log.Printf("session %s %s failed: %v", request.Operation, request.SessionID, err)
		} else if r, ok := reply.(fenServiceReply); ok && r.Error != "" {
			log.Printf("session %s %s failed: %s", request.Operation, request.SessionID, r.Error)
		}
	}
	return reply, err
}

func (s *daemonServices) dispatchSessionRequest(ctx context.Context, request fenServiceRequest) (any, error) {
	lifecycle, _, epoch, ok := s.account.Session()
	if !ok {
		return nil, &control.Fault{Code: "login_required", Message: "Sign in first"}
	}
	s.mu.Lock()
	channel := s.channel
	runtimeID := s.config.RuntimeID
	current := s.epoch
	s.mu.Unlock()
	if current != epoch || channel == nil {
		return nil, &control.Fault{Code: "not_ready", Message: "Session service is not ready", Retryable: true}
	}
	if request.RuntimeID != "" && request.RuntimeID != runtimeID {
		return nil, &control.Fault{Code: "runtime_mismatch", Message: "Session runtime mismatch"}
	}
	request.RuntimeID = runtimeID
	channel.mu.Lock()
	service := channel.service
	channel.mu.Unlock()
	if service == nil {
		return nil, &control.Fault{Code: "not_ready", Message: "Session service is not ready", Retryable: true}
	}
	operation, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(lifecycle, cancel)
	defer stop()
	return service.handle(operation, request), nil
}

// MaxSessionsWait caps how long sessions.wait holds.
const maxSessionsWait = 20 * time.Second

// installSessionsWait adds sessions.wait (FEN-468): the cached session
// listing as sessions.list gives it, plus "stamp", once the listing differs
// from params.since or after params.wait_ms. The window asked sessions.list
// every 2 s; now one call is held until the sessions change.
func installSessionsWait(s *daemonServices, c *controlplane.Controller) {
	c.Additional["sessions.wait"] = func(ctx context.Context, raw json.RawMessage) (any, error) {
		var params struct {
			Backend           string `json:"backend"`
			ExpectedRuntimeID string `json:"expected_runtime_id"`
			Since             string `json:"since"`
			WaitMS            int    `json:"wait_ms"`
		}
		if len(raw) > 0 && json.Unmarshal(raw, &params) != nil || params.WaitMS < 0 {
			return nil, &control.Fault{Code: "invalid_params", Message: "Invalid session wait"}
		}
		targetsFenbase, routeErr := classifyExplicitSessionBackend(params.Backend, params.ExpectedRuntimeID)
		if routeErr != nil {
			return nil, routeErr
		}
		if targetsFenbase {
			fb := s.activeFenbase()
			if fb == nil {
				return nil, fenbaseDisabledFault()
			}
			value, _, err := fb.waitSessions(ctx, raw)
			return value, err
		}
		// FEN-1380: while a Fenbase context is the selected service, a wait
		// that names no backend says so instead of listing the cloud
		// computer, so every window follows the one choice. Nothing here
		// runs while the developer switch is off.
		fb := s.activeFenbase()
		if service := fb.serviceContext(); service != "" {
			return map[string]any{"terminals": []any{}, "service": fenbaseRuntimePrefix + service, "stamp": ""}, nil
		}
		s.mu.Lock()
		channel, ready := s.channel, s.brokerReady
		s.mu.Unlock()
		if channel == nil || !ready {
			return nil, &control.Fault{Code: "not_ready", Message: "Runtime services are not ready", Retryable: true}
		}
		channel.mu.Lock()
		service := channel.service
		channel.mu.Unlock()
		if service == nil {
			return nil, &control.Fault{Code: "not_ready", Message: "Runtime services are not ready", Retryable: true}
		}
		// Without list_wait the listing is kept by refreshes; ask for one
		// as sessions.list does (cachedListing skips it while held).
		channel.cachedListing(true)
		wait := min(time.Duration(params.WaitMS)*time.Millisecond, maxSessionsWait)
		if params.Since == "" {
			wait = 0
		}
		waitCtx := ctx
		if fb != nil {
			// A change of the selected service ends the wait early.
			held, release := context.WithCancel(ctx)
			defer release()
			changed := fb.changes()
			go func() {
				select {
				case <-changed:
					release()
				case <-held.Done():
				}
			}()
			waitCtx = held
		}
		stamp := service.waitListing(waitCtx, params.Since, wait)
		if selected := fb.serviceContext(); selected != "" {
			return map[string]any{"terminals": []any{}, "service": fenbaseRuntimePrefix + selected, "stamp": ""}, nil
		}
		var listing map[string]json.RawMessage
		if err := json.Unmarshal(channel.cachedListing(false), &listing); err != nil {
			return nil, err
		}
		listing["stamp"], _ = json.Marshal(stamp)
		return listing, nil
	}
}
