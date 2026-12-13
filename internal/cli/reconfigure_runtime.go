package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fennec/internal/agent"
	"fennec/internal/cloudops"
	"fennec/internal/cloudstate"
	"fennec/internal/setup"
	"io"
	"log"
	"path/filepath"
	"sync"
	"time"
)

func (s *daemonServices) reconfigureExisting(ctx context.Context, epoch uint64, output io.Writer) (bool, error) {
	preparationStarted := time.Now()
	timings := map[string]float64{}
	phase := time.Now()
	mark := func(name string) {
		now := time.Now()
		timings[name] = float64(now.Sub(phase).Microseconds()) / 1000
		phase = now
	}
	s.mu.Lock()
	channel, user, runtimeID, current := s.channel, s.user, s.config.RuntimeID, s.epoch
	s.mu.Unlock()
	if channel == nil || user == "" || runtimeID == "" || current != epoch {
		return false, nil
	}
	fail := func(step, code, fallbackKind string, err error) (bool, error) {
		if err == nil {
			return true, nil
		}
		wrapped := wrapPreparationStep(step, code, fallbackKind, err)
		if errors.Is(err, cloudstate.ErrDisabled) || errors.Is(err, context.Canceled) {
			return true, wrapped
		}
		actualStep := step
		var se *setup.StepError
		if errors.As(wrapped, &se) && se.Step != "" {
			actualStep = se.Step
		}
		reportPreparationFailure(ctx, s.home, nil, buildPreparationFailure(s.home, actualStep, runtimeID, wrapped))
		_ = json.NewEncoder(output).Encode(map[string]string{
			"type":         "runtime_progress",
			"stage":        "failed",
			"runtime_id":   runtimeID,
			"status":       "runtime_preparation_failed",
			"failure_step": actualStep,
		})
		return true, wrapped
	}
	if err := cloudstate.New(s.home).Check(user); err != nil {
		return fail("prepare_precheck", "cloud_disabled", "unavailable", err)
	}
	transport, err := channel.get(ctx)
	if err != nil {
		return fail("reconfigure_channel", "channel_unavailable", "unavailable", err)
	}
	if err = transport.Ready(ctx); err != nil {
		return fail("reconfigure_channel", "channel_not_ready", "unavailable", err)
	}
	if !transport.Supports("reconfigure_runtime") {
		return false, nil
	}
	mark("transport_ready")
	prefs := newDesktopSettings(s.home).value
	magpie := prefs.Magpie
	ids := agent.CloudAgentIDs()
	s.setInventory(epoch, true, ids)
	nativeAgents := prefs.nativeAgents(ids)
	sourceIDs := ids
	{
		sourceIDs = nil
		configDir := filepath.Join(s.home, ".config/fennec")
		cloud := setup.NativeCloudPreferences(configDir, user, runtimeID)
		setup.MigrateCloudSyncPreferences(configDir, user, runtimeID, s.home)
		for _, id := range ids {
			if prefs.magpieFor(id) {
				sourceIDs = append(sourceIDs, id)
				continue
			}
			if cloud[id] {
				continue
			}
			if setup.ShouldSyncAgentToCloud(configDir, user, runtimeID, s.home, id) {
				sourceIDs = append(sourceIDs, id)
			}
		}
	}
	prepareStarted := time.Now()
	var native setup.ModelAccountsRequest
	var nativeElapsed float64
	request := setup.RuntimeConfiguration{}
	jobs := []func(context.Context) error{func(ctx context.Context) error {
		started := time.Now()
		var err error
		native, err = setup.GatherAgentAccounts(ctx, s.home, sourceIDs, magpie, nativeAgents)
		nativeElapsed = float64(time.Since(started).Microseconds()) / 1000
		return wrapPreparationStep("reconfigure_credentials", "credential_gather_failed", "", err)
	}}
	if magpie {
		jobs = append(jobs, func(ctx context.Context) error {
			routes := []setup.AgentRoute{}
			for _, id := range ids {
				if prefs.magpieFor(id) {
					routes = append(routes, setup.AgentRoute{Agent: id})
				}
			}
			routes, err := setup.ApplyModelPreferences(filepath.Join(s.home, ".config/fennec"), user, routes)
			if err != nil {
				mark("local_routes")
				return wrapPreparationStep("reconfigure_config", "configuration_failed", "", err)
			}
			var workers sync.WaitGroup
			for i, route := range routes {
				if route.Model != "" {
					continue
				}
				workers.Add(1)
				go func(i int, id string) {
					defer workers.Done()
					routes[i] = setup.ConfiguredAgentRoutes(s.home, []setup.Agent{{ID: id, Version: "latest"}})[0]
				}(i, route.Agent)
			}
			workers.Wait()
			if err := setup.PrepareZCodeRoutes(ctx, s.home, routes); err != nil {
				return wrapPreparationStep("reconfigure_config", "configuration_failed", "", err)
			}
			mark("local_routes")
			plugins, err := setup.DesiredModelPlugins(s.home)
			mark("plugins")
			if err != nil {
				return wrapPreparationStep("reconfigure_config", "configuration_failed", "", err)
			}
			request.Accounts, err = setup.GatherModelAccountsRequest(s.home, plugins, ids)
			mark("gateway_accounts")
			if err != nil {
				return wrapPreparationStep("reconfigure_credentials", "credential_gather_failed", "", err)
			}
			request.Routes = routes
			return nil
		})
	}
	if err := gatherConfigurationInputs(ctx, jobs...); err != nil {
		return fail("reconfigure_config", "configuration_failed", "", err)
	}
	timings["native_accounts"] = nativeElapsed
	timings["local_prepare_wall"] = float64(time.Since(prepareStarted).Microseconds()) / 1000
	phase = time.Now()
	native.Agents = ids
	// Provider sync consent: only allowed providers in use leave this Mac.
	// A Magpie route whose provider waits for consent is not configured.
	var scope credentialScope
	native, scope = scopeCloudCredentials(s.home, user, native, request.Routes, magpie)
	if magpie {
		request.Accounts.Files = scope.magpieFiles(request.Accounts.Files)
		request.Routes = routesWithConsent(request.Routes, scope)
	}
	if magpie {
		request.Accounts.NativeFiles = native.Files
		request.Accounts.NativeProblems = native.NativeProblems
		request.Accounts.NativeAgents = nativeAgents
	} else {
		request.Accounts = native
	}
	if err := request.Validate(); err != nil {
		log.Printf("cloud configuration: request rejected before send: %v", err)
		return fail("reconfigure_config", "invalid_params", "invalid", err)
	}
	data, wireTimings, err := transport.OperateMeasured(ctx, cloudops.Operation{Kind: "reconfigure_runtime", Configuration: &request})
	mark("remote_round_trip")
	for name, value := range wireTimings {
		timings["transport_"+name] = value
	}
	if err != nil {
		return fail("reconfigure_remote", "configuration_failed", "", err)
	}
	result, err := setup.DecodeRuntimeConfigurationResult(data, request)
	if err != nil {
		return fail("reconfigure_remote", "configuration_failed", "invalid", err)
	}
	if err = ctx.Err(); err != nil {
		return fail("reconfigure_remote", "", "", err)
	}
	if result.NeedsSetup {
		// The full preparation that follows takes its own inventory.
		s.setInventory(epoch, true, nil)
		return false, nil
	}
	s.mu.Lock()
	valid := s.epoch == epoch && s.config.RuntimeID == runtimeID
	s.mu.Unlock()
	if !valid {
		return true, context.Canceled
	}
	ready, pruneErr := pruneCloudCredentials(ctx, s.home, user, ids, transport.Supports("cloud_credential_prune_scoped"), transport.Operate)
	if pruneErr != nil {
		log.Printf("cloud configuration: credential removal pending: %v", pruneErr)
	}
	blocked := map[string]bool{}
	for _, id := range scope.blocked {
		blocked[id] = true
	}
	for i, route := range result.Routes {
		if ok, pruned := ready[route.Agent]; pruned && !ok && !prefs.magpieFor(route.Agent) && route.Status == "configured" {
			result.Routes[i].Status = "credentials_required"
		}
		if blocked[route.Agent] && result.Routes[i].Status != "configured" {
			result.Routes[i].Status = "consent_required"
		}
	}
	// A newer user choice is already queued by the controller. Do not publish
	// readiness for the superseded mode while that choice is being applied.
	if !newDesktopSettings(s.home).value.sameMagpie(prefs) {
		return true, nil
	}
	emit := func(event map[string]string) error {
		raw, _ := json.Marshal(event)
		var decoded map[string]json.RawMessage
		_ = json.Unmarshal(raw, &decoded)
		s.preserveDirectRoutes(epoch, preparationStarted, decoded)
		if err := json.NewEncoder(output).Encode(decoded); err != nil {
			return err
		}
		s.runtimeEvent(epoch, decoded)
		return nil
	}
	if magpie {
		models, _ := json.Marshal(result.Models)
		catCtx, catCancel := context.WithTimeout(ctx, 2*time.Second)
		catalog, _ := setup.LocalGatewayCatalog(catCtx, s.home)
		catCancel()
		catJSON, _ := json.Marshal(catalog)
		if err = emit(map[string]string{"type": "model_catalog", "models": string(models), "catalog": string(catJSON), "runtime_id": runtimeID}); err != nil {
			return fail("reconfigure_publish", "internal", "", err)
		}
	}
	routes, _ := json.Marshal(result.Routes)
	if err = emit(map[string]string{"type": "route_results", "results": string(routes), "runtime_id": runtimeID}); err != nil {
		return fail("reconfigure_publish", "internal", "", err)
	}
	mark("publish")
	profile, _ := json.Marshal(map[string]any{"local_ms": timings, "remote_ms": result.Timings})
	if err = emit(map[string]string{"type": "configuration_profile", "timings": string(profile), "runtime_id": runtimeID}); err != nil {
		return fail("reconfigure_publish", "internal", "", err)
	}
	if err = emit(map[string]string{"type": "runtime_progress", "stage": "agents_installed", "status": "ready", "runtime_id": runtimeID}); err != nil {
		return fail("reconfigure_publish", "internal", "", err)
	}
	return true, nil
}

func routesWithConsent(routes []setup.AgentRoute, scope credentialScope) []setup.AgentRoute {
	result := append([]setup.AgentRoute(nil), routes...)
	for i, route := range result {
		// Keep the complete inventory required by RuntimeConfiguration.Validate.
		// The cloud skips blocked routes without rejecting the allowed ones.
		if scope.routeBlocked(route.Model) {
			result[i].Problem = "consent_required"
		}
	}
	return result
}
