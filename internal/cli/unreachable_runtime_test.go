package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fennec/internal/account"
	"fennec/internal/control"
	"fennec/internal/controlplane"
	"fennec/internal/runta"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestUnreachableStatusChecksOncePerOutage(t *testing.T) {
	now := time.Now()
	var calls atomic.Int32
	ch := &terminalChannel{
		downSince:        now.Add(-unreachableAfter),
		err:              errors.New("connection refused"),
		connectionFailed: true,
		checkStatus:      func(context.Context) string { calls.Add(1); return "stopped" },
	}
	if got := ch.unreachableStatus(context.Background(), now); got != "stopped" {
		t.Fatalf("got %q", got)
	}
	if got := ch.unreachableStatus(context.Background(), now.Add(time.Second)); got != "stopped" || calls.Load() != 1 {
		t.Fatalf("expected 1 cached check, got %q calls=%d", got, calls.Load())
	}
	ch.downSince, ch.statusChecked, ch.statusCheckedAt, ch.unreachableCause = now.Add(-unreachableAfter/2), false, time.Time{}, ""
	if got := ch.unreachableStatus(context.Background(), now); got != "" || calls.Load() != 1 {
		t.Fatalf("checked before unreachable threshold: %q calls=%d", got, calls.Load())
	}
}

func TestUnreachableStatusRechecksBillingRestrictedAfterInterval(t *testing.T) {
	now := time.Now()
	var calls atomic.Int32
	ch := &terminalChannel{
		downSince:        now.Add(-unreachableAfter),
		err:              errors.New("connection refused"),
		connectionFailed: true,
		checkStatus: func(context.Context) string {
			if calls.Add(1) == 1 {
				return "billing_restricted"
			}
			return "stopped"
		},
	}
	if got := ch.unreachableStatus(context.Background(), now); got != "billing_restricted" || calls.Load() != 1 {
		t.Fatalf("first check: got %q calls=%d", got, calls.Load())
	}
	if got := ch.unreachableStatus(context.Background(), now.Add(billingRecheckInterval/2)); got != "billing_restricted" || calls.Load() != 1 {
		t.Fatalf("cached billing check: got %q calls=%d", got, calls.Load())
	}
	if got := ch.unreachableStatus(context.Background(), now.Add(billingRecheckInterval)); got != "stopped" || calls.Load() != 2 {
		t.Fatalf("recheck after interval: got %q calls=%d", got, calls.Load())
	}
	// Once no longer billing_restricted, it stays cached for the rest of the outage.
	if got := ch.unreachableStatus(context.Background(), now.Add(2*billingRecheckInterval)); got != "stopped" || calls.Load() != 2 {
		t.Fatalf("stopped cause should stay cached: got %q calls=%d", got, calls.Load())
	}
}

func TestWaitForAgentBrokerAutoStartsStoppedAndBillingFailed(t *testing.T) {
	home := shortTempDir(t, "fen-wait-agent-")
	t.Setenv("HOME", home)
	t.Setenv("FENNEC_NO_AUTOSTART", "1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	stage := "unreachable"
	rtErr := "stopped"
	prepStatus := ""
	brokerReady := false
	var ensureCalls atomic.Int32

	handlers := map[string]control.Handler{
		"daemon.ping": func(context.Context, json.RawMessage) (any, error) { return map[string]any{"ok": true}, nil },
		"state.get": func(context.Context, json.RawMessage) (any, error) {
			mu.Lock()
			defer mu.Unlock()
			return map[string]any{
				"account": map[string]any{"status": "authorized"},
				"runtime": map[string]any{
					"stage":       stage,
					"error":       rtErr,
					"preparation": map[string]string{"status": prepStatus},
				},
				"services": map[string]any{
					"broker_ready": brokerReady,
					"active":       []string{"claude"},
				},
			}, nil
		},
		"runtime.ensure": func(context.Context, json.RawMessage) (any, error) {
			ensureCalls.Add(1)
			mu.Lock()
			stage = "ready"
			rtErr = ""
			prepStatus = ""
			brokerReady = true
			mu.Unlock()
			return map[string]any{"stage": "preparing"}, nil
		},
	}
	socket, err := controlSocket()
	if err != nil {
		t.Fatal(err)
	}
	ready, done := make(chan struct{}), make(chan error, 1)
	go func() { done <- control.Serve(ctx, socket, handlers, func() { close(ready) }) }()
	<-ready

	// Agent launch auto-starts a stopped unreachable runtime.
	if err := waitForAgentBroker(ctx, "claude"); err != nil {
		t.Fatalf("stopped auto-start failed: %v", err)
	}
	if ensureCalls.Load() != 1 {
		t.Fatalf("expected 1 runtime.ensure call, got %d", ensureCalls.Load())
	}

	// Non-agent waitForBroker (fen attach) does not auto-start a stopped runtime.
	mu.Lock()
	stage, rtErr, brokerReady = "unreachable", "stopped", false
	mu.Unlock()
	if err := waitForBroker(ctx); err == nil || !strings.Contains(err.Error(), "stopped") {
		t.Fatalf("waitForBroker on stopped: got %v", err)
	}
	if ensureCalls.Load() != 1 {
		t.Fatalf("waitForBroker should not auto-start, calls=%d", ensureCalls.Load())
	}

	// Agent launch retries once after a prior billing_restricted preparation failure.
	mu.Lock()
	stage, rtErr, prepStatus, brokerReady = "failed", "", "billing_restricted", false
	mu.Unlock()
	if err := waitForAgentBroker(ctx, "claude"); err != nil {
		t.Fatalf("billing_restricted recovery failed: %v", err)
	}
	if ensureCalls.Load() != 2 {
		t.Fatalf("expected 2 runtime.ensure calls, got %d", ensureCalls.Load())
	}

	cancel()
	<-done
}

func TestWaitForAgentBrokerExplainsProviderConsent(t *testing.T) {
	t.Setenv("HOME", shortTempDir(t, "fen-consent-"))
	t.Setenv("FENNEC_NO_AUTOSTART", "1")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	handlers := map[string]control.Handler{
		"daemon.ping": func(context.Context, json.RawMessage) (any, error) {
			return map[string]any{"ok": true}, nil
		},
		"state.get": func(context.Context, json.RawMessage) (any, error) {
			return map[string]any{
				"account": map[string]any{"status": "authorized"},
				"runtime": map[string]any{
					"stage": "ready",
					"events": map[string]any{"route_results": map[string]string{
						"results": `[{"agent":"codex","model":"codex/gpt-6.3-astra","status":"consent_required"}]`,
					}},
				},
				"services": map[string]any{
					"broker_ready": true,
					"selected":     []string{"agy", "codex"},
					"active":       []string{"agy"},
				},
			}, nil
		},
	}
	socket, err := controlSocket()
	if err != nil {
		t.Fatal(err)
	}
	ready, done := make(chan struct{}), make(chan error, 1)
	go func() { done <- control.Serve(ctx, socket, handlers, func() { close(ready) }) }()
	<-ready
	defer func() { cancel(); <-done }()
	err = waitForAgentBroker(ctx, "codex")
	if err == nil || !strings.Contains(err.Error(), "provider access needs confirmation") || !strings.Contains(err.Error(), "confirm Run in cloud") {
		t.Fatalf("consent refusal lost its recovery instruction: %v", err)
	}
	if err := waitForAgentBroker(ctx, "agy"); err != nil {
		t.Fatalf("another configured agent was blocked: %v", err)
	}
}

func TestClassifyAndMessageEveryUnreachableState(t *testing.T) {
	home := t.TempDir()
	cases := []struct {
		name      string
		rt        runta.Runtime
		err       error
		billing   map[string]any
		wantCause string
		wantMsg   []string
	}{
		{"stopped", runta.Runtime{Status: "stopped"}, nil, nil, "stopped", []string{"stopped", "fen runtime start"}},
		{"paused", runta.Runtime{Status: "paused"}, nil, nil, "paused", []string{"paused", "fen runtime start"}},
		{"deleted", runta.Runtime{Status: "deleted"}, nil, nil, "deleted", []string{"deleted", "recreated"}},
		{"deleted_404", runta.Runtime{}, &runta.APIError{Status: http.StatusNotFound, Code: "not_found"}, nil, "deleted", []string{"deleted", "recreated"}},
		{"failed", runta.Runtime{Status: "failed"}, nil, nil, "failed", []string{"failed", "fen runtime retry"}},
		{"billing_402", runta.Runtime{}, &runta.APIError{Status: http.StatusPaymentRequired, Code: "balance_exhausted"}, nil, "billing_restricted", []string{"choose a Runta saving plan at", "/usage?view=plans", "/billing", "fen runtime start"}},
		{"billing_code", runta.Runtime{Status: "stopped", ErrorCode: "billing_restricted"}, nil, nil, "billing_restricted", []string{"choose a Runta saving plan at", "/usage?view=plans", "/billing"}},
		{"billing_snapshot", runta.Runtime{Status: "stopped"}, nil, map[string]any{"access_state": "restricted", "billing_notice": "exhausted"}, "billing_restricted", []string{"choose a Runta saving plan at", "/usage?view=plans", "/billing"}},
		{"network_503", runta.Runtime{}, &runta.APIError{Status: http.StatusServiceUnavailable}, nil, "", []string{"Fennec can't reach your cloud computer right now; it reconnects automatically, so try again shortly"}},
		{"network_running", runta.Runtime{Status: "running"}, nil, nil, "", []string{"Fennec can't reach your cloud computer right now; it reconnects automatically, so try again shortly"}},
	}
	for _, tc := range cases {
		var getBilling func(context.Context) (map[string]any, error)
		if tc.billing != nil {
			getBilling = func(context.Context) (map[string]any, error) { return tc.billing, nil }
		}
		if cause := diagnoseUnreachable(context.Background(), tc.rt, tc.err, getBilling); cause != tc.wantCause {
			t.Fatalf("%s: got cause %q, want %q", tc.name, cause, tc.wantCause)
		} else {
			msg := unreachableRuntimeMessage(cause, home)
			if cause == "billing_restricted" && strings.Contains(msg, "Fennec > Account") {
				t.Fatalf("%s: message %q still points to in-app Account plan UI", tc.name, msg)
			}
			for _, sub := range tc.wantMsg {
				if !strings.Contains(msg, sub) {
					t.Fatalf("%s: message %q missing %q", tc.name, msg, sub)
				}
			}
		}
	}
}

func TestFenRuntimeStartAliasAndDeadChannelRecovery(t *testing.T) {
	home := shortTempDir(t, "fen-rt-start-")
	t.Setenv("HOME", home)
	t.Setenv("FENNEC_NO_AUTOSTART", "1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var retryCalled atomic.Bool
	handlers := map[string]control.Handler{
		"daemon.ping": func(context.Context, json.RawMessage) (any, error) { return map[string]any{"ok": true}, nil },
		"runtime.retry": func(context.Context, json.RawMessage) (any, error) {
			retryCalled.Store(true)
			return map[string]any{"stage": "retrying"}, nil
		},
	}
	socket, err := controlSocket()
	if err != nil {
		t.Fatal(err)
	}
	ready, done := make(chan struct{}), make(chan error, 1)
	go func() { done <- control.Serve(ctx, socket, handlers, func() { close(ready) }) }()
	<-ready

	var out bytes.Buffer
	if handled, err := fenControlCommand([]string{"runtime", "start"}, &out); !handled || err != nil || !retryCalled.Load() {
		t.Fatalf("fen runtime start: handled=%v err=%v retryCalled=%v", handled, err, retryCalled.Load())
	}
	if handled, err := fenControlCommand([]string{"runtime", "unknown"}, &out); !handled || err == nil || !strings.Contains(err.Error(), "start") {
		t.Fatalf("expected usage error mentioning start, got handled=%v err=%v", handled, err)
	}

	dead := &terminalChannel{err: errors.New("connection refused"), connectionFailed: true}
	svcCtx, svcCancel := context.WithCancel(context.Background())
	services := &daemonServices{ctx: svcCtx, cancel: svcCancel, epoch: 1, user: "owner", channel: dead}
	services.config.RuntimeID = "rt-1"
	if !dead.needsRecovery() || services.quiesceCloud(context.Background(), "owner", "rt-1", 1) != nil || services.channel != nil {
		t.Fatal("dead channel recovery failed")
	}
	cancel()
	<-done
}

func TestBoardSessionCreateAndStartAutoStart(t *testing.T) {
	home := shortTempDir(t, "fen-board-start-")
	t.Setenv("HOME", home)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	manager := account.New(ctx, serviceCredentials{}, "")
	if err := manager.Restore(ctx); err != nil {
		t.Fatal(err)
	}
	var prepares atomic.Int32
	link := &fakeRuntimeLink{conn: "ready"}
	c := &controlplane.Controller{
		Account: manager,
		Prepare: func(_ context.Context, _ account.Principal, w io.Writer) error {
			if prepares.Add(1) > 1 {
				link.set("ready", "")
			}
			_, _ = io.WriteString(w, `{"type":"runtime_progress","runtime_id":"rt-1","stage":"agents_installed","status":"ready"}`+"\n")
			return nil
		},
		CloudConnection:  link.connection,
		UnreachableCause: link.unreachableCause,
		Services:         func() any { return map[string]any{"broker_ready": true} },
		Additional:       map[string]control.Handler{},
	}
	installBoard(ctx, &daemonServices{home: home, account: manager}, c)
	h := c.Handlers()
	_, _ = h["runtime.ensure"](ctx, nil)
	for deadline := time.Now().Add(3 * time.Second); c.RuntimeStatus().Stage != "ready"; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("runtime not ready: %+v", c.RuntimeStatus())
		}
	}

	raw, _ := json.Marshal(map[string]any{"method": "POST", "path": "/v1/projects/p1/requests", "body": `{}`})
	link.set("unreachable", "stopped")
	callCtx, cancelCall := context.WithTimeout(ctx, 200*time.Millisecond)
	_, _ = h["board.call"](callCtx, raw)
	cancelCall()
	if prepares.Load() != 2 {
		t.Fatalf("board.call session create did not auto-start (prepares=%d)", prepares.Load())
	}

	startRaw, _ := json.Marshal(map[string]any{"project": "p1", "agent": "claude", "message": "hi"})
	link.set("unreachable", "paused")
	callCtx, cancelCall = context.WithTimeout(ctx, 200*time.Millisecond)
	_, _ = h["sessions.start"](callCtx, startRaw)
	cancelCall()
	if prepares.Load() != 3 {
		t.Fatalf("sessions.start did not auto-start (prepares=%d)", prepares.Load())
	}

	link.set("unreachable", "billing_restricted")
	var fault *control.Fault
	if _, err := h["board.call"](ctx, raw); !errors.As(err, &fault) || fault.Code != "billing_restricted" || strings.Contains(fault.Message, "Fennec > Account") || !strings.Contains(fault.Message, "/usage?view=plans") || !strings.Contains(fault.Message, "/billing") {
		t.Fatalf("expected billing_restricted fault, got %v", err)
	}
}

// fakeRuntimeLink is the cloud connection a test reports. Preparation runs on
// its own goroutine and sets it back to ready while the test changes it, so it
// sits behind a lock (FEN-1251: go test -race).
type fakeRuntimeLink struct {
	mu          sync.Mutex
	conn, cause string
}

func (l *fakeRuntimeLink) set(conn, cause string) {
	l.mu.Lock()
	l.conn, l.cause = conn, cause
	l.mu.Unlock()
}

func (l *fakeRuntimeLink) connection(uint64) string { l.mu.Lock(); defer l.mu.Unlock(); return l.conn }

func (l *fakeRuntimeLink) unreachableCause(uint64) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cause
}
