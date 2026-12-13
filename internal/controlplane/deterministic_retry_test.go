package controlplane

import (
	"context"
	"encoding/json"
	"errors"
	"fennec/internal/account"
	"fennec/internal/commandstream"
	"fennec/internal/runta"
	"fennec/internal/setup"
	"fennec/internal/telemetry/telemetrytest"
	"fmt"
	"io"
	"testing"
	"time"
)

func TestDeterministicFailureStopsRetryingAndPreservesStep(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	mgr := account.New(ctx, &testCredentials{token: "tok"}, "")
	if err := mgr.Restore(ctx); err != nil {
		t.Fatal(err)
	}
	ctrl := &Controller{Account: mgr}
	calls := 0
	ctrl.Prepare = func(ctx context.Context, _ account.Principal, out io.Writer) error {
		calls++
		_ = json.NewEncoder(out).Encode(map[string]string{
			"type":         "runtime_progress",
			"stage":        "failed",
			"runtime_id":   "rt-det",
			"status":       "Go terminal service installation failed",
			"failure_step": "terminal_binary",
		})
		return &setup.StepError{
			Step: "terminal_binary",
			Err:  fmt.Errorf("terminal service upload verification failed: %w", &commandstream.ExitError{Code: 1}),
		}
	}

	waitDone := func() RuntimeState {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			st := ctrl.runtimeSnapshot()
			if !st.Running && st.Stage == "failed" {
				return st
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatal("timed out waiting for failed preparation")
		return RuntimeState{}
	}

	var st RuntimeState
	for i := 1; i <= maxDeterministicFailureRetries; i++ {
		if _, err := ctrl.ensureRuntime(context.Background(), nil); err != nil {
			t.Fatalf("attempt %d ensureRuntime: %v", i, err)
		}
		st = waitDone()
		wantRetrying := i < maxDeterministicFailureRetries
		if st.Retrying != wantRetrying {
			t.Fatalf("attempt %d: Retrying=%v, want %v (stage=%s)", i, st.Retrying, wantRetrying, st.Stage)
		}
		if st.Preparation["failure_step"] != "terminal_binary" {
			t.Fatalf("attempt %d: failure_step=%q, want terminal_binary", i, st.Preparation["failure_step"])
		}
	}
	if st.Preparation["stage"] != "failed" {
		t.Fatalf("after cap: preparation stage=%q, want failed", st.Preparation["stage"])
	}

	// Manual Retry resets the consecutive failure counter.
	if _, err := ctrl.retryRuntime(context.Background(), nil); err != nil {
		t.Fatalf("manual retryRuntime: %v", err)
	}
	st = waitDone()
	if !st.Retrying {
		t.Fatalf("after manual retry: Retrying=%v, want true", st.Retrying)
	}
}

func TestTransientFailureNeverHitsDeterministicCap(t *testing.T) {
	if key := deterministicFailureKey(io.EOF); key != "" {
		t.Fatalf("io.EOF should not have deterministic key, got %q", key)
	}
	if key := deterministicFailureKey(&runta.APIError{Status: 520}); key != "" {
		t.Fatalf("Runta 520 should not have deterministic key, got %q", key)
	}
	if key := deterministicFailureKey(&setup.StepError{Step: "herdr", Err: &commandstream.ExitError{Code: 69}}); key != "herdr:exit:69" {
		t.Fatalf("unexpected deterministic key: %q", key)
	}
}

func TestHerdrCompatibilityFailureNeedsUpdateWithoutRetry(t *testing.T) {
	for _, test := range []struct {
		step string
		code int
		want bool
	}{
		{"herdr", 78, false},
		{"herdr", 69, true},
		{"herdr", 1, true},
		{"terminal_binary", 78, true},
	} {
		err := &setup.StepError{Step: test.step, Err: fmt.Errorf("remote setup: %w", &commandstream.ExitError{Code: test.code})}
		if got := transientPreparationFailure(err); got != test.want {
			t.Fatalf("%s exit %d: retryable=%v, want %v", test.step, test.code, got, test.want)
		}
	}
	state := RuntimeState{
		Stage: "failed", Error: setup.HerdrUpdateRequiredStatus, Connection: "unreachable",
		Events: map[string]map[string]string{"runtime_progress": {
			"stage": "failed", "status": setup.HerdrUpdateRequiredStatus, "failure_step": "herdr",
		}},
	}
	got := runtimePreparation(state)
	if got["stage"] != "failed" || got["status"] != setup.HerdrUpdateRequiredStatus || got["failure_step"] != "herdr" {
		t.Fatalf("update instruction lost: %v", got)
	}
}

func TestRepeatedStepNetworkAndTimeoutFailuresStopRetrying(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"network_eof", &setup.StepError{Step: "install_agents", Err: io.EOF}},
		{"timeout", &setup.StepError{Step: "install_agents", Err: context.DeadlineExceeded}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			mgr := account.New(ctx, &testCredentials{token: "tok"}, "")
			if err := mgr.Restore(ctx); err != nil {
				t.Fatal(err)
			}
			ctrl := &Controller{Account: mgr}
			ctrl.Prepare = func(ctx context.Context, _ account.Principal, out io.Writer) error {
				_ = json.NewEncoder(out).Encode(map[string]string{
					"type":         "runtime_progress",
					"stage":        "failed",
					"runtime_id":   "rt-step",
					"status":       tc.err.Error(),
					"failure_step": "install_agents",
				})
				return tc.err
			}
			waitDone := func() RuntimeState {
				deadline := time.Now().Add(3 * time.Second)
				for time.Now().Before(deadline) {
					st := ctrl.runtimeSnapshot()
					if !st.Running && st.Stage == "failed" {
						return st
					}
					time.Sleep(5 * time.Millisecond)
				}
				t.Fatal("timed out waiting for failed preparation")
				return RuntimeState{}
			}
			var st RuntimeState
			for i := 1; i <= maxRepeatedStepFailureRetries; i++ {
				if _, err := ctrl.ensureRuntime(context.Background(), nil); err != nil {
					t.Fatalf("attempt %d ensureRuntime: %v", i, err)
				}
				st = waitDone()
				wantRetrying := i < maxRepeatedStepFailureRetries
				if st.Retrying != wantRetrying {
					t.Fatalf("attempt %d: Retrying=%v, want %v", i, st.Retrying, wantRetrying)
				}
				if st.Preparation["failure_step"] != "install_agents" {
					t.Fatalf("attempt %d: failure_step=%q, want install_agents", i, st.Preparation["failure_step"])
				}
			}
			if st.Preparation["stage"] != "failed" {
				t.Fatalf("after cap: stage=%q, want failed", st.Preparation["stage"])
			}
		})
	}
}

// FEN-1374: online stepless preparation failures that repeat consecutively must
// hit the retry cap, emit a terminal operation_finished event, and surface a
// retryable failed state instead of looping indefinitely.
func TestSteplessRepeatedFailuresStopRetryingAndEmitTerminalTelemetry(t *testing.T) {
	for _, tc := range []struct {
		name     string
		err      error
		wantKind string
	}{
		{"plain_unknown", errors.New("immediate local failure"), "unknown"},
		{"unwrapped_eof", io.EOF, "network"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := telemetrytest.Start(t)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			mgr := account.New(ctx, &testCredentials{token: "tok"}, "")
			if err := mgr.Restore(ctx); err != nil {
				t.Fatal(err)
			}
			ctrl := &Controller{Account: mgr}
			ctrl.Prepare = func(context.Context, account.Principal, io.Writer) error {
				return tc.err
			}
			waitDone := func() RuntimeState {
				deadline := time.Now().Add(3 * time.Second)
				for time.Now().Before(deadline) {
					st := ctrl.runtimeSnapshot()
					if !st.Running && st.Stage == "failed" {
						return st
					}
					time.Sleep(5 * time.Millisecond)
				}
				t.Fatal("timed out waiting for failed preparation")
				return RuntimeState{}
			}

			var st RuntimeState
			for i := 1; i <= maxRepeatedStepFailureRetries; i++ {
				if _, err := ctrl.ensureRuntime(context.Background(), nil); err != nil {
					t.Fatalf("attempt %d ensureRuntime: %v", i, err)
				}
				st = waitDone()
				wantRetrying := i < maxRepeatedStepFailureRetries
				if st.Retrying != wantRetrying {
					t.Fatalf("attempt %d: Retrying=%v, want %v", i, st.Retrying, wantRetrying)
				}
			}
			if st.Preparation["stage"] != "failed" || st.Preparation["status"] != "runtime_preparation_failed" {
				t.Fatalf("after cap: preparation=%v, want failed/runtime_preparation_failed", st.Preparation)
			}

			events := r.Take()
			var failedCount int
			var terminal map[string]any
			for _, e := range events {
				if e["event"] == "preparation_failed" {
					failedCount++
					if e["step"] != "unknown" || e["error"] != tc.wantKind {
						t.Fatalf("unexpected preparation_failed: %v", e)
					}
				}
				if e["event"] == "operation_finished" && e["op"] == "preparation" {
					terminal = e
				}
			}
			if failedCount != maxRepeatedStepFailureRetries {
				t.Fatalf("preparation_failed count = %d, want %d", failedCount, maxRepeatedStepFailureRetries)
			}
			if terminal == nil || terminal["outcome"] != "failed" || terminal["error"] != tc.wantKind || terminal["attempts"].(float64) != float64(maxRepeatedStepFailureRetries) {
				t.Fatalf("terminal operation_finished = %v, want outcome=failed error=%s attempts=%d", terminal, tc.wantKind, maxRepeatedStepFailureRetries)
			}

			// Manual retry resets the stepless consecutive failure counter.
			if _, err := ctrl.retryRuntime(context.Background(), nil); err != nil {
				t.Fatalf("manual retryRuntime: %v", err)
			}
			st = waitDone()
			if !st.Retrying {
				t.Fatalf("after manual retry: Retrying=%v, want true", st.Retrying)
			}
		})
	}
}
