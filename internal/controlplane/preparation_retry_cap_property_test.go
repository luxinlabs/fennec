package controlplane

import (
	"context"
	"fmt"
	"io"
	"math/rand"
	"sync/atomic"
	"testing"
	"time"

	"fennec/internal/account"
	"fennec/internal/commandstream"
	"fennec/internal/proptest"
	"fennec/internal/setup"
)

// Automatic preparation retries stop after maxDeterministicFailureRetries
// consecutive failures with the same step and exit code; transient failures,
// a different failure or a manual retry start the count again.
func TestPropertyPreparationRetryCapCountsOnlyRepeatedDeterministicFailures(t *testing.T) {
	failures := map[string]error{
		"upload": &setup.StepError{Step: "terminal_binary", Err: fmt.Errorf("upload verification failed: %w", &commandstream.ExitError{Code: 1})},
		"herdr":  &setup.StepError{Step: "herdr", Err: fmt.Errorf("remote setup: %w", &commandstream.ExitError{Code: 69})},
		"eof":    io.EOF,
	}
	iteration := 0
	proptest.Run(t, 12, func(t *testing.T, r *rand.Rand) {
		iteration++
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		mgr := account.New(ctx, &testCredentials{token: "tok"}, "")
		if err := mgr.Restore(ctx); err != nil {
			t.Fatal(err)
		}
		ctrl := &Controller{Account: mgr}
		outcome := ""
		var calls atomic.Int32
		ctrl.Prepare = func(context.Context, account.Principal, io.Writer) error {
			calls.Add(1)
			return failures[outcome]
		}
		handlers := ctrl.Handlers()
		lastKey, count, manual := "", 0, false
		for step := range 4 + r.Intn(12) {
			outcome = proptest.Pick(r, "upload", "upload", "upload", "upload", "herdr", "eof")
			if iteration%3 == 0 {
				outcome = "upload"
			}
			before := calls.Load()
			method := "runtime.ensure"
			if manual {
				lastKey, count = "", 0
				method = "runtime.retry"
			}
			if _, err := handlers[method](ctx, nil); err != nil {
				t.Fatalf("step %d: %v", step, err)
			}
			var st RuntimeState
			for deadline := time.Now().Add(3 * time.Second); ; {
				if st = ctrl.RuntimeStatus(); !st.Running && st.Stage == "failed" && calls.Load() > before {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("step %d: preparation did not finish: %+v", step, st)
				}
				time.Sleep(time.Millisecond)
			}
			if outcome == lastKey {
				count++
			} else {
				lastKey, count = outcome, 1
			}
			limit := maxDeterministicFailureRetries
			if outcome == "eof" {
				limit = maxRepeatedStepFailureRetries
			}
			want := count < limit
			if st.Retrying != want {
				t.Fatalf("step %d (%s, %d in a row): Retrying=%v, want %v", step, outcome, count, st.Retrying, want)
			}
			manual = !want
		}
	})
}
