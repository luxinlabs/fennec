package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fennec/internal/cloudops"
	"fennec/internal/control"
	"fennec/internal/setup"
	"strings"
)

func (s *daemonServices) getNativeModels(ctx context.Context, raw json.RawMessage) (any, error) {
	return s.nativeModelOperation(ctx, raw, "native_models")
}
func (s *daemonServices) setNativeModel(ctx context.Context, raw json.RawMessage) (any, error) {
	return s.nativeModelOperation(ctx, raw, "native_model_set")
}
func (s *daemonServices) nativeModelOperation(ctx context.Context, raw json.RawMessage, kind string) (any, error) {
	var choice setup.NativeModelSelection
	if json.Unmarshal(raw, &choice) != nil {
		return nil, &control.Fault{Code: "invalid_params", Message: "Choose an agent"}
	}
	operation := cloudops.Operation{Kind: kind, NativeModel: &choice}
	if err := operation.Validate(); err != nil {
		return nil, &control.Fault{Code: "invalid_params", Message: err.Error()}
	}
	lifecycle, _, epoch, ok := s.account.Session()
	if !ok {
		return nil, &control.Fault{Code: "login_required", Message: "Sign in first"}
	}
	s.mu.Lock()
	channel, current := s.channel, s.epoch
	s.mu.Unlock()
	if channel == nil || current != epoch {
		return nil, &control.Fault{Code: "not_ready", Message: "Cloud computer is connecting", Retryable: true}
	}
	if newDesktopSettings(s.home).value.magpieFor(choice.Agent) {
		return nil, &control.Fault{Code: "mode_changed", Message: "Model settings changed; reopen the agent"}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(lifecycle, cancel)
	defer stop()
	transport, err := channel.get(ctx)
	if err != nil {
		return nil, modelFault(ctx, err)
	}
	if !transport.Supports(kind) {
		return nil, &control.Fault{Code: "not_ready", Message: "Cloud computer is updating", Retryable: true}
	}
	result, err := transport.Operate(ctx, operation)
	if err != nil {
		return nil, modelFault(ctx, err)
	}
	if err = ctx.Err(); err != nil {
		return nil, modelFault(ctx, err)
	}
	return json.RawMessage(result), nil
}

func cloudDeadlineFault(ctx context.Context, err error) *control.Fault {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || (ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded)) {
		return &control.Fault{Code: "timeout", Message: "Cloud computer did not answer in time; try again", Retryable: true, Cause: err}
	}
	return nil
}

func cloudTimeoutFault(ctx context.Context, err error) error {
	if fault := cloudDeadlineFault(ctx, err); fault != nil {
		return fault
	}
	return err
}

// modelFault gives a failure of the cloud computer's model operation its
// reason. A plain error would reach the person as the generic "control
// operation failed"; a deadline expiry becomes a retryable timeout fault,
// while a cancelled request stays as it is.
func modelFault(ctx context.Context, err error) error {
	if fault := cloudDeadlineFault(ctx, err); fault != nil {
		return fault
	}
	if ctx.Err() != nil {
		return err
	}
	return &control.Fault{Code: "model_failed", Message: strings.Join(strings.Fields(err.Error()), " "), Cause: err}
}
