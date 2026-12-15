package cli

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"testing"
	"time"

	"fennec/internal/board"
	"fennec/internal/control"
)

func TestLaunchArguments(t *testing.T) {
	if args := launchArguments(board.Worker{Agent: "claude", Model: "opus"}, "go"); strings.Join(args, " ") != "--model opus go" {
		t.Fatal(args)
	}
	if args := launchArguments(board.Worker{Agent: "kimi", Model: "K2"}, "go"); len(args) != 1 {
		t.Fatal(args)
	}
}

// FEN-271: the desktop's skill list path must pass the daemon's filter
// (desktop/src/board.rs skills); `/v1/skills?agent=…` never did.
func TestBoardPathAllowsSkillList(t *testing.T) {
	if !boardPath.MatchString("/v1/projects/fennec-c98514/skills/codex") {
		t.Fatal("skill list path rejected")
	}
	if boardPath.MatchString("/v1/skills?agent=codex&project=p") {
		t.Fatal("query strings are not forwarded; the test above relies on that")
	}
}

func TestBoardClientCallLogsRefusedModel(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		if r.URL.Path == "/v1/projects/p/requests" {
			_, _ = io.WriteString(w, `{"code":"unsupported_model","error":"kimi has no model \"k9\"; choose one of: kimi-code/k3"}`)
			return
		}
		_, _ = io.WriteString(w, `{"error":"invalid"}`)
	})
	transport := startMockBoardServer(t, ctx, handler, nil)
	client := boardClient{s: &daemonServices{ctx: ctx, channel: &terminalChannel{ctx: ctx, transport: transport}}}

	var logs syncBuffer
	prev := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(prev)

	_, err := client.call(ctx, http.MethodPost, "/v1/projects/p/requests", map[string]any{"body": "secret-prompt", "model": "k9"})
	var fault *control.Fault
	if !errors.As(err, &fault) || fault.Code != board.ModelRefused || !strings.Contains(fault.Message, "choose one of: kimi-code/k3") {
		t.Fatalf("want %s fault, got %v", board.ModelRefused, err)
	}
	if out := logs.String(); !strings.Contains(out, board.ModelRefused) || !strings.Contains(out, `kimi has no model "k9"; choose one of: kimi-code/k3`) || strings.Contains(out, "secret-prompt") {
		t.Fatalf("unexpected refusal log: %q", out)
	}

	before := logs.String()
	_, err = client.call(ctx, http.MethodPost, "/v1/projects/p/other", map[string]any{"body": "x"})
	if !errors.As(err, &fault) || fault.Code != "invalid_params" {
		t.Fatalf("want invalid_params fault, got %v", err)
	}
	if logs.String() != before {
		t.Fatalf("unexpected log for non-refusal 400: %q", logs.String()[len(before):])
	}
}
