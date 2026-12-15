package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync/atomic"
	"testing"
	"time"

	"fennec/internal/account"
	"fennec/internal/cloudops"
	"fennec/internal/control"
	"fennec/internal/terminalstream"
)

// `fen model cursor` once printed only "control operation failed": the cloud
// computer's plain error became the daemon's generic fallback.
func TestModelFailureReachesThePersonReadable(t *testing.T) {
	cause := errors.New("operation not confirmed; inspect before retrying: native model settings unavailable for this agent")
	var fault *control.Fault
	if err := modelFault(context.Background(), cause); !errors.As(err, &fault) || fault.Message != cause.Error() {
		t.Fatalf("%v", err)
	}
	fault = nil
	deadlineCtx, deadlineCancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer deadlineCancel()
	if err := modelFault(deadlineCtx, context.DeadlineExceeded); !errors.As(err, &fault) || fault.Code != "timeout" || !fault.Retryable || fault.Message == "" || fault.Message == "control operation failed" {
		t.Fatalf("deadline fault = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := modelFault(ctx, context.Canceled); errors.As(err, &fault) {
		t.Fatal("a cancelled request became a fault")
	}
}

func TestNativeModelOperationSuccessAndTimeout(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	manager := account.New(ctx, serviceCredentials{}, "")
	if err := manager.Restore(ctx); err != nil {
		t.Fatal(err)
	}
	lifecycle, _, epoch, _ := manager.Session()

	const want = `{"agent":"cursor","model":"","models":[{"id":"auto","name":"Auto","provider":"cursor"}]}`
	var hang atomic.Bool
	toCloud, fromMac := io.Pipe()
	toMac, fromCloud := io.Pipe()
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = terminalstream.ServeWithOperations(ctx, toCloud, fromCloud, nil, nil, nil, func(opCtx context.Context, _ cloudops.Operation) (json.RawMessage, error) {
			if hang.Load() {
				<-opCtx.Done()
				return nil, opCtx.Err()
			}
			return json.RawMessage(want), nil
		})
	}()
	transport := terminalstream.StartPipes(fromMac, toMac)
	t.Cleanup(func() {
		cancel()
		transport.Close()
		_ = fromMac.Close()
		_ = toCloud.Close()
		_ = fromCloud.Close()
		_ = toMac.Close()
		<-served
	})
	if err := transport.Ready(ctx); err != nil {
		t.Fatal(err)
	}

	s := newDaemonServices(t.TempDir(), manager)
	s.ctx, s.epoch, s.user = lifecycle, epoch, "owner"
	s.channel = &terminalChannel{ctx: ctx, transport: transport}

	got, err := s.getNativeModels(ctx, json.RawMessage(`{"agent":"cursor"}`))
	if err != nil {
		t.Fatalf("getNativeModels failed: %v", err)
	}
	raw, ok := got.(json.RawMessage)
	if !ok || string(raw) != want {
		t.Fatalf("getNativeModels = %T(%s), want %s", got, raw, want)
	}

	hang.Store(true)
	opCtx, opCancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer opCancel()
	_, err = s.getNativeModels(opCtx, json.RawMessage(`{"agent":"cursor"}`))
	var fault *control.Fault
	if !errors.As(err, &fault) || fault.Code != "timeout" || !fault.Retryable || fault.Message == "" || fault.Message == "control operation failed" {
		t.Fatalf("operate timeout err = %v, want retryable timeout fault", err)
	}

	s.channel = &terminalChannel{ctx: ctx, pending: make(chan struct{})}
	getCtx, getCancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer getCancel()
	_, err = s.getNativeModels(getCtx, json.RawMessage(`{"agent":"cursor"}`))
	fault = nil
	if !errors.As(err, &fault) || fault.Code != "timeout" || !fault.Retryable || fault.Message == "" || fault.Message == "control operation failed" {
		t.Fatalf("channel.get timeout err = %v, want retryable timeout fault", err)
	}
}
