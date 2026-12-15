package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fennec/internal/control"
	"fennec/internal/setup"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type accountReconcileCounter struct{ Calls int }

func (c *accountReconcileCounter) Reconcile(context.Context) (any, error) { c.Calls++; return nil, nil }
func TestNativeLoginCompletionDoesNotRequireUI(t *testing.T) {
	for _, scenario := range []struct {
		agent      string
		reconciles int
	}{{"cursor", 1}, {"codex", 0}} {
		t.Run(scenario.agent, func(t *testing.T) {
			home := t.TempDir()
			// Codex goes through Magpie only where Magpie is installed (FEN-828).
			bin := filepath.Join(home, ".local/bin")
			if err := os.MkdirAll(bin, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(bin, "magpie"), []byte("#!/bin/sh\n"), 0700); err != nil {
				t.Fatal(err)
			}
			newDesktopSettings(home)
			service := daemonServices{home: home, user: "owner", config: brokerConfiguration{RuntimeID: "runtime"}}
			counter := &accountReconcileCounter{}
			if err := os.WriteFile(checkpointPath(home), []byte(`{}`), 0600); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ {
				if err := service.acceptNativeAccounts(context.Background(), "runtime", map[string]string{scenario.agent: "login-first"}, counter); err != nil {
					t.Fatal(err)
				}
			}
			if counter.Calls != scenario.reconciles {
				t.Fatalf("completion reconciled %d times, want %d", counter.Calls, scenario.reconciles)
			}
			if _, err := os.Stat(checkpointPath(home)); !os.IsNotExist(err) {
				t.Fatal("stale preparation checkpoint retained")
			}
			if setup.NativeCloudLogins(filepath.Join(home, ".config/fennec"), "owner", "runtime")[scenario.agent] != "login-first" {
				t.Fatal("completed cloud identity not retained")
			}
			if err := service.acceptNativeAccounts(context.Background(), "runtime", map[string]string{scenario.agent: "login-second"}, counter); err != nil {
				t.Fatal(err)
			}
			if counter.Calls != 2*scenario.reconciles {
				t.Fatalf("replacement account reconciled %d times, want %d", counter.Calls, 2*scenario.reconciles)
			}
			if err := service.acceptNativeAccounts(context.Background(), "other-runtime", map[string]string{scenario.agent: "login-third"}, counter); err == nil {
				t.Fatal("cross-runtime completion accepted")
			}
		})
	}
}

func TestNativeLoginTimeoutAndCancel(t *testing.T) {
	ctx, s := newHangingCloudServices(t)
	req := json.RawMessage(`{"agent":"cursor","session_id":"able-acorn"}`)

	opCtx, opCancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer opCancel()
	_, err := s.nativeLogin(opCtx, req, "start", nil)
	assertCloudTimeoutFault(t, "nativeLogin operate timeout", err)

	cancelCtx, cancelReq := context.WithCancel(ctx)
	cancelReq()
	_, err = s.nativeLogin(cancelCtx, req, "start", nil)
	var fault *control.Fault
	if !errors.Is(err, context.Canceled) || errors.As(err, &fault) {
		t.Fatalf("cancelled nativeLogin err = %v, want plain context.Canceled", err)
	}

	s.channel = &terminalChannel{ctx: ctx, pending: make(chan struct{})}
	getCtx, getCancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer getCancel()
	_, err = s.nativeLogin(getCtx, req, "start", nil)
	assertCloudTimeoutFault(t, "nativeLogin channel.get timeout", err)
}
