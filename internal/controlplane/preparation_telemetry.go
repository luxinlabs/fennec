package controlplane

import (
	"context"
	"errors"
	"slices"
	"time"

	"fennec/internal/commandstream"
	"fennec/internal/runta"
	"fennec/internal/setup"
	"fennec/internal/telemetry"
)

// slowPreparation is when a preparation that is still going is reported as
// preparation_slow (docs/telemetry.md).
var slowPreparation = 3 * time.Minute

// preparationStepTiming records how long one step of a preparation pass ran.
type preparationStepTiming struct {
	step     string
	duration time.Duration
}

// preparationTiming follows one preparation, from its first pass to ready or
// to giving up, across automatic retries.
type preparationTiming struct {
	epoch       uint64
	started     time.Time
	passStarted time.Time
	attempts    int
	slow        *time.Timer
	// offlineSince is when the connection to the cloud computer was lost;
	// the next ready is then timed as a reconnect, not a preparation.
	offlineSince time.Time
	// Per-pass step timing, emitted as preparation_step when preparation succeeds (FEN-1038).
	currentStep string
	stepStarted time.Time
	steps       []preparationStepTiming
}

// knownStages are the steps and stages telemetry may name (the schema's step
// list); anything else is sent as unknown. capacity, herdr and terminal_binary
// are the concurrent core install steps (FEN-1034: a Herdr Core refusal was
// sent as unknown); TestPreparationStepsAreKnown keeps prepare_runtime.go's
// step names in this list.
var knownStages = []string{"resolve", "resolve_discover", "resolve_start", "resolve_wait_ready", "resolve_ssh", "shell_check", "start_resident", "install_magpie", "start_magpie", "sync_accounts", "install_node", "install_agents", "route_prerequisites", "recover_routes",
	"capacity", "herdr", "terminal_binary",
	"prepare_precheck", "prepare_credentials", "reconfigure_channel", "reconfigure_credentials", "reconfigure_config", "reconfigure_remote", "reconfigure_publish",
	"refresh_model_catalog", "save_preparation_checkpoint", "finalize_preparation", "check_connectivity",
	"allocating", "migrating_credentials", "installing_session_service", "installing_magpie", "starting_magpie", "configuring_routes", "agents_installed"}

func stageName(stage string) string {
	if slices.Contains(knownStages, stage) {
		return stage
	}
	return "unknown"
}

func progressStepName(stage string) string {
	switch stage {
	case "":
		return "prepare"
	case "starting":
		return "starting"
	case "connecting":
		return "resolve"
	default:
		return stageName(stage)
	}
}

// slowStep is the step a preparation that is taking long is on (FEN-1028:
// every preparation_slow said unknown). The cloud computer's own stages
// before allocation map onto the schema: starting is Runta starting or
// resuming it, connecting is the SSH connection that ends resolve. A pass
// that failed and waits for its retry names the step that failed; between
// passes it is retry_wait, and a pass that has not reported a stage yet is
// still gathering this device's inputs (prepare).
func slowStep(state RuntimeState) string {
	progress := state.Events["runtime_progress"]
	stage := progress["stage"]
	switch {
	case stage == "failed" && progress["failure_step"] != "":
		return stageName(progress["failure_step"])
	case !state.Running:
		return "retry_wait"
	}
	return progressStepName(stage)
}

// beginPreparationLocked counts a pass, starting the timing when this is the
// first pass of a new preparation.
func (c *Controller) beginPreparationLocked(epoch uint64) {
	p := &c.preparation
	now := time.Now()
	if p.started.IsZero() || p.epoch != epoch {
		offlineSince := p.offlineSince
		if p.epoch != epoch && !p.started.IsZero() {
			offlineSince = time.Time{}
		}
		p.end()
		p.epoch, p.started, p.offlineSince = epoch, now, offlineSince
		started := p.started
		p.slow = time.AfterFunc(slowPreparation, func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.preparation.started != started {
				return
			}
			step := slowStep(c.runtime)
			if c.runtime.Running && c.preparation.currentStep != "" {
				step = c.preparation.currentStep
			}
			telemetry.Record("preparation_slow", telemetry.Fields{"step": step, "duration_ms": time.Since(started).Milliseconds(), "attempts": c.preparation.attempts})
		})
	}
	p.attempts++
	p.startPass(now)
}

func (p *preparationTiming) startPass(at time.Time) {
	telemetry.Onboarding("cloud_request", "start", "", telemetry.Fields{"attempts": p.attempts})
	p.passStarted = at
	p.currentStep = "prepare"
	p.stepStarted = at
	telemetry.Onboarding("prepare", "start", "", nil)
	p.steps = nil
}

// progress advances per-pass step timing when runtime_progress changes stage.
// Repeated events for the same mapped step keep accumulating into that step.
func (p *preparationTiming) progress(stage string, at time.Time) {
	if p.started.IsZero() || stage == "failed" {
		return
	}
	next := progressStepName(stage)
	if next == p.currentStep {
		return
	}
	telemetry.Onboarding(p.currentStep, "success", "", telemetry.Fields{"duration_ms": at.Sub(p.stepStarted).Milliseconds()})
	p.finishCurrentStep(at)
	telemetry.Onboarding(next, "start", "", nil)
	p.currentStep = next
	p.stepStarted = at
}

func (p *preparationTiming) finishCurrentStep(at time.Time) {
	if p.currentStep == "" || p.stepStarted.IsZero() {
		return
	}
	d := at.Sub(p.stepStarted)
	if d < 0 {
		d = 0
	}
	for i := range p.steps {
		if p.steps[i].step == p.currentStep {
			p.steps[i].duration += d
			p.currentStep = ""
			p.stepStarted = time.Time{}
			return
		}
	}
	p.steps = append(p.steps, preparationStepTiming{step: p.currentStep, duration: d})
	p.currentStep = ""
	p.stepStarted = time.Time{}
}

func (p *preparationTiming) end() {
	if p.slow != nil {
		p.slow.Stop()
	}
	*p = preparationTiming{}
}

// offline stops timing the preparation (time spent offline is not the
// preparation's) and starts timing the reconnect.
func (p *preparationTiming) offline() {
	since := p.offlineSince
	if since.IsZero() {
		since = time.Now()
	}
	p.end()
	p.offlineSince = since
}

func (p *preparationTiming) ready() {
	if !p.offlineSince.IsZero() {
		telemetry.Record("operation_finished", telemetry.Fields{"op": "reconnect", "outcome": "ok", "duration_ms": time.Since(p.offlineSince).Milliseconds(), "attempts": p.attempts})
		p.end()
		return
	}
	if p.started.IsZero() {
		return
	}
	now := time.Now()
	telemetry.Onboarding(p.currentStep, "success", "", telemetry.Fields{"duration_ms": now.Sub(p.stepStarted).Milliseconds()})
	telemetry.Onboarding("cloud_ready", "success", "", telemetry.Fields{"duration_ms": now.Sub(p.started).Milliseconds()})
	p.finishCurrentStep(now)
	attempts := p.attempts
	steps := p.steps
	telemetry.Record("operation_finished", telemetry.Fields{"op": "preparation", "outcome": "ok", "duration_ms": now.Sub(p.started).Milliseconds(), "attempts": attempts})
	for _, s := range steps {
		telemetry.Record("preparation_step", telemetry.Fields{"step": s.step, "duration_ms": s.duration.Milliseconds(), "attempts": attempts})
	}
	p.end()
}

// failed records one failed pass and, when it will not be retried, the end
// of the preparation. Only the step, the kind of error and the exit code are
// sent; the message stays in the logs.
func (p *preparationTiming) failed(err, ctxErr error, retrying bool) {
	if p.started.IsZero() {
		return
	}
	if err == nil {
		err = ctxErr
	}
	passStart := p.passStarted
	if passStart.IsZero() {
		passStart = p.started
	}
	fields := telemetry.Fields{
		"step":        "unknown",
		"error":       telemetry.ErrorKind(err),
		"retrying":    retrying,
		"attempts":    p.attempts,
		"duration_ms": max(int64(0), time.Since(passStart).Milliseconds()),
	}
	var step *setup.StepError
	if errors.As(err, &step) {
		fields["step"] = stageName(step.Step)
	}
	if code, ok := commandstream.RemoteExitStatus(err); ok {
		fields["exit_code"], fields["error"] = code, "remote_command"
	}
	var resolve *runta.ResolveError
	if fields["step"] == "resolve" && errors.As(err, &resolve) {
		fields["step"] = stageName("resolve_" + resolve.Phase)
		fields["duration_ms"] = resolve.Elapsed.Milliseconds()
		fields["runtime_state"] = runtimeStateCode(resolve.Last)
	}
	telemetry.AddRPCCode(fields, err)
	telemetry.Onboarding(fields["step"].(string), "failed", "", fields)
	telemetry.Record("preparation_failed", fields)
	if retrying {
		return
	}
	outcome, kind := "failed", fields["error"]
	if errors.Is(err, context.DeadlineExceeded) {
		outcome = "timeout"
	}
	telemetry.Record("operation_finished", telemetry.Fields{"op": "preparation", "outcome": outcome, "error": kind, "duration_ms": time.Since(p.started).Milliseconds(), "attempts": p.attempts})
	p.end()
}

// runtimeStateCodes number the Runta runtime statuses for runtime_state
// (FEN-1031). The Analytics Engine text columns are all taken, so the last
// runtime state seen is one number: status code * 100 + degraded * 10 +
// ssh_enabled; -1 when no state was read. docs/telemetry.md lists the codes;
// only ever append to them.
var runtimeStateCodes = map[string]int{
	"running": 1, "provisioning": 2, "creating": 3, "starting": 4,
	"paused": 5, "suspended": 5, "shutdown": 6, "stopped": 6,
	"failed": 7, "error": 7, "crashed": 7, "unavailable": 8,
	"deleting": 9, "deleted": 9,
}

func runtimeStateCode(state *runta.RuntimeState) int {
	if state == nil {
		return -1
	}
	code, ok := runtimeStateCodes[state.Status]
	if !ok {
		code = 99
	}
	code *= 100
	if state.Degraded {
		code += 10
	}
	if state.SSHEnabled {
		code++
	}
	return code
}
