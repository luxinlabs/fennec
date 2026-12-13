package controlplane

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fennec/internal/account"
	"fennec/internal/byoc"
	"fennec/internal/cloudstate"
	"fennec/internal/commandstream"
	"fennec/internal/connectivity"
	"fennec/internal/control"
	"fennec/internal/runta"
	"fennec/internal/setup"
	"fennec/internal/telemetry"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh/knownhosts"
)

type TerminalStatus struct {
	Version string `json:"version"`
	SHA256  string `json:"sha256,omitempty"`
	Source  string `json:"source"`
}

type RuntimeState struct {
	Terminal    *TerminalStatus   `json:"terminal,omitempty"`
	Epoch       uint64            `json:"epoch"`
	Generation  uint64            `json:"generation"`
	Pending     bool              `json:"pending"`
	Running     bool              `json:"running"`
	Offline     bool              `json:"offline,omitempty"`
	Stage       string            `json:"stage"`
	RuntimeID   string            `json:"runtime_id,omitempty"`
	Error       string            `json:"error,omitempty"`
	Connection  string            `json:"connection,omitempty"`
	Preparation map[string]string `json:"preparation,omitempty"`
	// Retrying marks a failed preparation that the daemon retries on its own,
	// so the UI can show automatic setup retry without claiming a lost connection.
	Retrying bool                         `json:"retrying,omitempty"`
	Events   map[string]map[string]string `json:"events,omitempty"`
}

func (c *Controller) wakeChannelLocked() chan struct{} {
	if c.runtimeWake == nil {
		c.runtimeWake = make(chan struct{}, 1)
	}
	return c.runtimeWake
}

func (c *Controller) notifyRuntimeWakeLocked() {
	select {
	case c.wakeChannelLocked() <- struct{}{}:
	default:
	}
}

// RuntimeStatus is the snapshot runtime.status returns.
func (c *Controller) RuntimeStatus() RuntimeState { return c.runtimeSnapshot() }

func (c *Controller) runtimeSnapshot() RuntimeState {
	account := c.Account.Snapshot()
	online := c.Connectivity == nil || c.Connectivity.Online()
	// Asked before taking c.mu: the services take their own lock.
	connection := ""
	unreachableCause := ""
	if online && c.CloudConnection != nil {
		connection = c.CloudConnection(account.Epoch)
		if connection == "unreachable" && c.UnreachableCause != nil {
			unreachableCause = c.UnreachableCause(account.Epoch)
		}
	}
	result := c.runtimeState(account, online, connection, unreachableCause)
	if online && result.RuntimeID != "" && c.RunningTerminal != nil {
		result.Terminal = c.RunningTerminal(account.Epoch, result.RuntimeID)
	}
	return result
}

func (c *Controller) runtimeState(account account.Snapshot, online bool, connection, unreachableCause string) RuntimeState {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.runtime.Epoch != account.Epoch {
		if account.Active() && !online {
			return RuntimeState{Epoch: account.Epoch, Offline: true, Stage: "offline"}
		}
		return RuntimeState{Epoch: account.Epoch, Stage: "idle"}
	}
	result := c.runtime
	result.Connection = connection
	result.Pending = c.runtimeAgain
	result.Retrying = result.Stage == "failed" && c.runtimeRetry
	result.Events = make(map[string]map[string]string, len(c.runtime.Events))
	for kind, event := range c.runtime.Events {
		copy := make(map[string]string, len(event))
		for k, v := range event {
			copy[k] = v
		}
		result.Events[kind] = copy
	}
	if !online && account.Active() && result.Stage != "disabled" {
		result.Offline = true
		result.Stage = "offline"
		result.Error = ""
		result.Running = false
	}
	// A prepared computer this online Mac cannot reach is not ready. Only the
	// reported stage changes: the resident channel keeps reconnecting, and the
	// stage returns to ready as soon as it does.
	if connection == "unreachable" && account.Active() && result.Stage == "ready" {
		result.Stage = "unreachable"
		result.Error = unreachableCause
	}
	result.Preparation = runtimePreparation(result)
	return result
}
func (c *Controller) ensureRuntime(_ context.Context, _ json.RawMessage) (any, error) {
	lifecycle, principal, epoch, ok := c.Account.Session()
	if !ok {
		return nil, &control.Fault{Code: "login_required", Message: "Sign in before preparing a runtime"}
	}
	online := c.Connectivity == nil || c.Connectivity.Refresh()
	unreachable := online && c.CloudConnection != nil && c.CloudConnection(epoch) == "unreachable"
	c.mu.Lock()
	if c.cloudPausedEpoch != epoch {
		c.cloudPaused = false
	}
	if c.cloudPaused && c.cloudPausedEpoch == epoch {
		c.mu.Unlock()
		return nil, &control.Fault{Code: "cloud_disabled", Message: "Create a cloud computer to continue"}
	}
	if c.maintenance || c.PreparationBlocked != nil && c.PreparationBlocked() {
		c.mu.Unlock()
		return nil, &control.Fault{Code: "uninstall_pending", Message: "Finish the pending uninstall before starting cloud work"}
	}
	if c.replacing {
		// ReplaceDeletedRuntime starts preparation itself once the services
		// bound to the deleted computer are gone.
		c.mu.Unlock()
		return c.runtimeSnapshot(), nil
	}
	if c.runtime.Epoch == epoch && (c.runtime.Running || (c.runtime.Stage == "ready" && !unreachable)) {
		c.mu.Unlock()
		return c.runtimeSnapshot(), nil
	}
	if !online {
		c.preparation.offline()
		if c.runtime.Epoch != epoch {
			c.runtimeAgain = false
			c.runtime = RuntimeState{Epoch: epoch, Offline: true, Stage: "offline", Events: map[string]map[string]string{}}
		} else {
			c.runtime.Running = false
			c.runtime.Offline = true
			c.runtime.Stage = "offline"
			c.runtime.Error = ""
		}
		c.mu.Unlock()
		return c.runtimeSnapshot(), nil
	}
	if c.runtime.Epoch != epoch {
		c.runtimeAgain = false
	}
	// A repeated preparation in the same epoch keeps the computer it last
	// confirmed: its broker and resident channel stay usable while preparation
	// reconciles, so session operations must not be refused meanwhile. A
	// different computer replaces the ID through its runtime_id events, and
	// ReplaceDeletedRuntime clears it explicitly.
	previousID := ""
	if c.runtime.Epoch == epoch {
		previousID = c.runtime.RuntimeID
	}
	c.runtimeGeneration++
	c.runtimeRetry = false
	c.runtimeOfflineCancel = false
	c.runtime = RuntimeState{Epoch: epoch, Generation: c.runtimeGeneration, Running: true, Stage: "preparing", RuntimeID: previousID, Events: map[string]map[string]string{}}
	ctx, cancel := context.WithTimeout(lifecycle, 12*time.Minute)
	done := make(chan struct{})
	c.runtimeCancel = cancel
	c.runtimeDone = done
	generation := c.runtimeGeneration
	c.beginPreparationLocked(epoch)
	c.mu.Unlock()
	go func() {
		defer close(done)
		defer cancel()
		started := time.Now()
		log.Printf("cloud computer preparation %d started (account epoch %d, runtime %q)", generation, epoch, previousID)
		lastStage := ""
		writer := &runtimeEvents{emit: func(event map[string]string) {
			c.mu.Lock()
			defer c.mu.Unlock()
			if ctx.Err() != nil || c.runtime.Epoch != epoch || c.runtimeAgain {
				return
			}
			switch event["type"] {
			case "preparation_progress":
				c.preparation.progress(event["stage"], time.Now())
				return
			case "runtime_progress", "connector_ready", "shared_services_ready", "model_catalog", "route_results", "agent_routes", "provider_catalog", "configuration_profile":
			default:
				return
			}
			if event["type"] == "runtime_progress" {
				c.preparation.progress(event["stage"], time.Now())
			}
			if event["type"] == "runtime_progress" && event["stage"]+event["status"] != lastStage {
				lastStage = event["stage"] + event["status"]
				log.Printf("cloud computer preparation %d: %s %s %s", generation, event["stage"], event["runtime_id"], event["status"])
			}
			c.runtime.Events[event["type"]] = event
			if event["type"] == "runtime_progress" && event["stage"] == "replacing" {
				c.runtime.RuntimeID = ""
			}
			if id := event["runtime_id"]; id != "" {
				c.runtime.RuntimeID = id
			}
		}}
		err := c.Prepare(ctx, principal, writer)
		c.mu.Lock()
		if c.runtime.Epoch == epoch && !c.runtimeAgain && ctx.Err() == nil {
			c.preparation.progress("check_connectivity", time.Now())
		}
		c.mu.Unlock()
		logPreparationResult(generation, time.Since(started), err, ctx.Err())
		var api *runta.APIError
		if token, isRunta := principal.RuntaToken(); isRunta && errors.As(err, &api) && api.Status == 401 {
			c.Account.RejectCredential(token, epoch)
		}
		nowOnline := c.Connectivity == nil || c.Connectivity.Refresh()
		offline := !nowOnline || connectivity.IsOfflineError(err, nowOnline)
		c.mu.Lock()
		// FEN-620: cancelled for a network drop that is already over by
		// now: still an offline pause, which the reconnect loop retries,
		// not a failure no retry covers (context.Canceled).
		if c.runtimeOfflineCancel && c.runtimeGeneration == generation && errors.Is(err, context.Canceled) {
			offline = true
		}
		defer func() {
			again := c.runtimeAgain && !offline && !c.maintenance && !(c.cloudPaused && c.cloudPausedEpoch == epoch) && c.runtime.Epoch == epoch && lifecycle.Err() == nil
			if again {
				c.runtimeAgain = false
				c.runtime.Stage = "retrying"
			}
			c.notifyRuntimeWakeLocked()
			c.mu.Unlock()
			if again {
				_, _ = c.ensureRuntime(lifecycle, nil)
			}
		}()
		if c.runtime.Epoch != epoch {
			return
		}
		c.runtime.Running = false
		if errors.Is(err, cloudstate.ErrDisabled) {
			c.cloudPaused, c.cloudPausedEpoch = true, epoch
			c.runtimeAgain = false
			c.preparation.end()
			c.runtime.Offline = false
			c.runtime.Stage = "disabled"
			c.runtime.Error = ""
			c.runtime.Events = nil
			return
		}
		if err != nil || ctx.Err() != nil {
			retryable := lifecycle.Err() == nil && transientPreparationFailure(err)
			if offline && lifecycle.Err() == nil && !c.maintenance && !(c.cloudPaused && c.cloudPausedEpoch == epoch) {
				c.runtimeRetry = retryable
				c.preparation.offline()
				c.runtime.Offline = true
				c.runtime.Stage = "offline"
				c.runtime.Error = ""
			} else {
				if retryable {
					if key := deterministicFailureKey(err); key != "" {
						if key == c.lastFailureKey {
							c.consecutiveFailures++
						} else {
							c.lastFailureKey = key
							c.consecutiveFailures = 1
						}
						if c.consecutiveFailures >= maxDeterministicFailureRetries {
							retryable = false
							log.Printf("cloud computer preparation %d: stopping automatic retries after %d consecutive deterministic failures (%s)", generation, c.consecutiveFailures, key)
						}
					} else {
						c.lastFailureKey = ""
						c.consecutiveFailures = 0
					}
					if stepKey := repeatedStepFailureKey(err); stepKey != "" {
						if stepKey == c.lastStepFailureKey {
							c.consecutiveStepFailures++
						} else {
							c.lastStepFailureKey = stepKey
							c.consecutiveStepFailures = 1
						}
						elapsed := time.Duration(0)
						if !c.preparation.started.IsZero() {
							elapsed = time.Since(c.preparation.started)
						}
						if retryable && (c.consecutiveStepFailures >= maxRepeatedStepFailureRetries || (c.consecutiveStepFailures >= 2 && elapsed >= maxRepeatedStepFailureDuration)) {
							retryable = false
							log.Printf("cloud computer preparation %d: stopping automatic retries after %d consecutive failures in %s (%s elapsed)", generation, c.consecutiveStepFailures, stepKey, elapsed.Round(time.Millisecond))
						}
					} else {
						c.lastStepFailureKey = ""
						c.consecutiveStepFailures = 0
					}
				} else {
					c.lastFailureKey = ""
					c.consecutiveFailures = 0
					c.lastStepFailureKey = ""
					c.consecutiveStepFailures = 0
				}
				c.runtimeRetry = retryable
				c.preparation.failed(err, ctx.Err(), retryable)
				c.runtime.Offline = false
				c.runtime.Stage = "failed"
				c.runtime.Error = "runtime_preparation_failed"
				if setup.HerdrUpdateRequired(err) {
					c.runtime.Error = setup.HerdrUpdateRequiredStatus
					c.runtimeAgain = false
				} else if runta.BillingRestricted(err) {
					c.runtime.Error = "billing_restricted"
				}
			}
		} else {
			c.lastFailureKey = ""
			c.consecutiveFailures = 0
			c.lastStepFailureKey = ""
			c.consecutiveStepFailures = 0
			c.runtime.Offline = false
			c.runtime.Error = ""
			c.runtime.Stage = "ready"
			c.preparation.ready()
		}
	}()
	return c.runtimeSnapshot(), nil
}

// RecordEvent updates a published runtime event in place when a lightweight
// resident-channel mutation (such as single-agent model switching) succeeds
// without running a full background preparation cycle.
func (c *Controller) RecordEvent(epoch uint64, event map[string]string) bool {
	if c == nil || event["type"] == "" {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.runtime.Epoch != epoch {
		return false
	}
	if c.runtime.Events == nil {
		c.runtime.Events = map[string]map[string]string{}
	}
	copied := make(map[string]string, len(event))
	for k, v := range event {
		copied[k] = v
	}
	c.runtime.Events[event["type"]] = copied
	return true
}

// Reconcile coalesces configuration changes that arrive during preparation.
func (c *Controller) Reconcile(ctx context.Context) (any, error) {
	c.mu.Lock()
	if c.runtime.Running {
		c.runtimeAgain = true
		c.mu.Unlock()
		return c.runtimeSnapshot(), nil
	}
	c.runtime.Stage = "retrying"
	c.mu.Unlock()
	return c.ensureRuntime(ctx, nil)
}

type runtimeEvents struct {
	mu      sync.Mutex
	pending []byte
	emit    func(map[string]string)
}

func (w *runtimeEvents) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.pending)+len(data) > 4<<20 {
		return 0, fmt.Errorf("runtime event too large")
	}
	w.pending = append(w.pending, data...)
	for {
		index := bytes.IndexByte(w.pending, '\n')
		if index < 0 {
			break
		}
		var event map[string]string
		if json.Unmarshal(w.pending[:index], &event) != nil {
			return 0, fmt.Errorf("invalid runtime event")
		}
		w.pending = w.pending[index+1:]
		w.emit(event)
	}
	return len(data), nil
}

func (c *Controller) retryRuntime(ctx context.Context, raw json.RawMessage) (any, error) {
	c.mu.Lock()
	if c.runtime.Running {
		c.mu.Unlock()
		return nil, &control.Fault{Code: "busy", Message: "Runtime preparation is already running", Retryable: true}
	}
	c.lastFailureKey = ""
	c.consecutiveFailures = 0
	c.lastStepFailureKey = ""
	c.consecutiveStepFailures = 0
	c.runtime.Stage = "retrying"
	c.mu.Unlock()
	return c.ensureRuntime(ctx, raw)
}

func BillingRestrictedMessage(dashboardURL string) string {
	base := strings.TrimRight(strings.TrimSpace(dashboardURL), "/")
	if base == "" {
		base = "https://dashboard.runta.com"
	}
	return fmt.Sprintf("Your cloud computer cannot run due to billing; choose a Runta saving plan at %s/usage?view=plans or add credits at %s/billing, then run fen runtime start", base, base)
}

func (c *Controller) dashboardURL() string {
	if c.Account == nil {
		return ""
	}
	return c.Account.DashboardURL()
}

func (c *Controller) brokerReady() bool {
	if c.Services == nil {
		return true
	}
	state, ok := c.Services().(map[string]any)
	if !ok {
		return true
	}
	ready, _ := state["broker_ready"].(bool)
	return ready
}

// EnsureStartedForLaunch auto-starts a stopped or paused cloud computer on an
// explicit user launch and waits for it to become ready.
func (c *Controller) EnsureStartedForLaunch(ctx context.Context) error {
	if c.Prepare == nil {
		return nil
	}
	state := c.runtimeSnapshot()
	if state.Stage != "unreachable" {
		return nil
	}
	if state.Error == "billing_restricted" {
		return &control.Fault{Code: "billing_restricted", Message: BillingRestrictedMessage(c.dashboardURL())}
	}
	if state.Error != "stopped" && state.Error != "paused" {
		return nil
	}
	if _, err := c.ensureRuntime(ctx, nil); err != nil {
		return err
	}
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		state = c.runtimeSnapshot()
		if !state.Running {
			switch state.Stage {
			case "ready":
				if c.brokerReady() {
					return nil
				}
			case "failed":
				if state.Preparation["status"] == "billing_restricted" {
					return &control.Fault{Code: "billing_restricted", Message: BillingRestrictedMessage(c.dashboardURL())}
				}
				return &control.Fault{Code: "runtime_unavailable", Message: "Cloud computer failed to start; run fen runtime retry", Retryable: true}
			case "disabled":
				return &control.Fault{Code: "cloud_disabled", Message: "Create a cloud computer to continue"}
			case "offline":
				return &control.Fault{Code: "runtime_unavailable", Message: "Offline; waiting for network", Retryable: true}
			case "unreachable":
				return &control.Fault{Code: "runtime_unavailable", Message: "Cloud computer is still unreachable", Retryable: true}
			case "idle":
				return &control.Fault{Code: "login_required", Message: "Sign in before preparing a runtime"}
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// Start restores runtime services after daemon startup or a successful device
// login. A GUI connection is not part of this lifecycle.
func (c *Controller) Start(ctx context.Context) {
	if c.Connectivity != nil {
		c.Connectivity.Start(ctx)
	}
	c.mu.Lock()
	wake := c.wakeChannelLocked()
	c.mu.Unlock()
	go func() {
		var lastEpoch uint64
		wasOnline := false
		retryDelay := 2 * time.Second
		failureDelay := 2 * time.Second
		for ctx.Err() == nil {
			changed := c.Account.Changes()
			var netChanged <-chan struct{}
			online := true
			if c.Connectivity != nil {
				netChanged = c.Connectivity.Changes()
				online = c.Connectivity.Online()
			}
			account := c.Account.Snapshot()
			var retryTimer <-chan time.Time
			var stopTimer func() bool
			if !account.Active() {
				lastEpoch = account.Epoch
				wasOnline = online
				retryDelay = 2 * time.Second
				failureDelay = 2 * time.Second
			} else if c.Prepare != nil {
				epochChanged := account.Epoch != lastEpoch
				lastEpoch = account.Epoch
				if !online {
					wasOnline = false
					retryDelay = 2 * time.Second
					c.cancelInFlightOffline(account.Epoch)
					_, _ = c.ensureRuntime(ctx, nil)
				} else {
					reconnected := !wasOnline
					wasOnline = true
					if reconnected || epochChanged {
						retryDelay = 2 * time.Second
						failureDelay = 2 * time.Second
						c.mu.Lock()
						c.lastFailureKey = ""
						c.consecutiveFailures = 0
						c.lastStepFailureKey = ""
						c.consecutiveStepFailures = 0
						c.mu.Unlock()
					}
					c.mu.Lock()
					needsReconcile := c.runtime.Epoch == account.Epoch && c.runtimeAgain && !c.runtime.Running
					retryFailure := c.runtime.Epoch == account.Epoch && c.runtimeRetry
					if needsReconcile {
						c.runtimeAgain = false
						c.runtime.Stage = "retrying"
					}
					c.mu.Unlock()
					state := c.runtimeSnapshot()
					if needsReconcile || state.Stage == "idle" || state.Stage == "retrying" || (state.Stage == "offline" && (reconnected || epochChanged)) {
						_, _ = c.ensureRuntime(ctx, nil)
						state = c.runtimeSnapshot()
					}
					if state.Stage == "offline" && !state.Running {
						timer := time.NewTimer(retryDelay)
						retryTimer = timer.C
						stopTimer = timer.Stop
						retryDelay = min(retryDelay*2, 5*time.Second)
					} else if state.Stage == "failed" && retryFailure && !state.Running {
						// Failures back off further than offline polling: each
						// attempt may call the Runta API, which can be what is down.
						timer := time.NewTimer(failureDelay)
						retryTimer = timer.C
						stopTimer = timer.Stop
						failureDelay = min(failureDelay*2, maxFailureRetryDelay)
					} else if state.Stage == "ready" {
						retryDelay = 2 * time.Second
						failureDelay = 2 * time.Second
					}
				}
			}
			triggeredByTimer := false
			select {
			case <-ctx.Done():
				if stopTimer != nil {
					stopTimer()
				}
				return
			case <-changed:
			case <-netChanged:
			case <-wake:
			case <-retryTimer:
				triggeredByTimer = true
			}
			if stopTimer != nil {
				stopTimer()
			}
			if triggeredByTimer && (c.Connectivity == nil || c.Connectivity.Online()) && c.Account.Snapshot().Active() && c.Prepare != nil {
				_, _ = c.ensureRuntime(ctx, nil)
			}
		}
	}()
}

// maxFailureRetryDelay caps the backoff between automatic retries of a
// failed preparation.
const maxFailureRetryDelay = time.Minute

// maxDeterministicFailureRetries caps consecutive automatic retries when the
// same deterministic setup failure repeats, so the UI surfaces the failing
// step and a Retry button instead of looping every minute forever (FEN-702,
// FEN-1292).
const maxDeterministicFailureRetries = 3

// maxRepeatedStepFailureRetries caps consecutive automatic retries when the
// same preparation step (or an unwrapped stepless failure while online) keeps
// failing with the same error kind (including network or timeout errors while
// online), so preparation emits a terminal operation_finished and surfaces an
// actionable failure and Retry button instead of looping indefinitely
// (FEN-1292, FEN-1374).
const maxRepeatedStepFailureRetries = 3

// maxRepeatedStepFailureDuration caps cumulative wall-clock time spent
// automatically retrying the same failing step after at least two passes.
const maxRepeatedStepFailureDuration = 5 * time.Minute

func repeatedStepFailureKey(err error) string {
	if err == nil || errors.Is(err, context.Canceled) {
		return ""
	}
	step := "unknown"
	var stepErr *setup.StepError
	if errors.As(err, &stepErr) && stepErr.Step != "" {
		step = stepErr.Step
	}
	return fmt.Sprintf("%s:%s", step, telemetry.ErrorKind(err))
}

func deterministicFailureKey(err error) string {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return ""
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return ""
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return ""
	}
	var api *runta.APIError
	if errors.As(err, &api) {
		return ""
	}
	var stepErr *setup.StepError
	step := ""
	if errors.As(err, &stepErr) {
		step = stepErr.Step
	}
	if code, ok := commandstream.RemoteExitStatus(err); ok {
		return fmt.Sprintf("%s:exit:%d", step, code)
	}
	if step != "" {
		return fmt.Sprintf("%s:%s", step, setup.SanitizeFailureText(err.Error(), 120))
	}
	return ""
}

// A failed preparation is retried automatically unless only the user can fix
// it (FEN-97). Preparation is finite and idempotent, and a manual Retry runs
// exactly the same steps, so whatever a Retry click would cure (a dropped SSH
// or terminal channel, a Runta 5xx, a timeout, an upload cut short) is retried
// without the click. What stays failed: out of credits (top up first),
// rejected credentials or permissions, requests Runta refuses as invalid, and
// a host key that no longer matches. Session launches are never replayed by
// this loop.
func transientPreparationFailure(err error) bool {
	if setup.HerdrUpdateRequired(err) {
		return false
	}
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, cloudstate.ErrDisabled) {
		return false
	}
	if runta.BillingRestricted(err) {
		return false
	}
	var api *runta.APIError
	if errors.As(err, &api) && api.Status >= 400 && api.Status < 500 {
		switch api.Status {
		case http.StatusRequestTimeout, http.StatusTooEarly, http.StatusTooManyRequests:
			return true
		}
		return false
	}
	var keyMismatch *knownhosts.KeyError
	var revoked *knownhosts.RevokedError
	if errors.As(err, &keyMismatch) || errors.As(err, &revoked) {
		return false
	}
	for _, permanent := range []error{account.ErrRuntaAccountRequired, account.ErrSelfHostedPaired, byoc.ErrIdentityMismatch, byoc.ErrNotPaired} {
		if errors.Is(err, permanent) {
			return false
		}
	}
	return true
}

func (c *Controller) cancelInFlightOffline(epoch uint64) {
	c.mu.Lock()
	var cancel context.CancelFunc
	if c.runtime.Epoch == epoch && c.runtime.Running {
		cancel = c.runtimeCancel
		c.runtimeOfflineCancel = true
	}
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// QuiescePreparation cancels and drains the current preparation before any
// destructive runtime action. Account credentials remain available for retry.
func (c *Controller) QuiescePreparation(ctx context.Context) error {
	c.mu.Lock()
	c.maintenance = true
	c.runtimeAgain = false
	cancel, done := c.runtimeCancel, c.runtimeDone
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (c *Controller) QuiesceForUninstall(ctx context.Context) error {
	for !c.authActions.TryLock() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
	defer c.authActions.Unlock()
	if err := c.Account.CancelAuthorizationForUninstall(ctx); err != nil {
		return err
	}
	return c.QuiescePreparation(ctx)
}

// QuiesceCloud pauses only the confirmed account's cloud lifecycle. It leaves
// local login and settings available, unlike the global uninstall barrier.
func (c *Controller) QuiesceCloud(ctx context.Context, epoch uint64, runtimeID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_, _, current, ok := c.Account.Session()
	if !ok || current != epoch {
		return fmt.Errorf("cloud account changed")
	}
	c.mu.Lock()
	if c.maintenance {
		c.mu.Unlock()
		return fmt.Errorf("uninstall is in progress")
	}
	if runtimeID == "" || (c.runtime.Epoch == epoch && c.runtime.RuntimeID != "" && c.runtime.RuntimeID != runtimeID) {
		c.mu.Unlock()
		return fmt.Errorf("cloud runtime changed")
	}
	if c.runtime.Running && c.runtime.Epoch != epoch {
		c.mu.Unlock()
		return fmt.Errorf("cloud account changed")
	}
	c.cloudPaused, c.cloudPausedEpoch = true, epoch
	c.runtimeAgain = false
	cancel, done := c.runtimeCancel, c.runtimeDone
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	_, _, current, ok = c.Account.Session()
	if !ok || current != epoch {
		return fmt.Errorf("cloud account changed")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.runtime.Epoch == epoch {
		c.runtime.Running = false
		c.runtime.Stage = "disabled"
		c.runtime.Error = ""
		c.runtime.Events = nil
	}
	return nil
}

// ReplaceDeletedRuntime recovers from a cloud computer deleted outside Fennec
// (for example in the Runta console). Unlike QuiesceCloud it records no deletion
// and does not pause the lifecycle: it stops preparation, lets teardown release
// the services still bound to the deleted runtime, then prepares again so
// EnsureShared creates a replacement. A deletion made through Fennec pauses the
// cloud (cloudPaused) and is never replaced here.
func (c *Controller) ReplaceDeletedRuntime(ctx context.Context, epoch uint64, runtimeID string, teardown func(context.Context) error) error {
	_, _, current, ok := c.Account.Session()
	if !ok || current != epoch {
		return fmt.Errorf("cloud account changed")
	}
	c.mu.Lock()
	if c.maintenance || c.replacing || (c.cloudPaused && c.cloudPausedEpoch == epoch) {
		c.mu.Unlock()
		return fmt.Errorf("cloud lifecycle is busy")
	}
	if runtimeID == "" || c.runtime.Epoch != epoch || (c.runtime.RuntimeID != "" && c.runtime.RuntimeID != runtimeID) {
		c.mu.Unlock()
		return fmt.Errorf("cloud runtime changed")
	}
	c.replacing = true
	c.runtimeAgain = false
	cancel, done := c.runtimeCancel, c.runtimeDone
	c.mu.Unlock()
	finish := func(err error) error {
		c.mu.Lock()
		c.replacing = false
		if err == nil && c.runtime.Epoch == epoch && !c.runtime.Running {
			// Drop the deleted computer's ID and events; "retrying" makes the
			// next ensureRuntime prepare instead of reporting a stale "ready".
			c.runtime = RuntimeState{Epoch: epoch, Generation: c.runtimeGeneration, Stage: "retrying", Events: map[string]map[string]string{}}
		}
		c.notifyRuntimeWakeLocked()
		c.mu.Unlock()
		return err
	}
	if cancel != nil {
		cancel()
	}
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			return finish(ctx.Err())
		}
	}
	if err := finish(teardown(ctx)); err != nil {
		return err
	}
	_, err := c.ensureRuntime(ctx, nil)
	return err
}

// SwitchRuntime stops any active preparation, tears down local services bound
// to the previous cloud computer, and triggers preparation of the newly
// selected cloud computer.
func (c *Controller) SwitchRuntime(ctx context.Context, epoch uint64, teardown func(context.Context) error) error {
	_, _, current, ok := c.Account.Session()
	if !ok || current != epoch {
		return fmt.Errorf("cloud account changed")
	}
	c.mu.Lock()
	if c.maintenance || c.replacing {
		c.mu.Unlock()
		return fmt.Errorf("cloud lifecycle is busy")
	}
	c.replacing = true
	c.runtimeAgain = false
	if c.cloudPaused && c.cloudPausedEpoch == epoch {
		c.cloudPaused = false
	}
	cancel, done := c.runtimeCancel, c.runtimeDone
	c.mu.Unlock()
	finish := func(err error) error {
		c.mu.Lock()
		c.replacing = false
		if err == nil && c.runtime.Epoch == epoch && !c.runtime.Running {
			c.runtime = RuntimeState{Epoch: epoch, Generation: c.runtimeGeneration, Stage: "retrying", Events: map[string]map[string]string{}}
		}
		c.notifyRuntimeWakeLocked()
		c.mu.Unlock()
		return err
	}
	if cancel != nil {
		cancel()
	}
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			return finish(ctx.Err())
		}
	}
	if teardown != nil {
		if err := finish(teardown(ctx)); err != nil {
			return err
		}
	} else {
		_ = finish(nil)
	}
	_, err := c.ensureRuntime(ctx, nil)
	return err
}

// ResumeCloud is used only after explicit create-again authorization. It does
// not itself provision a machine or erase a persisted deletion record.
func (c *Controller) ResumeCloud(epoch uint64) error {
	_, _, current, ok := c.Account.Session()
	if !ok || current != epoch {
		return fmt.Errorf("cloud account changed")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.maintenance || c.runtime.Running {
		return fmt.Errorf("cloud lifecycle is busy")
	}
	c.cloudPaused = false
	c.runtime = RuntimeState{Epoch: epoch, Generation: c.runtimeGeneration, Stage: "idle"}
	return nil
}

// logPreparationResult records why a preparation ended. The UI shows only a
// generic "could not create the cloud computer"; this line is what a
// support request needs (THI-145).
func logPreparationResult(generation uint64, elapsed time.Duration, err, ctxErr error) {
	elapsed = elapsed.Round(time.Millisecond)
	if err == nil && ctxErr == nil {
		log.Printf("cloud computer preparation %d ready after %s", generation, elapsed)
		return
	}
	if err == nil {
		err = ctxErr
	}
	detail := ""
	var api *runta.APIError
	if errors.As(err, &api) {
		detail = fmt.Sprintf(" [runta status=%d code=%q]", api.Status, api.Code)
	}
	log.Printf("cloud computer preparation %d failed after %s: %v%s", generation, elapsed, err, detail)
}
