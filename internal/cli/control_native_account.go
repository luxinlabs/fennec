package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fennec/internal/cloudops"
	"fennec/internal/control"
	"fennec/internal/setup"
	"os"
	"path/filepath"
	"time"
)

type cachedNativeAccount struct {
	View setup.NativeAccountView
	At   time.Time
}

func (s *daemonServices) nativeAccount(ctx context.Context, raw json.RawMessage) (any, error) {
	var request struct {
		Agent    string `json:"agent"`
		Location string `json:"location"`
		Refresh  bool   `json:"refresh"`
	}
	if json.Unmarshal(raw, &request) != nil || !map[string]bool{"codex": true, "claude": true, "pi": true, "kimi": true, "zcode": true, "cursor": true, "grok": true, "opencode": true, "agy": true}[request.Agent] || (request.Location != "local" && request.Location != "cloud") {
		return nil, &control.Fault{Code: "invalid_params", Message: "Choose an agent and run location"}
	}
	if request.Location == "local" {
		s.nativeAccountMu.Lock()
		if cached, ok := s.nativeAccountCache[request.Agent]; ok && !request.Refresh && time.Since(cached.At) < 30*time.Second {
			s.nativeAccountMu.Unlock()
			return cached.View, nil
		}
		if pending := s.nativeAccountPending[request.Agent]; pending != nil {
			s.nativeAccountMu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-pending:
			}
			s.nativeAccountMu.Lock()
			cached := s.nativeAccountCache[request.Agent]
			s.nativeAccountMu.Unlock()
			return cached.View, nil
		}
		if s.nativeAccountCache == nil {
			s.nativeAccountCache = map[string]cachedNativeAccount{}
		}
		if s.nativeAccountPending == nil {
			s.nativeAccountPending = map[string]chan struct{}{}
		}
		pending := make(chan struct{})
		s.nativeAccountPending[request.Agent] = pending
		s.nativeAccountMu.Unlock()
		source, err := setup.GatherNativeAccounts(ctx, s.home, []string{request.Agent})
		view := setup.NativeAccountFromFiles(request.Agent, source.Files)
		view.Location = "local"
		if err != nil || source.NativeProblems[request.Agent] == "credentials_unavailable" {
			view.Status = "unavailable"
		}
		s.nativeAccountMu.Lock()
		s.nativeAccountCache[request.Agent] = cachedNativeAccount{View: view, At: time.Now()}
		delete(s.nativeAccountPending, request.Agent)
		close(pending)
		s.nativeAccountMu.Unlock()
		return view, nil
	}
	lifecycle, _, epoch, ok := s.account.Session()
	if !ok {
		return nil, &control.Fault{Code: "login_required", Message: "Sign in to Runta first"}
	}
	s.mu.Lock()
	channel, current := s.channel, s.epoch
	s.mu.Unlock()
	if channel == nil || current != epoch {
		return nil, &control.Fault{Code: "not_ready", Message: "Cloud computer is connecting", Retryable: true}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(lifecycle, cancel)
	defer stop()
	transport, err := channel.get(ctx)
	if err != nil {
		return nil, cloudTimeoutFault(ctx, err)
	}
	if !transport.Supports("native_account") {
		return nil, &control.Fault{Code: "not_ready", Message: "Cloud computer is updating", Retryable: true}
	}
	data, err := transport.Operate(ctx, cloudops.Operation{Kind: "native_account", NativeModel: &setup.NativeModelSelection{Agent: request.Agent}})
	if err != nil {
		return nil, cloudTimeoutFault(ctx, err)
	}
	if err = ctx.Err(); err != nil {
		return nil, cloudTimeoutFault(ctx, err)
	}
	return json.RawMessage(data), nil
}

func (s *daemonServices) nativeAccountLogout(ctx context.Context, raw json.RawMessage) (any, error) {
	var request struct {
		Agent    string `json:"agent"`
		Location string `json:"location"`
	}
	if json.Unmarshal(raw, &request) != nil || !map[string]bool{"codex": true, "claude": true, "pi": true, "kimi": true, "zcode": true, "cursor": true, "grok": true, "opencode": true, "agy": true}[request.Agent] || (request.Location != "local" && request.Location != "cloud") {
		return nil, &control.Fault{Code: "invalid_params", Message: "Choose an agent and run location"}
	}
	if request.Location == "local" {
		view, err := setup.ClearLocalNativeAccount(ctx, s.home, request.Agent)
		if errors.Is(err, setup.ErrNativeAccountSignedOut) {
			return nil, &control.Fault{Code: "not_signed_in", Message: "Agent is not signed in"}
		}
		if err != nil {
			return nil, err
		}
		s.nativeAccountMu.Lock()
		if s.nativeAccountCache != nil {
			delete(s.nativeAccountCache, request.Agent)
		}
		s.nativeAccountMu.Unlock()
		return view, nil
	}
	lifecycle, _, epoch, ok := s.account.Session()
	if !ok {
		return nil, &control.Fault{Code: "login_required", Message: "Sign in to Runta first"}
	}
	s.mu.Lock()
	channel, current, user, runtimeID := s.channel, s.epoch, s.user, s.config.RuntimeID
	s.mu.Unlock()
	if channel == nil || current != epoch {
		return nil, &control.Fault{Code: "not_ready", Message: "Cloud computer is connecting", Retryable: true}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(lifecycle, cancel)
	defer stop()
	transport, err := channel.get(ctx)
	if err != nil {
		return nil, cloudTimeoutFault(ctx, err)
	}
	if !transport.Supports("native_account_logout") {
		return nil, &control.Fault{Code: "not_ready", Message: "Cloud computer is updating", Retryable: true}
	}
	data, err := transport.Operate(ctx, cloudops.Operation{Kind: "native_account_logout", NativeModel: &setup.NativeModelSelection{Agent: request.Agent}})
	if err != nil {
		if message := cloudLogoutFault(err); message != "" {
			return nil, &control.Fault{Code: "not_signed_in", Message: message}
		}
		return nil, cloudTimeoutFault(ctx, err)
	}
	if err = ctx.Err(); err != nil {
		return nil, cloudTimeoutFault(ctx, err)
	}
	if user != "" && runtimeID != "" {
		configDir := filepath.Join(s.home, ".config/fennec")
		_ = setup.ClearNativeCloudPreference(configDir, user, runtimeID, request.Agent)
		_ = setup.SetCloudSyncPreference(configDir, user, runtimeID, request.Agent, setup.CloudSyncOptedOut)
	}
	return json.RawMessage(data), nil
}

func cloudLogoutFault(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, setup.ErrNativeAccountSignedOut) {
		return "Agent is not signed in"
	}
	text := err.Error()
	if text == setup.ErrNativeAccountSignedOut.Error() || text == "agent is not signed in" {
		return "Agent is not signed in"
	}
	return ""
}

// nativeAccountCloudSignIn opts the agent into Mac-to-cloud credential sync and
// triggers reconciliation so the current Mac sign-in is copied. Callers that
// need a device-code cloud login use agent.login.start instead.
func (s *daemonServices) nativeAccountCloudSignIn(ctx context.Context, raw json.RawMessage, controller nativeAccountReconciler) (any, error) {
	var request struct {
		Agent string `json:"agent"`
	}
	if json.Unmarshal(raw, &request) != nil || !map[string]bool{"codex": true, "claude": true, "pi": true, "kimi": true, "zcode": true, "cursor": true, "grok": true, "opencode": true, "agy": true}[request.Agent] {
		return nil, &control.Fault{Code: "invalid_params", Message: "Choose an agent"}
	}
	lifecycle, _, epoch, ok := s.account.Session()
	if !ok {
		return nil, &control.Fault{Code: "login_required", Message: "Sign in to Runta first"}
	}
	s.mu.Lock()
	user, runtimeID, current := s.user, s.config.RuntimeID, s.epoch
	s.mu.Unlock()
	if user == "" || runtimeID == "" || current != epoch {
		return nil, &control.Fault{Code: "not_ready", Message: "Cloud computer is connecting", Retryable: true}
	}
	if newDesktopSettings(s.home).value.magpieFor(request.Agent) {
		return nil, &control.Fault{Code: "mode_changed", Message: "Switch off Magpie to connect a native account"}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(lifecycle, cancel)
	defer stop()
	source, err := setup.GatherNativeAccounts(ctx, s.home, []string{request.Agent})
	if err != nil {
		return nil, err
	}
	view := setup.NativeAccountFromFiles(request.Agent, source.Files)
	view.Location = "local"
	if view.Status != "signed_in" {
		if request.Agent == "agy" {
			return nil, &control.Fault{Code: "not_signed_in", Message: "Sign in to Antigravity on this Mac first"}
		}
		return nil, &control.Fault{Code: "device_code_required", Message: "Sign in on the cloud computer"}
	}
	configDir := filepath.Join(s.home, ".config/fennec")
	// The confirmation the panel showed ("Use {account} on your cloud
	// computer?") is consent for this agent's provider.
	if _, err := setup.AllowCloudCredentials(configDir, user, setup.NativeAgentCredentialProviders(source, request.Agent), false); err != nil {
		return nil, err
	}
	if err := setup.SetCloudSyncPreference(configDir, user, runtimeID, request.Agent, setup.CloudSyncOptedIn); err != nil {
		return nil, err
	}
	// Drop a prior isolated cloud login hint so preparation copies into the
	// shared native root.
	_ = setup.ClearNativeCloudPreference(configDir, user, runtimeID, request.Agent)
	if err := os.Remove(checkpointPath(s.home)); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if controller != nil {
		if _, err := controller.Reconcile(ctx); err != nil {
			return nil, err
		}
	}
	view.Location = "cloud"
	return view, nil
}
