package runta

import (
	"context"
	"fmt"
	"testing"
)

func TestRuntimePausedReadsOnlyAKnownPausedOrStoppedStatus(t *testing.T) {
	for _, status := range []string{"paused", "suspended", "shutdown", "stopped"} {
		err := fmt.Errorf("reconnect: %w", &NotReadyError{Status: status})
		if !RuntimePaused(err) {
			t.Errorf("status %q: RuntimePaused = false, want true", status)
		}
		if err.Error() != "reconnect: cloud computer is not ready" {
			t.Errorf("status %q: text = %q", status, err)
		}
	}
	for _, err := range []error{
		nil,
		&NotReadyError{Status: "starting"},
		&NotReadyError{Status: "provisioning"},
		&NotReadyError{Status: "running", Degraded: true},
		&NotReadyError{Status: "failed"},
		&NotReadyError{},
		fmt.Errorf("cloud computer is not ready"),
		context.DeadlineExceeded,
		&APIError{Status: 503},
	} {
		if RuntimePaused(err) {
			t.Errorf("RuntimePaused(%v) = true, want false", err)
		}
	}
}
