package cli

import (
	"context"
	"encoding/json"
	"fennec/internal/cloudtarget"
	"fennec/internal/control"
	"fennec/internal/controlplane"
	"fennec/internal/launcher"
	"fennec/internal/sessionid"
	"fennec/internal/setup"
	"fennec/internal/sshcarrier"
	"fennec/internal/telemetry"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

func (s *daemonServices) handlers(controller *controlplane.Controller) map[string]control.Handler {
	s.mu.Lock()
	s.loginObserver = func(ctx context.Context, runtime string, data []byte) {
		var listing struct {
			Accounts map[string]string `json:"native_accounts"`
		}
		if json.Unmarshal(data, &listing) == nil && len(listing.Accounts) > 0 {
			_ = s.acceptNativeAccounts(ctx, runtime, listing.Accounts, controller)
		}
	}
	s.mu.Unlock()
	return map[string]control.Handler{
		"runtime.metrics": func(ctx context.Context, raw json.RawMessage) (any, error) {
			return s.runtimeMetrics(ctx, raw, controller)
		},
		"agent.account.get":    s.nativeAccount,
		"agent.account.logout": s.nativeAccountLogout,
		"agent.account.cloud_sign_in": func(ctx context.Context, raw json.RawMessage) (any, error) {
			return s.nativeAccountCloudSignIn(ctx, raw, controller)
		},
		"agent.login.start": func(ctx context.Context, raw json.RawMessage) (any, error) {
			return s.nativeLogin(ctx, raw, "start", controller)
		},
		"agent.login.finish": func(ctx context.Context, raw json.RawMessage) (any, error) {
			return s.nativeLogin(ctx, raw, "finish", controller)
		},
		"agent.login.cancel": func(ctx context.Context, raw json.RawMessage) (any, error) {
			return s.nativeLogin(ctx, raw, "cancel", controller)
		},
		"connection.status": func(context.Context, json.RawMessage) (any, error) {
			s.mu.Lock()
			channel := s.channel
			brokerReady := s.brokerReady
			s.mu.Unlock()
			if channel == nil {
				return map[string]any{"ready": false, "generation": 0}, nil
			}
			channel.mu.Lock()
			defer channel.mu.Unlock()
			return map[string]any{"ready": brokerReady && channel.transport != nil && channel.transport.IsReady(), "generation": channel.generation, "connection_started_unix_ms": channel.shared.StartedUnixMS()}, nil
		},
		"sessions.dispatch": s.dispatchSession,
		"sessions.allocate": func(context.Context, json.RawMessage) (any, error) {
			id, err := sessionid.Allocate(s.home)
			return map[string]string{"session_id": id}, err
		},
		"account.logout": func(ctx context.Context, _ json.RawMessage) (any, error) {
			if err := s.account.Logout(ctx); err != nil {
				return nil, err
			}
			if err := sshcarrier.Revoke(s.home); err != nil {
				return nil, err
			}
			// FEN-1084: the window opens on the cached projects and channels
			// of the board this credential last verified; they were this
			// account's.
			s.boardScopes.clear(s.home)
			clearDesktopBoardCaches(s.home)
			if s.chatgpt != nil {
				_ = s.chatgpt.reset()
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if err := launcher.PublishEnabled(filepath.Join(s.home, ".config/fennec/takeover.json"), nil); err != nil {
				return nil, err
			}
			// Signed out, no agent runs in the cloud: the terminal is the
			// user's again until they sign in and the selection returns.
			if executable, err := os.Executable(); err == nil && s.integrationReconciler != nil {
				s.integrationReconciler(s.home, executable, "")
			}
			return s.account.Snapshot(), nil
		},
		"takeover.get": func(context.Context, json.RawMessage) (any, error) {
			return s.publicFields("selected", "active", "broker_ready", "selection_known", "coverage"), nil
		},
		"takeover.routing": s.claimRouting,
		"takeover.set": func(ctx context.Context, raw json.RawMessage) (_ any, resultErr error) {
			started := time.Now()
			defer func() { recordAgentLocation(raw, started, resultErr) }()
			var request struct {
				Agent          string `json:"agent"`
				Enabled        bool   `json:"enabled"`
				Cleanup        bool   `json:"cleanup"`
				ImportProvider bool   `json:"import_provider"`
				ConfirmEnable  bool   `json:"confirm_enable"`
			}
			json.Unmarshal(raw, &request)
			if request.Enabled {
				done := telemetry.BeginOnboarding("agent_enable", request.Agent)
				defer func() { done(resultErr) }()
			}
			_, _, epoch, _ := s.account.Session()
			if request.Enabled && request.ImportProvider && !request.ConfirmEnable {
				return nil, &control.Fault{Code: "consent_required", Message: "Confirm provider synchronization first"}
			}
			if request.Enabled && request.ImportProvider {
				if err := s.importAgentProviderOnDemand(ctx, epoch, request.Agent, controller); err != nil {
					return nil, err
				}
			}
			// A failed credential removal still turns the agent off; the
			// result then says the credentials stayed (FEN-1264).
			var removeErr error
			if !request.Enabled && request.Cleanup {
				removeErr = s.disableAgentCleanup(ctx, epoch, request.Agent, controller)
			}
			defer func() {
				if resultErr == nil && removeErr != nil {
					resultErr = &control.Fault{Code: "provider_remove_failed", Message: "The agent is off, but its credentials could not be removed from the cloud computer: " + removeErr.Error()}
				}
			}()
			if desktop, handled, err := s.setCodexDesktop(raw); handled {
				if err == nil {
					if request.Enabled {
						s.settings.setAgentDisabled(request.Agent, false)
						if request.ConfirmEnable {
							s.settings.markAgentCloudConfirmed(request.Agent)
						}
						if runtime.GOOS == "darwin" {
							go func() { _, _ = initializeDefaultLoginItem(context.Background()) }()
						}
					} else if request.Cleanup {
						s.settings.setAgentDisabled(request.Agent, true)
					}
				}
				return desktop, err
			}
			result, err := s.setTakeover(ctx, raw)
			if err != nil {
				return nil, err
			}
			if request.Enabled {
				s.settings.setAgentDisabled(request.Agent, false)
				if request.ConfirmEnable {
					s.settings.markAgentCloudConfirmed(request.Agent)
				}
				if runtime.GOOS == "darwin" {
					go func() { _, _ = initializeDefaultLoginItem(context.Background()) }()
				}
			} else if request.Cleanup {
				s.settings.setAgentDisabled(request.Agent, true)
			}
			if request.Enabled && (!request.ImportProvider || !newDesktopSettings(s.home).value.magpieFor(request.Agent)) && s.needsPass(request.Agent) {
				// Reconcile queues a follow-up pass when one is running, since that
				// pass may already have captured an inventory without this agent.
				if _, err := controller.Reconcile(ctx); err != nil {
					return nil, err
				}
			} else if request.Enabled {
				go refreshCloudModelCatalog(context.Background(), s, controller, nil)
			}
			return result, nil
		},
		"approvals.list": func(context.Context, json.RawMessage) (any, error) {
			return s.publicFields("approvals", "connector"), nil
		},
		"approvals.decide": s.decide,
		"trust.clear": func(ctx context.Context, _ json.RawMessage) (any, error) {
			return s.decide(ctx, json.RawMessage(`{"action":"clear_trust"}`))
		},
		"model.get":       s.getNativeModels,
		"model.local.get": s.localModel,
		"model.set": func(ctx context.Context, raw json.RawMessage) (any, error) {
			var scope struct {
				Location string `json:"location"`
			}
			if json.Unmarshal(raw, &scope) != nil || (scope.Location != "" && scope.Location != "cloud" && scope.Location != "local") {
				return nil, &control.Fault{Code: "invalid_params", Message: "Choose a run location"}
			}
			var choice struct {
				Agent string `json:"agent"`
				Model string `json:"model"`
			}
			if json.Unmarshal(raw, &choice) != nil {
				return nil, &control.Fault{Code: "invalid_params", Message: "Agent and model required"}
			}
			if !newDesktopSettings(s.home).value.magpieFor(choice.Agent) {
				if scope.Location == "local" {
					return nil, &control.Fault{Code: "unsupported_operation", Message: "Choose the local model in your agent"}
				}
				return s.setNativeModel(ctx, raw)
			}
			if scope.Location == "local" {
				if err := setup.SetLocalMagpieModel(ctx, s.home, choice.Agent, choice.Model); err != nil {
					return nil, err
				}
				return map[string]any{"saved": true, "agent": choice.Agent, "model": choice.Model, "location": "local"}, nil
			}
			return s.setCloudMagpieModel(ctx, controller, choice.Agent, choice.Model)
		},
	}
}

// claimRouting is fen takeover routing: this device takes Device even while
// the current holder is still refreshing its lease.
func (s *daemonServices) claimRouting(context.Context, json.RawMessage) (any, error) {
	s.mu.Lock()
	s.routingClaim = true
	device := s.config.Device
	s.mu.Unlock()
	if device == "" {
		return nil, &control.Fault{Code: "not_ready", Message: "Device is not ready"}
	}
	store := s.verifiedBoard()
	if err := publishBoardRouting(s, store); err != nil {
		return nil, err
	}
	r := store.Routing()
	return map[string]any{"device": r.Device, "lease_at": r.LeaseAt}, nil
}

func (s *daemonServices) setTakeover(ctx context.Context, raw json.RawMessage) (any, error) {
	var request struct {
		Agent   string `json:"agent"`
		Enabled *bool  `json:"enabled"`
	}
	if json.Unmarshal(raw, &request) != nil || !launcher.Supported[request.Agent] || request.Enabled == nil {
		return nil, &control.Fault{Code: "invalid_params", Message: "Supported agent and explicit enabled value required"}
	}
	lifecycle, _, epoch, ok := s.account.Session()
	if !ok {
		return nil, &control.Fault{Code: "login_required", Message: "Sign in first"}
	}
	if lifecycle.Err() != nil {
		return nil, lifecycle.Err()
	}
	s.mu.Lock()
	if s.epoch != epoch || s.config.RuntimeID == "" {
		s.mu.Unlock()
		return nil, &control.Fault{Code: "not_ready", Message: "Prepare the shared runtime first"}
	}
	before := s.selected[request.Agent]
	if *request.Enabled {
		s.selected[request.Agent] = true
	} else {
		delete(s.selected, request.Agent)
	}
	s.reconcileSelectionLocked()
	err := writePublicJSON(cloudtarget.TakeoverPreferencesPath(s.home), map[string]any{"runtime_id": s.config.RuntimeID, "agents": s.config.Selected, "roots": s.config.Roots})
	if err != nil {
		if before {
			s.selected[request.Agent] = true
		} else {
			delete(s.selected, request.Agent)
		}
		s.reconcileSelectionLocked()
		s.mu.Unlock()
		return nil, err
	}
	s.mu.Unlock()
	return s.snapshot(), nil
}

func (s *daemonServices) publicFields(keys ...string) any {
	snapshot, _ := s.snapshot().(map[string]any)
	result := map[string]any{}
	for _, key := range keys {
		if value, ok := snapshot[key]; ok {
			result[key] = value
		}
	}
	return result
}
