package cli

import (
	"context"
	"fennec/internal/launchprofile"
	"fennec/internal/setup"
	"path/filepath"
)

type preparationInputs struct {
	native                   setup.ModelAccountsRequest
	credentials              credentialScope
	routes                   []setup.AgentRoute
	plugins                  []setup.ModelPlugin
	fingerprint              string
	configurationFingerprint string
	changedInputs            []string
	hasPreviousInputs        bool
	fingerprintErr           error
	err                      error
}

// withGitIdentity adds a known git identity to fingerprint inputs, so a changed
// identity prepares the runtime again. Without one the inputs, and so existing
// checkpoints, stay exactly as they were.
func withGitIdentity(inputs any, identity setup.GitIdentity) any {
	if !identity.Valid() {
		return inputs
	}
	return []any{inputs, identity}
}

// This runs only after EnsureShared has authenticated the runtime's owner, but
// overlaps its remaining SSH/API work. No credentials are sent to the cloud here.
func gatherPreparationInputs(ctx context.Context, home, token, owner, runtimeID, artifacts string, prefs desktopPreferences, ids []string, versions []setup.Agent, localRoutes []setup.AgentRoute, gitIdentity setup.GitIdentity) (inputs preparationInputs) {
	inputs.routes = localRoutes
	magpie := prefs.Magpie
	nativeAgents := prefs.nativeAgents(ids)
	configDir := filepath.Join(home, ".config/fennec")
	cloudAccounts := setup.NativeCloudPreferences(configDir, owner, runtimeID)
	setup.MigrateCloudSyncPreferences(configDir, owner, runtimeID, home)
	var sourceIDs []string
	for _, id := range ids {
		if prefs.magpieFor(id) {
			sourceIDs = append(sourceIDs, id)
			continue
		}
		// Isolated cloud sign-ins keep their own credentials; Mac copy is
		// opt-in only (ShouldSyncAgentToCloud).
		if cloudAccounts[id] {
			continue
		}
		if setup.ShouldSyncAgentToCloud(configDir, owner, runtimeID, home, id) {
			sourceIDs = append(sourceIDs, id)
		}
	}
	finish := launchprofile.Begin("prepare.native_gather")
	inputs.native, inputs.err = setup.GatherAgentAccounts(ctx, home, sourceIDs, magpie, nativeAgents)
	finish()
	inputs.native.Agents = ids
	if inputs.err != nil {
		inputs.err = wrapPreparationStep("prepare_credentials", "credential_gather_failed", "", inputs.err)
		return
	}
	if magpie {
		inputs.routes, inputs.err = setup.ApplyModelPreferences(filepath.Join(home, ".config/fennec"), owner, localRoutes)
		if inputs.err != nil {
			inputs.err = wrapPreparationStep("route_prerequisites", "configuration_failed", "", inputs.err)
			return
		}
		if prefs.magpieFor("zcode") {
			if inputs.err = setup.PrepareZCodeRoutes(ctx, home, inputs.routes); inputs.err != nil {
				inputs.err = wrapPreparationStep("route_prerequisites", "configuration_failed", "", inputs.err)
				return
			}
		}
		inputs.plugins, inputs.err = setup.DesiredModelPlugins(home)
		if inputs.err == nil {
			inputs.routes, inputs.err = setup.WithAgentReasoning(inputs.routes, inputs.native)
		}
		if inputs.err != nil {
			inputs.err = wrapPreparationStep("route_prerequisites", "configuration_failed", "", inputs.err)
			return
		}
		var served []setup.AgentRoute
		for _, route := range inputs.routes {
			if prefs.magpieFor(route.Agent) {
				served = append(served, route)
			}
		}
		inputs.native, inputs.credentials = scopeCloudCredentials(home, owner, inputs.native, served, true)
		parts := []any{versions, inputs.routes, inputs.plugins, inputs.native, inputs.credentials.fingerprint()}
		if gitIdentity.Valid() {
			parts = append(parts, gitIdentity)
		}
		if len(nativeAgents) > 0 {
			// Only a per-agent choice changes existing fingerprints.
			parts = append(parts, nativeAgents)
		}
		inputs.fingerprint, inputs.configurationFingerprint, inputs.fingerprintErr = preparationFingerprints(home, token, runtimeID, parts, artifacts, true)
	} else {
		inputs.native, inputs.credentials = scopeCloudCredentials(home, owner, inputs.native, nil, false)
		inputs.fingerprint, inputs.configurationFingerprint, inputs.fingerprintErr = preparationFingerprints(home, token, runtimeID, withGitIdentity([]any{versions, inputs.native, inputs.credentials.fingerprint()}, gitIdentity), artifacts, false)
	}
	inputs.changedInputs, inputs.hasPreviousInputs = recordPreparationInputs(home, token, runtimeID, magpie, nativeAgents, versions, inputs.routes, inputs.plugins, inputs.native)
	return
}
