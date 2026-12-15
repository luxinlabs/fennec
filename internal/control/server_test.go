package control

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func testServer(t *testing.T, handlers map[string]Handler) string {
	t.Helper()
	// Keep Unix socket paths under Darwin's 104-byte limit.
	dir, err := os.MkdirTemp("/tmp", "fen-control-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "control.sock")
	ctx, cancel := context.WithCancel(context.Background())
	ready, done := make(chan struct{}), make(chan error, 1)
	go func() { done <- Serve(ctx, path, handlers, func() { close(ready) }) }()
	select {
	case <-ready:
	case err := <-done:
		cancel()
		t.Fatal(err)
	case <-time.After(time.Second * 5):
		cancel()
		t.Fatal("server did not start")
	}
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(time.Second * 5):
			t.Error("server failed to stop")
		}
	})
	return path
}

func TestIndependentClientsShareControlState(t *testing.T) {
	var value atomic.Int64
	path := testServer(t, map[string]Handler{
		"increment": func(context.Context, json.RawMessage) (any, error) { return value.Add(1), nil },
		"read":      func(context.Context, json.RawMessage) (any, error) { return value.Load(), nil },
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*3)
	defer cancel()
	var got int64
	if err := (Client{path}).Call(ctx, "increment", nil, &got); err != nil || got != 1 {
		t.Fatalf("increment: %d %v", got, err)
	}
	if err := (Client{path}).Call(ctx, "read", nil, &got); err != nil || got != 1 {
		t.Fatalf("read: %d %v", got, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatal(info.Mode())
	}
	if err := Serve(ctx, path, nil, nil); err == nil {
		t.Fatal("second daemon accepted")
	}
}

func TestControlFaultsDoNotLeakInternalErrors(t *testing.T) {
	path := testServer(t, map[string]Handler{
		"broken": func(context.Context, json.RawMessage) (any, error) { return nil, errors.New("secret-token") },
		"denied": func(context.Context, json.RawMessage) (any, error) {
			return nil, &Fault{Code: "denied", Message: "denied"}
		},
	})
	for method, code := range map[string]string{"broken": "internal", "denied": "denied", "missing": "method_not_found"} {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		err := (Client{path}).Call(ctx, method, nil, nil)
		cancel()
		var fault *Fault
		if !errors.As(err, &fault) || fault.Code != code {
			t.Fatalf("%s: %v", method, err)
		}
		if fault.Message == "secret-token" {
			t.Fatal("leaked secret")
		}
	}
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(time.Second))
	json.NewEncoder(conn).Encode(Request{Version: Version + 1, ID: "test", Method: "broken"})
	var result Response
	if err := json.NewDecoder(conn).Decode(&result); err != nil {
		t.Fatal(err)
	}
	if result.Error == nil || result.Error.Code != "version_mismatch" {
		t.Fatalf("%+v", result)
	}
}

func TestClientCancellationDoesNotReplayMutation(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	var calls atomic.Int64
	path := testServer(t, map[string]Handler{"mutate": func(ctx context.Context, _ json.RawMessage) (any, error) {
		calls.Add(1)
		close(entered)
		select {
		case <-release:
		case <-ctx.Done():
		}
		return nil, nil
	}})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- (Client{path}).Call(ctx, "mutate", nil, nil) }()
	<-entered
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected canceled call")
		}
	case <-time.After(time.Second):
		t.Fatal("call did not cancel")
	}
	if calls.Load() != 1 {
		t.Fatal("mutation repeated")
	}
}

func TestHookClientDisconnectCancelsPermissionOrExecution(t *testing.T) {
	started, canceled := make(chan struct{}), make(chan struct{})
	path := testServer(t, map[string]Handler{"hooks.execute": func(ctx context.Context, _ json.RawMessage) (any, error) {
		close(started)
		<-ctx.Done()
		close(canceled)
		return nil, ctx.Err()
	}})
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	if err = json.NewEncoder(conn).Encode(Request{Version: Version, ID: "hook-disconnect", Method: "hooks.execute"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("handler not started")
	}
	conn.Close()
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("disconnected hook still executing")
	}
}

func TestBoardCallsFollowTheRequestedTimeout(t *testing.T) {
	budgets := make(chan time.Duration, 1)
	handler := func(ctx context.Context, _ json.RawMessage) (any, error) {
		deadline, ok := ctx.Deadline()
		if !ok {
			t.Error("handler has no deadline")
		}
		budgets <- time.Until(deadline)
		return "ok", nil
	}
	socket := testServer(t, map[string]Handler{"board.call": handler, "board.local.call": handler, "board.agent.call": handler, "other.call": handler})
	for _, test := range []struct {
		method string
		params any
		want   time.Duration
	}{
		{"board.call", map[string]any{"timeout_ms": 90000}, 90 * time.Second},
		{"board.local.call", map[string]any{"timeout_ms": 5000}, 5 * time.Second},
		{"board.agent.call", map[string]any{"timeout_ms": 90000}, 90 * time.Second},
		{"board.call", map[string]any{"timeout_ms": int64(1) << 40}, BoardMaxTimeout},
		{"board.call", map[string]any{}, BoardDefaultTimeout},
		{"board.call", map[string]any{"timeout_ms": 0}, BoardDefaultTimeout},
		{"board.call", map[string]any{"timeout_ms": -5}, BoardDefaultTimeout},
		{"board.call", nil, BoardDefaultTimeout},
		{"other.call", map[string]any{"timeout_ms": 90000}, 30 * time.Second},
	} {
		if err := (Client{Socket: socket}).Call(context.Background(), test.method, test.params, nil); err != nil {
			t.Fatal(err)
		}
		if got := <-budgets; got > test.want || got < test.want-5*time.Second {
			t.Errorf("%s %v: handler budget %s, want about %s", test.method, test.params, got, test.want)
		}
	}
}

func TestClientCallReturnsContextErrorOnDeadline(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	path := testServer(t, map[string]Handler{
		"slow": func(context.Context, json.RawMessage) (any, error) { <-release; return nil, nil },
		"denied": func(context.Context, json.RawMessage) (any, error) {
			return nil, &Fault{Code: "denied", Message: "denied"}
		},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := (Client{Socket: path}).Call(ctx, "slow", nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("slow call: got %v, want DeadlineExceeded", err)
	}
	faultCtx, faultCancel := context.WithTimeout(context.Background(), time.Second)
	defer faultCancel()
	var fault *Fault
	if err := (Client{Socket: path}).Call(faultCtx, "denied", nil, nil); !errors.As(err, &fault) || fault.Code != "denied" {
		t.Fatalf("normal fault: got %v, want denied fault", err)
	}
}
