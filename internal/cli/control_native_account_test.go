package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"testing"
	"time"

	"fennec/internal/account"
	"fennec/internal/cloudops"
	"fennec/internal/control"
	"fennec/internal/terminalstream"
)

func newHangingCloudServices(t *testing.T) (context.Context, *daemonServices) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	manager := account.New(ctx, serviceCredentials{}, "")
	if err := manager.Restore(ctx); err != nil {
		t.Fatal(err)
	}
	lifecycle, _, epoch, _ := manager.Session()

	toCloud, fromMac := io.Pipe()
	toMac, fromCloud := io.Pipe()
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = terminalstream.ServeWithOperations(ctx, toCloud, fromCloud, nil, nil, nil, func(opCtx context.Context, _ cloudops.Operation) (json.RawMessage, error) {
			<-opCtx.Done()
			return nil, opCtx.Err()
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
	s.config = brokerConfiguration{RuntimeID: "runtime", Device: "0123456789abcdef"}
	s.channel = &terminalChannel{ctx: ctx, transport: transport}
	return ctx, s
}

func assertCloudTimeoutFault(t *testing.T, label string, err error) {
	t.Helper()
	var fault *control.Fault
	if !errors.As(err, &fault) || fault.Code != "timeout" || !fault.Retryable || fault.Message != "Cloud computer did not answer in time; try again" {
		t.Fatalf("%s err = %v, want retryable timeout fault", label, err)
	}
}

func TestNativeAccountTimeoutAndCancel(t *testing.T) {
	ctx, s := newHangingCloudServices(t)
	req := json.RawMessage(`{"agent":"cursor","location":"cloud"}`)

	opCtx, opCancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer opCancel()
	_, err := s.nativeAccount(opCtx, req)
	assertCloudTimeoutFault(t, "nativeAccount operate timeout", err)

	logoutCtx, logoutCancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer logoutCancel()
	_, err = s.nativeAccountLogout(logoutCtx, req)
	assertCloudTimeoutFault(t, "nativeAccountLogout operate timeout", err)

	cancelCtx, cancelReq := context.WithCancel(ctx)
	cancelReq()
	_, err = s.nativeAccount(cancelCtx, req)
	var fault *control.Fault
	if !errors.Is(err, context.Canceled) || errors.As(err, &fault) {
		t.Fatalf("cancelled nativeAccount err = %v, want plain context.Canceled", err)
	}

	s.channel = &terminalChannel{ctx: ctx, pending: make(chan struct{})}
	getCtx, getCancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer getCancel()
	_, err = s.nativeAccount(getCtx, req)
	assertCloudTimeoutFault(t, "nativeAccount channel.get timeout", err)
}
