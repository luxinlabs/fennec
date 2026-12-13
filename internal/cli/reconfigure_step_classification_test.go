package cli

import (
	"context"
	"errors"
	"fennec/internal/cloudstate"
	"fennec/internal/setup"
	"fennec/internal/telemetry"
	"io"
	"testing"
)

type testCodedErr struct {
	code string
	msg  string
}

func (e testCodedErr) Error() string         { return e.msg }
func (e testCodedErr) TelemetryCode() string { return e.code }

func TestWrapPreparationStepClassifiesWithoutLeakingText(t *testing.T) {
	// Plain unclassified error gets step, whitelisted code, and fallback kind.
	plain := errors.New("remote terminal channel failed: /Users/alice/secret-token")
	wrapped := wrapPreparationStep("reconfigure_channel", "channel_not_ready", "unavailable", plain)
	var se *setup.StepError
	if !errors.As(wrapped, &se) || se.Step != "reconfigure_channel" {
		t.Fatalf("step = %v, want reconfigure_channel", se)
	}
	if got := telemetry.RPCCode(wrapped); got != "channel_not_ready" {
		t.Fatalf("RPCCode = %q, want channel_not_ready", got)
	}
	if got := telemetry.ErrorKind(wrapped); got != "unavailable" {
		t.Fatalf("ErrorKind = %q, want unavailable", got)
	}

	// Specific underlying ErrorKind (network/timeout/canceled) is preserved over fallbackKind.
	netWrapped := wrapPreparationStep("reconfigure_channel", "channel_not_ready", "unavailable", io.EOF)
	if got := telemetry.ErrorKind(netWrapped); got != "network" {
		t.Fatalf("io.EOF ErrorKind = %q, want network", got)
	}
	if got := telemetry.RPCCode(netWrapped); got != "channel_not_ready" {
		t.Fatalf("io.EOF RPCCode = %q, want channel_not_ready", got)
	}

	// Inner TelemetryCode (e.g. operation_failed from terminalstream) is preserved.
	inner := testCodedErr{code: "operation_failed", msg: "failed at /Users/alice/.codex/auth.json"}
	remoteWrapped := wrapPreparationStep("reconfigure_remote", "configuration_failed", "", inner)
	if got := telemetry.RPCCode(remoteWrapped); got != "operation_failed" {
		t.Fatalf("inner RPCCode = %q, want operation_failed", got)
	}

	// Existing StepError is preserved (inner job step wins over outer fallback).
	credErr := wrapPreparationStep("reconfigure_credentials", "credential_gather_failed", "", errors.New("bad json"))
	outerErr := wrapPreparationStep("reconfigure_config", "configuration_failed", "", credErr)
	var outerStep *setup.StepError
	if !errors.As(outerErr, &outerStep) || outerStep.Step != "reconfigure_credentials" {
		t.Fatalf("existing step lost: %v", outerStep)
	}

	// Sentinel errors remain matchable through errors.Is.
	if !errors.Is(wrapPreparationStep("prepare_precheck", "cloud_disabled", "unavailable", cloudstate.ErrDisabled), cloudstate.ErrDisabled) {
		t.Fatal("ErrDisabled not preserved through wrapPreparationStep")
	}
	if !errors.Is(wrapPreparationStep("reconfigure_remote", "", "", context.Canceled), context.Canceled) {
		t.Fatal("context.Canceled not preserved through wrapPreparationStep")
	}
}
