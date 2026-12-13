package controlplane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"fennec/internal/commandstream"
	"fennec/internal/runta"
	"fennec/internal/setup"
	"fennec/internal/telemetry/telemetrytest"
)

func TestPreparationTelemetry(t *testing.T) {
	r := telemetrytest.Start(t)
	c := &Controller{}

	c.beginPreparationLocked(1)
	c.preparation.failed(&setup.StepError{Step: "install_agents", Err: fmt.Errorf("exit status 1: /Users/alice")}, nil, true)
	c.beginPreparationLocked(1)
	c.preparation.ready()
	events := r.Take()
	if len(events) != 3 {
		t.Fatalf("events: %v", events)
	}
	if e := events[0]; e["event"] != "preparation_failed" || e["step"] != "install_agents" || e["retrying"] != true || e["attempts"].(float64) != 1 {
		t.Fatalf("failed pass: %v", e)
	}
	if e := events[1]; e["op"] != "preparation" || e["outcome"] != "ok" || e["attempts"].(float64) != 2 {
		t.Fatalf("ready: %v", e)
	}
	if e := events[2]; e["event"] != "preparation_step" || e["step"] != "prepare" || e["attempts"].(float64) != 2 {
		t.Fatalf("step: %v", e)
	}

	c.preparation.offline()
	time.Sleep(10 * time.Millisecond)
	c.beginPreparationLocked(1)
	c.preparation.ready()
	if events := r.Take(); len(events) != 1 || events[0]["op"] != "reconnect" || events[0]["duration_ms"].(float64) < 10 {
		t.Fatalf("reconnect: %v", events)
	}

	c.beginPreparationLocked(2)
	c.preparation.failed(errors.New("Runta HTTP 403"), nil, false)
	events = r.Take()
	if len(events) != 2 || events[1]["op"] != "preparation" || events[1]["outcome"] != "failed" || events[0]["step"] != "unknown" {
		t.Fatalf("given up: %v", events)
	}

	slowPreparation = 20 * time.Millisecond
	defer func() { slowPreparation = 3 * time.Minute }()
	c.mu.Lock()
	c.runtime.Running = true
	c.runtime.Events = map[string]map[string]string{"runtime_progress": {"stage": "installing_magpie"}}
	c.beginPreparationLocked(3)
	c.preparation.progress("installing_magpie", time.Now())
	c.mu.Unlock()
	time.Sleep(60 * time.Millisecond)
	if events := r.Take(); len(events) != 1 || events[0]["event"] != "preparation_slow" || events[0]["step"] != "installing_magpie" {
		t.Fatalf("slow: %v", events)
	}
}

func TestPreparationSlowStep(t *testing.T) {
	progress := func(fields map[string]string) map[string]map[string]string {
		return map[string]map[string]string{"runtime_progress": fields}
	}
	for _, c := range []struct {
		state RuntimeState
		want  string
	}{
		{RuntimeState{Running: true, Events: map[string]map[string]string{}}, "prepare"},
		{RuntimeState{Running: true, Events: progress(map[string]string{"stage": "allocating"})}, "allocating"},
		{RuntimeState{Running: true, Events: progress(map[string]string{"stage": "starting", "status": "provisioning"})}, "starting"},
		{RuntimeState{Running: true, Events: progress(map[string]string{"stage": "connecting"})}, "resolve"},
		{RuntimeState{Running: true, Events: progress(map[string]string{"stage": "configuring_routes"})}, "configuring_routes"},
		{RuntimeState{Events: progress(map[string]string{"stage": "failed", "failure_step": "install_agents"})}, "install_agents"},
		{RuntimeState{Events: map[string]map[string]string{}}, "retry_wait"},
		{RuntimeState{Running: true, Events: progress(map[string]string{"stage": "something_new"})}, "unknown"},
	} {
		if got := slowStep(c.state); got != c.want {
			t.Errorf("slowStep(%v) = %q, want %q", c.state.Events, got, c.want)
		}
	}
}

// FEN-1031: a resolve failure names its phase, how long that phase ran and
// the last runtime state, without any runtime identifier.
func TestPreparationTelemetryResolvePhase(t *testing.T) {
	r := telemetrytest.Start(t)
	c := &Controller{}
	c.beginPreparationLocked(1)
	wait := &runta.ResolveError{
		Phase: runta.ResolveWaitReady, Elapsed: 10 * time.Minute,
		Last: &runta.RuntimeState{Status: "running", Degraded: true},
		Err:  &runta.ReadyWaitError{Waited: 10 * time.Minute, Err: context.DeadlineExceeded},
	}
	c.preparation.failed(&setup.StepError{Step: "resolve", Err: wait}, nil, true)
	c.preparation.failed(&setup.StepError{Step: "resolve", Err: &runta.ResolveError{Phase: runta.ResolveSSH, Err: errors.New("dial")}}, nil, true)
	c.preparation.failed(&setup.StepError{Step: "resolve", Err: errors.New("byoc")}, nil, true)
	events := r.Take()
	if len(events) != 3 {
		t.Fatalf("events: %v", events)
	}
	if e := events[0]; e["step"] != "resolve_wait_ready" || e["error"] != "timeout" || e["duration_ms"].(float64) != 600000 || e["runtime_state"].(float64) != 110 {
		t.Fatalf("wait_ready: %v", e)
	}
	if e := events[1]; e["step"] != "resolve_ssh" || e["runtime_state"].(float64) != -1 {
		t.Fatalf("ssh: %v", e)
	}
	if e := events[2]; e["step"] != "resolve" || e["runtime_state"] != nil {
		t.Fatalf("unsplit resolve: %v", e)
	}
	// FEN-1313: a runtime that stopped is unavailable, not unknown.
	stopped := &runta.RuntimeState{Status: "stopped", SSHEnabled: true}
	c.preparation.failed(&setup.StepError{Step: "resolve", Err: &runta.ResolveError{
		Phase: runta.ResolveWaitReady, Elapsed: 399 * time.Millisecond, Last: stopped,
		Err: &runta.ReadyWaitError{Waited: 399 * time.Millisecond, Last: stopped,
			Err: &runta.RuntimeStateError{Status: "stopped", Reason: runta.RuntimeReasonStopped}},
	}}, nil, true)
	if events := r.Take(); len(events) != 1 || events[0]["step"] != "resolve_wait_ready" || events[0]["error"] != "unavailable" || events[0]["runtime_state"].(float64) != 601 {
		t.Fatalf("stopped: %v", events)
	}
	if got := runtimeStateCode(&runta.RuntimeState{Status: "relocating", SSHEnabled: true}); got != 9901 {
		t.Fatalf("unknown status code: %d", got)
	}
}

// TestPreparationStepsAreKnown keeps every step name prepare_runtime.go can
// fail with in knownStages, so preparation_failed never says unknown for a
// step that has a name (FEN-1034: the Herdr Core step was sent as unknown).
func TestPreparationStepsAreKnown(t *testing.T) {
	source, err := os.ReadFile("../cli/prepare_runtime.go")
	if err != nil {
		t.Fatal(err)
	}
	var steps []string
	for _, pattern := range []string{`timingStep\("([a-z_]+)"`, `failStep\("([a-z_]+)"`, `setupStep\{"[^"]*", "([a-z_]+)"`, `\{"[^"]*", "([a-z_]+)", func\(stepCtx`} {
		for _, m := range regexp.MustCompile(pattern).FindAllStringSubmatch(string(source), -1) {
			steps = append(steps, m[1])
		}
	}
	for _, want := range []string{"resolve", "install_agents", "capacity", "herdr", "terminal_binary", "git_identity"} {
		if !slices.Contains(steps, want) {
			t.Fatalf("source scan missed %q; found %v", want, steps)
		}
	}
	for _, step := range steps {
		if step == "git_identity" {
			continue // never fails a preparation
		}
		if stageName(step) != step {
			t.Errorf("step %q from prepare_runtime.go is not in knownStages", step)
		}
	}

	r := telemetrytest.Start(t)
	c := &Controller{}
	c.beginPreparationLocked(1)
	c.preparation.failed(&setup.StepError{Step: "herdr", Err: &commandstream.ExitError{Code: 69}}, nil, true)
	if events := r.Take(); len(events) != 1 || events[0]["step"] != "herdr" || events[0]["error"] != "remote_command" || events[0]["exit_code"].(float64) != 69 {
		t.Fatalf("herdr failure: %v", events)
	}
	c.preparation.failed(&setup.StepError{Step: "herdr", Err: fmt.Errorf("%w: partial output", &ssh.ExitMissingError{})}, nil, true)
	if events := r.Take(); len(events) != 1 || events[0]["error"] != "network" || events[0]["exit_code"] != nil {
		t.Fatalf("connection lost mid-command: %v", events)
	}
	c.preparation.end()
}

// FEN-1038: successful preparation emits per-step durations reusing existing
// step names, coalescing repeated progress events for the same stage and
// resetting step timings across retry passes.
func TestPreparationStepTimingsOnSuccess(t *testing.T) {
	r := telemetrytest.Start(t)
	c := &Controller{}

	// Pass 1 fails after allocating; its steps must not leak into pass 2.
	c.beginPreparationLocked(1)
	t0 := c.preparation.stepStarted
	c.preparation.progress("allocating", t0.Add(50*time.Millisecond))
	c.preparation.failed(&setup.StepError{Step: "resolve", Err: errors.New("boom")}, nil, true)
	_ = r.Take()

	// Pass 2 succeeds across multiple stages, with repeated "starting" events.
	c.beginPreparationLocked(1)
	base := c.preparation.stepStarted
	c.preparation.progress("allocating", base.Add(20*time.Millisecond))
	c.preparation.progress("starting", base.Add(120*time.Millisecond))
	c.preparation.progress("starting", base.Add(220*time.Millisecond))
	c.preparation.progress("connecting", base.Add(420*time.Millisecond))
	c.preparation.progress("installing_session_service", base.Add(520*time.Millisecond))
	c.preparation.progress("agents_installed", base.Add(920*time.Millisecond))
	// Simulate ready() right after agents_installed.
	c.preparation.stepStarted = time.Now().Add(-15 * time.Millisecond)
	c.preparation.ready()

	events := r.Take()
	if len(events) != 7 {
		t.Fatalf("expected 1 operation_finished + 6 preparation_step events, got %d: %v", len(events), events)
	}
	if events[0]["event"] != "operation_finished" || events[0]["op"] != "preparation" || events[0]["outcome"] != "ok" || events[0]["attempts"].(float64) != 2 {
		t.Fatalf("unexpected operation_finished: %v", events[0])
	}
	want := []struct {
		step  string
		minMS float64
		maxMS float64
	}{
		{"prepare", 20, 20},
		{"allocating", 100, 100},
		{"starting", 300, 300},
		{"resolve", 100, 100},
		{"installing_session_service", 400, 400},
		{"agents_installed", 10, 5000},
	}
	for i, w := range want {
		e := events[i+1]
		if e["event"] != "preparation_step" || e["step"] != w.step || e["attempts"].(float64) != 2 {
			t.Fatalf("step %d: got %v, want step=%s attempts=2", i, e, w.step)
		}
		ms := e["duration_ms"].(float64)
		if ms < w.minMS || ms > w.maxMS {
			t.Fatalf("step %s duration_ms=%v, want [%v, %v]", w.step, ms, w.minMS, w.maxMS)
		}
	}
}

// FEN-1216: preparation_failed reports elapsed duration_ms for the failed pass
// while preserving ResolveError's phase duration on resolve failures.
func TestPreparationFailedDurationMS(t *testing.T) {
	r := telemetrytest.Start(t)
	c := &Controller{}

	// Pass 1 fails at shell_check after running for ~5s.
	c.beginPreparationLocked(1)
	c.preparation.started = time.Now().Add(-5 * time.Second)
	c.preparation.passStarted = c.preparation.started
	c.preparation.failed(&setup.StepError{Step: "shell_check", Err: errors.New("EOF")}, nil, true)

	// Pass 2 starts later and fails terminally after ~50ms.
	c.beginPreparationLocked(1)
	c.preparation.passStarted = time.Now().Add(-50 * time.Millisecond)
	c.preparation.failed(&setup.StepError{Step: "shell_check", Err: errors.New("EOF")}, nil, false)

	events := r.Take()
	if len(events) != 3 {
		t.Fatalf("expected 3 events, got %d: %v", len(events), events)
	}
	pass1 := events[0]
	if pass1["event"] != "preparation_failed" || pass1["step"] != "shell_check" || pass1["retrying"] != true {
		t.Fatalf("unexpected pass 1 event: %v", pass1)
	}
	pass1MS, ok := pass1["duration_ms"].(float64)
	if !ok || pass1MS < 4000 {
		t.Fatalf("pass 1 duration_ms=%v, want >= 4000", pass1["duration_ms"])
	}

	pass2 := events[1]
	if pass2["event"] != "preparation_failed" || pass2["step"] != "shell_check" || pass2["retrying"] != false {
		t.Fatalf("unexpected pass 2 event: %v", pass2)
	}
	pass2MS, ok := pass2["duration_ms"].(float64)
	if !ok || pass2MS < 40 || pass2MS >= 4000 {
		t.Fatalf("pass 2 duration_ms=%v, want in [40, 4000)", pass2["duration_ms"])
	}

	finished := events[2]
	if finished["event"] != "operation_finished" || finished["op"] != "preparation" || finished["outcome"] != "failed" {
		t.Fatalf("unexpected operation_finished event: %v", finished)
	}
	if totalMS := finished["duration_ms"].(float64); totalMS < 4000 {
		t.Fatalf("total duration_ms=%v, want >= 4000", totalMS)
	}
}

// FEN-1319: a failed pass carries the fixed code of the fault or cloud
// operation failure behind it, never its text.
func TestPreparationFailedRPCCode(t *testing.T) {
	r := telemetrytest.Start(t)
	c := &Controller{}
	c.beginPreparationLocked(1)
	c.preparation.failed(&setup.StepError{Step: "sync_accounts", Err: codedPreparationFailure{}}, nil, true)
	c.beginPreparationLocked(1)
	c.preparation.failed(&setup.StepError{Step: "sync_accounts", Err: errors.New("model accounts sync failed")}, nil, true)
	events := r.Take()
	if len(events) != 2 {
		t.Fatalf("events: %v", events)
	}
	if e := events[0]; e["event"] != "preparation_failed" || e["step"] != "sync_accounts" || e["rpc_code"] != "operation_failed" {
		t.Fatalf("coded failure: %v", e)
	}
	if e := events[1]; e["step"] != "sync_accounts" || e["rpc_code"] != nil {
		t.Fatalf("failure without a code: %v", e)
	}
	if raw, _ := json.Marshal(events); strings.Contains(string(raw), "alice") {
		t.Fatalf("free text sent: %s", raw)
	}
}

type codedPreparationFailure struct{}

func (codedPreparationFailure) Error() string {
	return "operation not confirmed; inspect before retrying: /Users/alice/.codex/auth.json"
}
func (codedPreparationFailure) TelemetryCode() string { return "operation_failed" }

// FEN-1374: reconfigure and local pre-check steps are known stages and report
// whitelisted codes without leaking free text, paths, or credentials.
func TestReconfigureAndPrecheckStepsAreKnown(t *testing.T) {
	newSteps := []string{
		"prepare_precheck",
		"prepare_credentials",
		"reconfigure_channel",
		"reconfigure_credentials",
		"reconfigure_config",
		"reconfigure_remote",
		"reconfigure_publish",
	}
	for _, step := range newSteps {
		if stageName(step) != step {
			t.Errorf("step %q is not in knownStages", step)
		}
	}

	r := telemetrytest.Start(t)
	c := &Controller{}
	c.beginPreparationLocked(1)
	c.preparation.failed(&setup.StepError{
		Step: "reconfigure_channel",
		Err: &setup.CodedError{
			Code: "channel_not_ready",
			Kind: "unavailable",
			Err:  errors.New("remote terminal channel failed at /Users/alice/.config/fennec"),
		},
	}, nil, false)
	events := r.Take()
	if len(events) != 2 {
		t.Fatalf("expected preparation_failed + operation_finished, got %d: %v", len(events), events)
	}
	if e := events[0]; e["event"] != "preparation_failed" || e["step"] != "reconfigure_channel" || e["error"] != "unavailable" || e["rpc_code"] != "channel_not_ready" || e["retrying"] != false {
		t.Fatalf("unexpected preparation_failed: %v", e)
	}
	if e := events[1]; e["event"] != "operation_finished" || e["op"] != "preparation" || e["outcome"] != "failed" || e["error"] != "unavailable" {
		t.Fatalf("unexpected operation_finished: %v", e)
	}
	if raw, _ := json.Marshal(events); strings.Contains(string(raw), "alice") || strings.Contains(string(raw), ".config") {
		t.Fatalf("free text or path leaked: %s", raw)
	}
}
