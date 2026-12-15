package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fennec/internal/control"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFenStatusAgentSignInHints(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	socket := filepath.Join(home, ".config/fennec/ipc/control.sock")

	statusState := func(prepStatus, routesJSON string) map[string]any {
		return map[string]any{
			"account": map[string]any{"status": "authorized"},
			"runtime": map[string]any{
				"stage":       "ready",
				"preparation": map[string]string{"stage": "agents_installed", "status": prepStatus},
				"events":      map[string]any{"route_results": map[string]string{"results": routesJSON}},
			},
		}
	}

	var currentState map[string]any
	handlers := map[string]control.Handler{
		"daemon.ping": func(context.Context, json.RawMessage) (any, error) {
			return map[string]any{"pid": os.Getpid(), "build_id": "test-build", "executable": os.Args[0]}, nil
		},
		"state.get": func(context.Context, json.RawMessage) (any, error) { return currentState, nil },
	}
	ctx, cancel := context.WithCancel(context.Background())
	ready, done := make(chan struct{}), make(chan error, 1)
	go func() { done <- control.Serve(ctx, socket, handlers, func() { close(ready) }) }()
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("mock control server did not become ready")
	}
	defer func() { cancel(); <-done }()

	// Signed-out agent: named with the exact login command in human and JSON output.
	currentState = statusState("agents_need_attention", `[{"agent":"codex","status":"configured"},{"agent":"claude","status":"credentials_required"}]`)
	for _, jsonMode := range []bool{false, true} {
		var out, notice bytes.Buffer
		if err := fenStatusCommand(jsonMode, &out, &notice); err != nil {
			t.Fatalf("fenStatusCommand(json=%t): %v", jsonMode, err)
		}
		var decoded struct {
			Hints []agentSignInHint `json:"agents_needing_sign_in"`
		}
		if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
			t.Fatalf("decode status json (json=%t): %v", jsonMode, err)
		}
		if len(decoded.Hints) != 1 || decoded.Hints[0].Agent != "claude" || decoded.Hints[0].Command != "fen agent login claude" {
			t.Fatalf("json hints (json=%t) = %+v, want claude with fen agent login claude", jsonMode, decoded.Hints)
		}
		if jsonMode && notice.Len() != 0 {
			t.Fatalf("json mode wrote human notice: %q", notice.String())
		}
		if !jsonMode && (!strings.Contains(notice.String(), "claude") || !strings.Contains(notice.String(), "fen agent login claude") || strings.Contains(notice.String(), "codex")) {
			t.Fatalf("unexpected human notice: %q", notice.String())
		}
	}

	// All agents signed in: no hint in JSON or human output.
	currentState = statusState("ready", `[{"agent":"codex","status":"configured"},{"agent":"claude","status":"configured"}]`)
	for _, jsonMode := range []bool{false, true} {
		var out, notice bytes.Buffer
		if err := fenStatusCommand(jsonMode, &out, &notice); err != nil {
			t.Fatalf("fenStatusCommand all-signed-in (json=%t): %v", jsonMode, err)
		}
		var raw map[string]any
		if err := json.Unmarshal(out.Bytes(), &raw); err != nil {
			t.Fatalf("decode all-signed-in json: %v", err)
		}
		if _, exists := raw["agents_needing_sign_in"]; exists {
			t.Fatalf("unexpected agents_needing_sign_in when all signed in: %s", out.String())
		}
		if notice.Len() != 0 {
			t.Fatalf("unexpected human notice when all signed in: %q", notice.String())
		}
	}
}
