package cli

import (
	"context"
	"errors"
	"testing"
	"time"

	"fennec/internal/localssh"
	"fennec/internal/runta"
	"golang.org/x/crypto/ssh"
)

// Each reconnect of the shared cloud connection tells the Relay link what it
// learned about the runtime: a status read as paused or stopped holds the
// link, and the first attempt that finds anything else, a failed read
// included, releases it at once (FEN-1367).
func TestTerminalChannelReportsRuntimePauseFromReconnects(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var result error
	pause := localssh.NewRuntimePause()
	channel := &terminalChannel{
		ctx:     ctx,
		pause:   pause,
		connect: func(context.Context) (*ssh.Client, error) { return nil, result },
	}
	attempt := func(err error) {
		t.Helper()
		result = err
		channel.allowImmediateRetry(true)
		if _, got := channel.get(ctx); !errors.Is(got, err) {
			t.Fatalf("get = %v, want %v", got, err)
		}
	}

	attempt(errors.New("dial tcp: i/o timeout"))
	if paused, _ := pause.State(); paused {
		t.Fatal("a failed dial was taken for a paused runtime")
	}
	attempt(&runta.NotReadyError{Status: "starting"})
	if paused, _ := pause.State(); paused {
		t.Fatal("a starting runtime was taken for a paused one")
	}
	for _, status := range []string{"paused", "stopped"} {
		attempt(&runta.NotReadyError{Status: status})
		paused, resumed := pause.State()
		if !paused {
			t.Fatalf("status %q did not hold the Relay link", status)
		}
		// The backoff's cached error starts no attempt and changes nothing.
		if _, err := channel.get(ctx); !runta.RuntimePaused(err) {
			t.Fatalf("cached get = %v", err)
		}
		select {
		case <-resumed:
			t.Fatal("woken while still paused")
		default:
		}
		// The status read fails: unknown, so the link is released.
		attempt(&runta.APIError{Status: 503})
		select {
		case <-resumed:
		default:
			t.Fatalf("status %q: a failed read did not release the Relay link", status)
		}
		if paused, _ = pause.State(); paused {
			t.Fatal("still paused after a failed read")
		}
	}
}
