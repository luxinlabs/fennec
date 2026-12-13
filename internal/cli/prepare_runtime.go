package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fennec/internal/agent"
	"fennec/internal/cloudops"
	"fennec/internal/cloudtarget"
	"fennec/internal/launchprofile"
	"fennec/internal/runta"
	"fennec/internal/setup"
	"fennec/internal/telemetry"
	"fennec/internal/terminalstream"
	"fmt"
	"golang.org/x/crypto/ssh"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// prepareRuntime is shared by the standalone daemon and the legacy command.
// Its cancellation belongs to the caller's account lifecycle.
type preparationRetainer struct {
	Runtime func(resolvedComputer) error
	// Inventory receives the agents this pass configures once they are fixed.
	Inventory  func([]string)
	Connection func(string, *ssh.Client) bool
	Terminal   func(string, *terminalstream.Transport) bool
}

// preparedAgentIDs keeps the cloud agents worth preparing: those installed on
// this computer, those that always run in the cloud, and those the user
// selected for takeover even when they are not installed here.
func preparedAgentIDs(cloudIDs []string, installed, selected map[string]bool) []string {
	var ids []string
	for _, id := range cloudIDs {
		if len(installed) > 0 && !installed[id] && !selected[id] && id != "cursor" && id != "grok" && id != "opencode" && id != "agy" {
			continue
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		ids = cloudIDs
	}
	return ids
}

// savedTakeoverAgents reads the agents the daemon saved for runtimeID when the
// user chose them for takeover. A selection saved for another computer is
// ignored, as the daemon does when it restores the same file.
func savedTakeoverAgents(path, runtimeID string) map[string]bool {
	saved, ok := cloudtarget.ReadTakeoverPreferences(path, runtimeID)
	if !ok {
		return nil
	}
	selected := make(map[string]bool, len(saved.Agents))
	for _, id := range saved.Agents {
		selected[id] = true
	}
	return selected
}

func prepareRuntime(ctx context.Context, computer cloudComputer, output io.Writer, retain ...preparationRetainer) error {
	started := time.Now()
	defer launchprofile.Begin("prepare.total")()
	ctx, cancelPreparation := context.WithCancel(ctx)
	defer cancelPreparation()
	home, err := os.UserHomeDir()
	if err != nil {
		return wrapPreparationStep("prepare_precheck", "internal", "", err)
	}
	executable, err := os.Executable()
	if err != nil {
		return wrapPreparationStep("prepare_precheck", "internal", "", err)
	}
	artifacts := artifactsDir(executable)
	// The signed-in person's own git identity, for commits on the runtime.
	gitIdentity := setup.LocalGitIdentity(ctx, home)
	prefs := newDesktopSettings(home).value
	// A self-hosted computer runs the cloud image in a container, with no
	// systemd to keep Magpie running, so Magpie is not available on it: its
	// agents use their own accounts whatever the Mac's Magpie setting says,
	// and nothing is installed, started or health-checked there (FEN-1352).
	_, selfHosted := computer.(selfHostedComputer)
	if selfHosted {
		prefs.Magpie = false
	}
	magpie := prefs.Magpie
	// FEN-902: the cloud computer always runs Magpie. The owner agent answers
	// only through it, and it serves the native sign-ins the Mac uploads, so a
	// Mac without Magpie (magpie false: agents keep their own accounts) still
	// installs, starts and health-checks the cloud gateway. A checkpoint from
	// a runtime prepared without it fails that check, so an upgraded Mac
	// prepares again and uploads its sign-ins once.
	gateway := !selfHosted
	if selfHosted {
		log.Printf("session preparation: Magpie is not available on a self-hosted computer; agents use their own accounts")
	}
	go setup.PrewarmNativeEnvironment(ctx)
	discoveredInstalled := map[string]bool{}
	for _, item := range agent.PanelCatalog(agent.Discover()) {
		if item.Cloud && item.Installed {
			discoveredInstalled[item.ID] = true
		}
	}
	// The selection belongs to the verified computer, so the prepared inventory
	// is fixed in the verified callback below. Until then use the default one.
	allIDs := agent.CloudAgentIDs()
	agentVersions := func(ids []string) []setup.Agent {
		versions := make([]setup.Agent, 0, len(ids))
		for _, id := range ids {
			versions = append(versions, setup.Agent{ID: id, Version: "latest"})
		}
		return versions
	}
	ids := preparedAgentIDs(allIDs, discoveredInstalled, nil)
	versions := agentVersions(ids)
	allRoutes := make([]setup.AgentRoute, len(allIDs))
	localReady := make(chan struct{})
	go func() {
		defer close(localReady)
		defer launchprofile.Begin("prepare.local_routes")()
		var workers sync.WaitGroup
		for i, id := range allIDs {
			workers.Add(1)
			go func(i int, version setup.Agent) {
				defer workers.Done()
				if prefs.magpieFor(version.ID) {
					allRoutes[i] = setup.ConfiguredAgentRoutes(home, []setup.Agent{version})[0]
					if allRoutes[i].Problem == "local_gateway_not_found" {
						allRoutes[i].Problem = "model_selection_required"
					}
				} else {
					allRoutes[i] = setup.AgentRoute{Agent: version.ID}
				}
			}(i, setup.Agent{ID: id, Version: "latest"})
		}
		workers.Wait()
	}()
	var recorded bytes.Buffer
	output = io.MultiWriter(output, &recorded)
	scope := computer.Scope()
	stageStarted, previousStage := time.Now(), "local_inputs"
	finishStage := func() {
		log.Printf("session preparation stage=%s elapsed_ms=%d total_ms=%d", previousStage, time.Since(stageStarted).Milliseconds(), time.Since(started).Milliseconds())
	}
	defer func() { finishStage() }()
	emit := func(stage, id, status string) {
		finishStage()
		stageStarted, previousStage = time.Now(), stage
		json.NewEncoder(output).Encode(map[string]string{"type": "runtime_progress", "stage": stage, "runtime_id": id, "status": status})
	}
	timingStep := func(step string) {
		json.NewEncoder(output).Encode(map[string]string{"type": "preparation_progress", "stage": step})
	}
	failStep := func(step, id, status string, conn *ssh.Client, err error) error {
		if err == nil {
			return nil
		}
		if setup.HerdrUpdateRequired(&setup.StepError{Step: step, Err: err}) {
			status = setup.HerdrUpdateRequiredStatus
		}
		reportPreparationFailure(ctx, home, conn, buildPreparationFailure(home, step, id, err))
		finishStage()
		stageStarted, previousStage = time.Now(), "failed"
		json.NewEncoder(output).Encode(map[string]string{
			"type":         "runtime_progress",
			"stage":        "failed",
			"runtime_id":   id,
			"status":       status,
			"failure_step": step,
		})
		return &setup.StepError{Step: step, Err: err}
	}
	emit("allocating", "", "")
	var inputs preparationInputs
	inputsReady := make(chan struct{})
	connectDone := launchprofile.Begin("prepare.connect")
	connection, runtime, err := computer.Resolve(ctx, emit, func(resolved resolvedComputer) error {
		if previous := setup.LoadCloudCredentialConsent(credentialConsentDir(home), resolved.Owner); previous.RuntimeID != resolved.ID && len(previous.Grants) > 0 {
			// The Mac's sign-ins stop syncing until the owner confirms again
			// for this computer; say so, or an empty model list has no cause
			// in the log (FEN-1264).
			log.Printf("session preparation: cloud computer %s replaced %s; %d provider grant(s) need a new confirmation", resolved.ID, previous.RuntimeID, len(previous.Grants))
		}
		if err := setup.BindCloudCredentialConsent(credentialConsentDir(home), resolved.Owner, resolved.ID); err != nil {
			return err
		}

		if len(retain) == 1 && retain[0].Runtime != nil {
			if err := retain[0].Runtime(resolved); err != nil {
				return err
			}
		}
		ids = preparedAgentIDs(allIDs, discoveredInstalled, savedTakeoverAgents(computer.TakeoverPreferencesPath(), resolved.ID))
		versions = agentVersions(ids)
		if len(retain) == 1 && retain[0].Inventory != nil {
			retain[0].Inventory(ids)
		}
		go func(owner, id string, ids []string, versions []setup.Agent) {
			defer close(inputsReady)
			select {
			case <-ctx.Done():
				inputs.err = ctx.Err()
				return
			case <-localReady:
			}
			localRoutes := make([]setup.AgentRoute, 0, len(ids))
			for _, want := range ids {
				for i, candidate := range allIDs {
					if candidate == want {
						localRoutes = append(localRoutes, allRoutes[i])
					}
				}
			}
			inputs = gatherPreparationInputs(ctx, home, scope, owner, id, artifacts, prefs, ids, versions, localRoutes, gitIdentity)
		}(resolved.Owner, resolved.ID, ids, versions)
		return nil
	})
	if err != nil {
		reason := err.Error()
		if runta.BillingRestricted(err) {
			reason = "billing_restricted"
		}
		return failStep("resolve", runtime.ID, reason, nil, err)
	}
	connectDone()
	retained := false
	if len(retain) == 1 && retain[0].Connection != nil {
		retained = retain[0].Connection(runtime.ID, connection)
	}
	defer func() {
		if !retained {
			connection.Close()
		}
	}()
	// The local connector needs authenticated runtime SSH, not agent or
	// model readiness. Publish this independently so model setup failures
	// cannot prevent the user's computer from reconnecting.
	json.NewEncoder(output).Encode(map[string]string{"type": "connector_ready", "runtime_id": runtime.ID})
	var resident *terminalstream.Transport
	startResident := func(ctx context.Context, command string) error {
		defer launchprofile.Begin("prepare.resident")()
		transport, err := terminalstream.ProbeSSHContext(ctx, connection, command)
		if err == nil {
			err = transport.Ready(ctx)
		}
		if err == nil && !retain[0].Terminal(runtime.ID, transport) {
			err = fmt.Errorf("prepared terminal handoff no longer valid")
		}
		if err != nil {
			if transport != nil {
				transport.Close()
			}
			log.Printf("session preparation startResident failed: %s", setup.SanitizeFailureText(err.Error(), 512))
			cleanCtx, cleanCancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			_ = setup.ExecPublicCheck(cleanCtx, connection, `rm -f "$HOME/.local/fennec/bin"/.terminal-* "$HOME/.local/fennec/terminal"/*/.upload-*`)
			cleanCancel()
			return err
		}
		resident = transport
		log.Printf("session preparation resident ready elapsed_ms=%d", time.Since(started).Milliseconds())
		launchprofile.Record("prepare.sessions_ready", started, time.Since(started))
		return nil
	}
	installation, installationErr := installationFingerprint(home, scope, runtime.ID, withGitIdentity(versions, gitIdentity), artifacts)
	// A creating runtime has no installed terminal yet. Do not spend a full
	// resident-probe timeout and cleanup round trip proving that absence.
	if !runtime.Fresh && retained && retain[0].Terminal != nil && installationErr == nil {
		if command, err := setup.InstalledTerminalCommand(artifacts, terminalstream.ProtocolVersion); err == nil {
			check, cancel := context.WithTimeout(ctx, 3*time.Second)
			err = startResident(check, command)
			cancel()
			if err == nil {
				json.NewEncoder(output).Encode(map[string]string{"type": "shared_services_ready", "runtime_id": runtime.ID})
			}
		}
	}
	select {
	case <-inputsReady:
	case <-ctx.Done():
		return ctx.Err()
	}
	if inputs.err != nil {
		step := "prepare_precheck"
		var se *setup.StepError
		if errors.As(inputs.err, &se) && se.Step != "" {
			step = se.Step
		}
		return failStep(step, runtime.ID, "runtime_preparation_failed", nil, inputs.err)
	}
	nativeRequest, routes, plugins := inputs.native, inputs.routes, inputs.plugins
	gatewayFingerprint := gatewayPreparationFingerprint(scope, runtime.ID)
	fingerprint, fingerprintErr := inputs.fingerprint, inputs.fingerprintErr
	cacheStatus := func(result string) {
		data, _ := json.Marshal(map[string]any{"result": result, "changed_inputs": inputs.changedInputs, "previous_inputs_known": inputs.hasPreviousInputs})
		_ = os.WriteFile(filepath.Join(home, ".config/fennec/preparation-cache-status.json"), data, 0600)
	}
	cacheStatus("inputs_changed_or_no_checkpoint")
	healthCheck := func(ctx context.Context, fingerprint string, agents []string, marker string, magpie bool) error {
		var transport preparationHealthTransport
		if resident != nil {
			transport = resident
		}
		return checkPreparedRuntime(ctx, transport, setup.PreparationHealth{Fingerprint: fingerprint, Agents: agents, Marker: marker, Magpie: magpie}, func(ctx context.Context, script string) error {
			return setup.ExecPublicCheck(ctx, connection, script)
		})
	}
	publishCheckpoint := func(checkpoint preparationCheckpoint) error {
		script := strings.ReplaceAll(installationMarkerScript(checkpoint.Fingerprint), "prepared-installation", "prepared-runtime")
		if err := setup.ExecPublicCheck(ctx, connection, script); err != nil {
			return err
		}
		return savePreparationCheckpoint(home, checkpoint)
	}
	if fingerprintErr == nil {
		if checkpoint, ok := readPreparationCheckpoint(home, fingerprint); ok {
			check, cancel := context.WithTimeout(ctx, 5*time.Second)
			healthDone := launchprofile.Begin("prepare.health")
			var err error
			if resident == nil && retained && retain[0].Terminal != nil {
				var transport *terminalstream.Transport
				transport, err = terminalstream.ProbeSSHContext(check, connection, checkpointTerminalCommandForMarker(fingerprint, ids, "prepared-runtime", gateway))
				if err == nil {
					err = transport.Ready(check)
				}
				if err == nil && !retain[0].Terminal(runtime.ID, transport) {
					err = fmt.Errorf("prepared terminal handoff no longer valid")
				}
				if err != nil && transport != nil {
					transport.Close()
				}
			} else {
				err = healthCheck(check, fingerprint, ids, "prepared-runtime", gateway)
			}
			healthDone()
			cancel()
			if err == nil {
				cacheStatus("hit")
				// Migrate an older checkpoint only after its complete fingerprint
				// and live remote health have both been verified.
				if checkpoint.ConfigurationFingerprint == "" || checkpoint.GatewayFingerprint == "" {
					checkpoint.ConfigurationFingerprint = inputs.configurationFingerprint
					checkpoint.GatewayFingerprint = gatewayFingerprint
					_ = savePreparationCheckpoint(home, checkpoint)
				}
				json.NewEncoder(output).Encode(map[string]string{"type": "connector_ready", "runtime_id": runtime.ID})
				for _, event := range checkpoint.Events {
					json.NewEncoder(output).Encode(event)
				}
				timingStep("finalize_preparation")
				return nil
			}
			cacheStatus("remote_health_failed")
		}
	} else {
		cacheStatus("fingerprint_failed")
	}
	installationReady := false
	if installationErr == nil && installationCheckpointMatches(home, installation) {
		check, cancel := context.WithTimeout(ctx, 5*time.Second)
		if resident == nil && retained && retain[0].Terminal != nil {
			installationReady = startResident(check, checkpointTerminalCommandForMarker(installation, nil, "prepared-installation", false)) == nil
		} else {
			installationReady = healthCheck(check, installation, nil, "prepared-installation", false) == nil
		}
		cancel()
	}
	if installationReady {
		cacheStatus("installation_hit_configuration_changed")
	}
	if !installationReady {
		replaceConnection := func(next *ssh.Client) {
			if resident != nil {
				resident.Close()
				resident = nil
			}
			previous := connection
			previousRetained := retained
			connection = next
			retained = false
			if len(retain) == 1 && retain[0].Connection != nil {
				retained = retain[0].Connection(runtime.ID, next)
			}
			if previous != nil && (!previousRetained || !retained) {
				previous.Close()
			}
		}
		err := runShellCheckWithRetry(
			ctx,
			connection,
			func(stepCtx context.Context, client *ssh.Client) error {
				return setup.Exec(stepCtx, client, shellCheckScript)
			},
			func(stepCtx context.Context) (*ssh.Client, error) {
				return computer.Reconnect(stepCtx, runtime.ID)
			},
			replaceConnection,
			shellCheckRetryBackoffs,
		)
		if err != nil {
			return failStep("shell_check", runtime.ID, "shell check failed", connection, err)
		}
	}
	json.NewEncoder(output).Encode(map[string]string{"type": "connector_ready", "runtime_id": runtime.ID})
	// Fast ~5s onboarding critical path: verify guest capacity, start Herdr session
	// daemon, and upload static Go fennec-terminal concurrently. Node.js and the
	// primary onboarding agent CLIs (Codex, Claude Code) start warming in the
	// background here without blocking session readiness.
	var preinstall *earlyPreinstall
	var preCtx context.Context
	if !installationReady {
		var cancelPreinstall context.CancelFunc
		preCtx, cancelPreinstall = context.WithCancel(ctx)
		preinstall = startEarlyPreinstall(
			preCtx,
			ids,
			func(stepCtx context.Context) error {
				return setup.Exec(stepCtx, connection, setup.NodeSetupScript)
			},
			func(stepCtx context.Context, a setup.Agent) error {
				return installAgentBounded(stepCtx, connection, a)
			},
		)
		defer func() {
			cancelPreinstall()
			preinstall.wait()
		}()
		emit("installing_session_service", runtime.ID, "")
		installDone := launchprofile.Begin("prepare.install")
		type setupStep struct {
			reason string
			stage  string
			run    func(context.Context) error
		}
		coreSteps := []setupStep{
			{"cloud resource allocation has not taken effect", "capacity", func(stepCtx context.Context) error {
				return setup.Exec(stepCtx, connection, setup.GuestCapacityScript)
			}},
			{"session service reconciliation failed", "herdr", func(stepCtx context.Context) error {
				return setup.ReconcileHerdr(stepCtx, connection)
			}},
			{"Go terminal service installation failed", "terminal_binary", func(stepCtx context.Context) error {
				return setup.InstallTerminalBinary(stepCtx, connection, artifactsDir(executable))
			}},
		}
		if gitIdentity.Valid() {
			coreSteps = append(coreSteps, setupStep{"git identity setup failed", "git_identity", func(stepCtx context.Context) error {
				script, err := setup.GitIdentityScript(gitIdentity)
				if err == nil {
					err = setup.Exec(stepCtx, connection, script)
				}
				// Commits can still pass an identity explicitly; never block the
				// computer, the session service or any agent on this step.
				if err != nil {
					log.Printf("session preparation git identity: %v", err)
				}
				return nil
			}})
		}
		stepCtx, cancelSteps := context.WithCancel(ctx)
		var stepWG sync.WaitGroup
		var stepMu sync.Mutex
		var firstErr error
		var firstReason string
		var firstStep string
		for _, step := range coreSteps {
			stepWG.Add(1)
			go func(st setupStep) {
				defer stepWG.Done()
				started := time.Now()
				defer func() {
					log.Printf("session preparation install=%s elapsed_ms=%d", st.stage, time.Since(started).Milliseconds())
				}()
				defer launchprofile.Begin("prepare.install." + st.stage)()
				if runErr := st.run(stepCtx); runErr != nil {
					stepMu.Lock()
					if firstErr == nil {
						firstErr = runErr
						firstReason = st.reason
						firstStep = st.stage
						cancelSteps()
					}
					stepMu.Unlock()
				}
			}(step)
		}
		stepWG.Wait()
		installDone()
		cancelSteps()
		if firstErr != nil {
			return failStep(firstStep, runtime.ID, firstReason, connection, firstErr)
		}
	}
	if retained && retain[0].Terminal != nil && resident == nil {
		start, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := startResident(start, fmt.Sprintf(`"$HOME/.local/fennec/bin/fennec-terminal" serve --protocol=%d`, terminalstream.ProtocolVersion))
		cancel()
		if err != nil {
			return failStep("start_resident", runtime.ID, "session service startup failed", connection, err)
		}
	}
	if resident != nil {
		// Ownership, host key, protocol, and service readiness are verified.
		// Existing sessions retain their own configuration and may reattach now;
		// new launches remain gated by the route results published below.
		json.NewEncoder(output).Encode(map[string]string{"type": "shared_services_ready", "runtime_id": runtime.ID})
	}
	if fingerprintErr == nil && installationErr == nil {
		// An executable update does not invalidate already-applied credentials.
		// Core installation above still runs; independently check the previous
		// configuration marker, all agent binaries, and the gateway before reuse.
		checkpoint, ok := reusableConfigurationCheckpoint(ctx, home, inputs.configurationFingerprint, func(ctx context.Context, previous string) error {
			return healthCheck(ctx, previous, ids, "prepared-runtime", gateway)
		})
		if ok {
			checkpoint.Fingerprint = fingerprint
			checkpoint.GatewayFingerprint = gatewayFingerprint
			if err := publishCheckpoint(checkpoint); err != nil {
				return err
			}
			if setup.ExecPublicCheck(ctx, connection, installationMarkerScript(installation)) == nil {
				_ = writePublicJSON(installationCheckpointPath(home), map[string]string{"fingerprint": installation})
			}
			cacheStatus("configuration_reused_after_installation")
			for _, event := range checkpoint.Events {
				json.NewEncoder(output).Encode(event)
			}
			return nil
		}
	}
	// Overlap remaining eligible agent installs with Magpie setup and
	// credential sync now that coreSteps and shared_services_ready are done
	// and the checkpoint fast path did not match (FEN-1292).
	if preinstall != nil {
		var remaining []string
		for _, route := range routes {
			if route.Problem != "" {
				continue
			}
			if prefs.magpieFor(route.Agent) && inputs.credentials.routeBlocked(route.Model) {
				continue
			}
			remaining = append(remaining, route.Agent)
		}
		preinstall.startRemaining(preCtx, remaining)
	}
	// gatewayUp is false only when a Mac without Magpie could not install the
	// cloud gateway (a computer without a persistent systemd user manager,
	// or a failed download). Its agents still run on their own accounts, so
	// preparation goes on, but it is not checkpointed: the next start tries
	// the gateway again. With Magpie on the Mac the agents need it: fail.
	gatewayUp := true
	if gateway {
		gatewayReady := reusableGatewayCheckpoint(ctx, home, gatewayFingerprint, func(ctx context.Context, marker string) error {
			return healthCheck(ctx, marker, nil, "prepared-runtime", true)
		})
		if !gatewayReady {
			emit("installing_magpie", runtime.ID, "")
			if err = setup.Exec(ctx, connection, setup.MagpieSetupScript); err != nil {
				if magpie {
					return failStep("install_magpie", runtime.ID, "model gateway setup failed", connection, err)
				}
				gatewayUp = false
				log.Printf("session preparation: model gateway setup failed; agents keep their own accounts: %v", err)
			}
			if gatewayUp {
				emit("starting_magpie", runtime.ID, "")
				if err = setup.Exec(ctx, connection, setup.MagpieServiceScript); err != nil {
					if magpie {
						return failStep("start_magpie", runtime.ID, "model gateway startup failed", connection, err)
					}
					gatewayUp = false
					log.Printf("session preparation: model gateway startup failed; agents keep their own accounts: %v", err)
				}
			}
			err = nil
		} else {
			launchprofile.Record("prepare.gateway_reused", time.Now(), 0)
		}
	}
	configureRoute := func(ctx context.Context, route setup.AgentRoute) ([]setup.RouteResult, error) {
		// Confirmation may arrive while an unrelated CLI is downloading. Read
		// its current choice and grant, not the snapshot taken before the click.
		fresh, err := setup.ApplyModelPreferences(credentialConsentDir(home), inputs.credentials.user, []setup.AgentRoute{route})
		if err != nil {
			return nil, err
		}
		route = fresh[0]
		consent := credentialScope{consent: setup.LoadCloudCredentialConsent(credentialConsentDir(home), inputs.credentials.user)}
		if consent.routeBlocked(route.Model) {
			return []setup.RouteResult{{Agent: route.Agent, Model: route.Model, Status: "consent_required"}}, nil
		}
		if route.Problem != "" {
			return []setup.RouteResult{{Agent: route.Agent, Model: route.Model, Status: route.Problem}}, nil
		}
		if resident == nil || !resident.Supports("reconcile_routes") {
			return setup.ReconcileRoutes(ctx, connection, []setup.AgentRoute{route})
		}
		raw, err := resident.Operate(ctx, cloudops.Operation{Kind: "reconcile_routes", Routes: []setup.AgentRoute{route}})
		if err != nil {
			return nil, err
		} // Never replay an uncertain mutation on another channel.
		return setup.DecodeRouteResults(raw, []setup.AgentRoute{route})
	}
	emit("migrating_credentials", runtime.ID, "")
	accountsDone := launchprofile.Begin("prepare.accounts.sync")
	importStarted, magpieStores := time.Now(), 0
	accounts, err := func() (setup.ModelAccountsResult, error) {
		request := nativeRequest
		var err error
		if magpie {
			request, err = setup.GatherModelAccountsRequest(home, plugins, ids)
			request.Files = inputs.credentials.magpieFiles(request.Files)
			magpieStores = len(request.Files)
			request.NativeFiles = nativeRequest.Files
			request.NativeProblems = nativeRequest.NativeProblems
			request.NativeAgents = prefs.nativeAgents(ids)
		}
		if err != nil {
			return setup.ModelAccountsResult{}, err
		}
		request.DeferCatalog = resident != nil && resident.Supports("deferred_catalog") && resident.Supports("model_catalog")
		// Keep credentials within the existing bounded frame size. Large stores
		// select authenticated stdin before any mutation; never retry on error.
		return syncPreparedAccounts(ctx, request, resident != nil && resident.Supports("model_accounts") && resident.Supports("native_accounts"), func(ctx context.Context, operation cloudops.Operation) (json.RawMessage, error) {
			return resident.Operate(ctx, operation)
		}, func(ctx context.Context, request setup.ModelAccountsRequest) (setup.ModelAccountsResult, error) {
			request.DeferCatalog = false
			return setup.SyncModelAccountsRequest(ctx, connection, request)
		})
	}()
	accountsDone()
	recordCredentialImport(importStarted, err, nativeRequest, magpieStores, accounts)
	if err != nil {
		return failStep("sync_accounts", runtime.ID, err.Error(), connection, err)
	}
	// Provider sync consent: the cloud keeps only allowed providers in use.
	// A cloud computer that cannot prune yet keeps what it has; the next
	// preparation asks again. Never a reason to fail preparation.
	if ready, pruneErr := pruneCloudCredentials(ctx, home, inputs.credentials.user, ids, resident != nil && resident.Supports("cloud_credential_prune_scoped"), func(ctx context.Context, operation cloudops.Operation) (json.RawMessage, error) {
		return resident.Operate(ctx, operation)
	}); pruneErr != nil {
		log.Printf("session preparation: credential removal pending: %v", pruneErr)
	} else {
		for id, ok := range ready {
			if !ok {
				if accounts.NativeReady == nil {
					accounts.NativeReady = map[string]bool{}
				}
				accounts.NativeReady[id] = false
			}
		}
	}
	blocked := map[string]bool{}
	for _, id := range inputs.credentials.blocked {
		blocked[id] = true
	}
	emit("configuring_routes", runtime.ID, "")
	// A credential changed on both computers that neither side could confirm
	// usable stays as it is on each; the next sync decides. Diagnostics only.
	for _, name := range accounts.NativeDeferred {
		agent, _, _ := strings.Cut(name, "/")
		launchprofile.Record("prepare.accounts.credential_deferred."+agent, time.Now(), 0)
	}
	for _, phase := range []string{"credentials", "plugins", "identity", "catalog", "inventory"} {
		elapsed, ok := accounts.Timings[phase]
		if !ok {
			continue
		}
		// Remote durations observed at receipt, not synchronized cross-host spans.
		launchprofile.Record("prepare.accounts.remote."+phase, time.Now(), time.Duration(elapsed*float64(time.Millisecond)))
	}
	if accounts.CatalogAvailable {
		data, _ := json.Marshal(accounts.Models)
		catCtx, catCancel := context.WithTimeout(ctx, 2*time.Second)
		catalog, _ := setup.LocalGatewayCatalog(catCtx, home)
		catCancel()
		catJSON, _ := json.Marshal(catalog)
		json.NewEncoder(output).Encode(map[string]string{"type": "model_catalog", "models": string(data), "catalog": string(catJSON)})
	}
	results := []setup.RouteResult{}
	json.NewEncoder(output).Encode(map[string]string{"type": "shared_services_ready", "runtime_id": runtime.ID})
	if !magpie {
		for _, route := range routes {
			st := "credentials_required"
			if nativeRequest.NativeProblems[route.Agent] != "" {
				st = nativeRequest.NativeProblems[route.Agent]
			}
			if blocked[route.Agent] {
				st = "consent_required"
			}
			if accounts.NativeReady[route.Agent] {
				st = "configured"
			}
			// Authentication alone does not prove the agent binary is present.
			// Publish success early only for the verified existing inventory.
			if st == "configured" && !accounts.AvailableAgents[route.Agent] {
				continue
			}
			results = append(results, setup.RouteResult{Agent: route.Agent, Status: st})
		}
	}
	initialResults, _ := json.Marshal(results)
	json.NewEncoder(output).Encode(map[string]string{"type": "route_results", "runtime_id": runtime.ID, "results": string(initialResults)})
	// Unlock the main workspace UI right away (~5s end-to-end onboarding!) while
	// Node.js and missing agent CLIs finish warming up asynchronously below.
	if !magpie {
		earlyStatus := "ready"
		for _, result := range results {
			if !stablePreparedRoute(result.Status) && result.Status != "credentials_unavailable" {
				earlyStatus = "agents_need_attention"
				break
			}
		}
		emit("agents_installed", runtime.ID, earlyStatus)
	}
	var deferredCatalog <-chan map[string]string
	if accounts.CatalogDeferred && resident != nil && resident.Supports("model_catalog") {
		catalogResult := make(chan map[string]string, 1)
		deferredCatalog = catalogResult
		go func() {
			defer close(catalogResult)
			catalogCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			raw, err := resident.Operate(catalogCtx, cloudops.Operation{Kind: "model_catalog"})
			cancel()
			var models []string
			if err == nil {
				err = json.Unmarshal(raw, &models)
			}
			if err != nil {
				// Without this the Menubar waits on an empty model picker
				// forever (FEN-1182): say why, so it can offer a retry.
				catalogResult <- map[string]string{"type": "model_catalog", "runtime_id": runtime.ID, "error": err.Error()}
				return
			}
			data, _ := json.Marshal(models)
			catCtx, catCancel := context.WithTimeout(ctx, 2*time.Second)
			catalog, _ := setup.LocalGatewayCatalog(catCtx, home)
			catCancel()
			catJSON, _ := json.Marshal(catalog)
			catalogResult <- map[string]string{"type": "model_catalog", "models": string(data), "catalog": string(catJSON)}
		}()
	}
	if !installationReady {
		nodeDone := launchprofile.Begin("prepare.install.node")
		timingStep("install_node")
		if preinstall != nil {
			err = preinstall.waitNode(ctx)
		} else {
			err = setup.Exec(ctx, connection, setup.NodeSetupScript)
		}
		nodeDone()
		if err != nil {
			return failStep("install_node", runtime.ID, "Node setup failed", connection, err)
		}
		if installationErr == nil && setup.ExecPublicCheck(ctx, connection, installationMarkerScript(installation)) == nil {
			_ = writePublicJSON(installationCheckpointPath(home), map[string]string{"fingerprint": installation})
		}
	}
	timingStep("install_agents")
	// Resolve local prerequisites before the download queue. Re-read the
	// preferences and grants because Confirm may have happened during setup.
	routes, err = setup.ApplyModelPreferences(credentialConsentDir(home), inputs.credentials.user, routes)
	if err != nil {
		return failStep("route_prerequisites", runtime.ID, "Cannot read model preferences", connection, err)
	}
	currentConsent := credentialScope{consent: setup.LoadCloudCredentialConsent(credentialConsentDir(home), inputs.credentials.user)}
	for i := range routes {
		if prefs.magpieFor(routes[i].Agent) && currentConsent.routeBlocked(routes[i].Model) {
			routes[i].Problem = "consent_required"
		}
	}
	err = prepareAgentsIndependently(ctx, versions, routes,
		func(ctx context.Context, a setup.Agent) (err error) {
			started := time.Now()
			defer func() {
				log.Printf("session preparation agent=%s step=install elapsed_ms=%d error=%v", a.ID, time.Since(started).Milliseconds(), err)
			}()
			if accounts.AvailableAgents[a.ID] {
				launchprofile.Record("prepare.binary_reused."+a.ID, time.Now(), 0)
				return nil
			}
			if handled, waitErr := preinstall.waitAgent(ctx, a.ID); handled {
				if waitErr == nil {
					launchprofile.Record("prepare.binary_reused."+a.ID, time.Now(), 0)
				}
				return waitErr
			}
			defer launchprofile.Begin("prepare.binary_ensure." + a.ID)()
			return installAgentBounded(ctx, connection, a)
		},
		func(ctx context.Context, route setup.AgentRoute) ([]setup.RouteResult, error) {
			defer launchprofile.Begin("prepare.route." + route.Agent)()
			if !prefs.magpieFor(route.Agent) {
				status := "credentials_required"
				if nativeRequest.NativeProblems[route.Agent] != "" {
					status = nativeRequest.NativeProblems[route.Agent]
				}
				if blocked[route.Agent] {
					status = "consent_required"
				}
				if accounts.NativeReady[route.Agent] {
					status = "configured"
				}
				return []setup.RouteResult{{Agent: route.Agent, Status: status}}, nil
			}
			return configureRoute(ctx, route)
		},
		func(one []setup.RouteResult) {
			results = updatePreparedRoutes(results, one)
			encodedResults, _ := json.Marshal(results)
			json.NewEncoder(output).Encode(map[string]string{"type": "route_results", "runtime_id": runtime.ID, "results": string(encodedResults)})
		})
	if err != nil {
		return failStep("install_agents", runtime.ID, err.Error(), connection, err)
	}

	if magpie {
		timingStep("recover_routes")
		results, err = recoverRoutes(ctx, routes, results, 30*time.Second,
			func(ctx context.Context, route setup.AgentRoute) ([]setup.RouteResult, error) {
				return configureRoute(ctx, route)
			}, func(current []setup.RouteResult) {
				encoded, _ := json.Marshal(current)
				json.NewEncoder(output).Encode(map[string]string{"type": "route_results", "runtime_id": runtime.ID, "results": string(encoded)})
			})
		if err != nil {
			return failStep("recover_routes", runtime.ID, err.Error(), connection, err)
		}
	}
	status := "routes_configured_inference_pending"
	for _, result := range results {
		if result.Status != "configured" {
			status = "model_routes_need_attention"
			break
		}
	}
	if !magpie {
		status = "ready"
		for _, result := range results {
			if !stablePreparedRoute(result.Status) && result.Status != "credentials_unavailable" {
				status = "agents_need_attention"
				break
			}
		}
	}
	if deferredCatalog != nil {
		timingStep("refresh_model_catalog")
		select {
		case event := <-deferredCatalog:
			// The early read can precede native sign-in/CLI installation. Do
			// not publish that empty snapshot after minutes of preparation.
			models := refreshPreparedCatalog(event, func() (json.RawMessage, error) {
				refreshCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				defer cancel()
				return resident.Operate(refreshCtx, cloudops.Operation{Kind: "model_catalog"})
			})
			available := map[string]bool{}
			for _, model := range models {
				available[model] = true
			}
			for _, result := range results {
				if result.Status != "model_unavailable" || !available[result.Model] {
					continue
				}
				for _, route := range routes {
					if route.Agent != result.Agent || inputs.credentials.routeBlocked(route.Model) {
						continue
					}
					if updated, err := configureRoute(ctx, route); err == nil {
						results = updatePreparedRoutes(results, updated)
					}
				}
			}
			if len(models) > 0 {
				encoded, _ := json.Marshal(results)
				json.NewEncoder(output).Encode(map[string]string{"type": "route_results", "runtime_id": runtime.ID, "results": string(encoded)})
			}
			if event != nil {
				json.NewEncoder(output).Encode(event)
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	timingStep("save_preparation_checkpoint")
	cacheable := fingerprintErr == nil && len(results) > 0 && gatewayUp
	for _, result := range results {
		if !stablePreparedRoute(result.Status) {
			cacheable = false
		}
	}
	if cacheable {
		checkpoint := preparationCheckpoint{Fingerprint: fingerprint, ConfigurationFingerprint: inputs.configurationFingerprint, GatewayFingerprint: gatewayFingerprint}
		decoder := json.NewDecoder(bytes.NewReader(recorded.Bytes()))
		catalogFailed := false
		for {
			var event map[string]string
			if decoder.Decode(&event) != nil {
				break
			}
			if event["type"] == "model_catalog" && event["error"] != "" {
				// A cached failure would bring the empty model picker back.
				catalogFailed = true
				continue
			}
			if event["type"] == "model_catalog" || event["type"] == "shared_services_ready" || event["stage"] == "agents_installed" {
				checkpoint.Events = append(checkpoint.Events, event)
			}
		}
		encoded, _ := json.Marshal(results)
		checkpoint.Events = append(checkpoint.Events, map[string]string{"type": "route_results", "runtime_id": runtime.ID, "results": string(encoded)}, map[string]string{"type": "runtime_progress", "stage": "agents_installed", "runtime_id": runtime.ID, "status": status})
		// Publish only after complete preparation; a missing marker forces repair.
		if !catalogFailed {
			_ = publishCheckpoint(checkpoint)
		}
	}
	emit("agents_installed", runtime.ID, status)
	timingStep("finalize_preparation")
	return nil
}

// Missing or non-portable local credentials are stable user configuration,
// not a reason to repeat cloud installation. Source changes are fingerprinted
// before cache lookup; completed cloud logins invalidate the checkpoint.
func stablePreparedRoute(status string) bool {
	switch status {
	case "configured", "model_selection_required", "local_gateway_not_found", "unsupported_agent",
		"credentials_required", "local_provider_unavailable", "local_credential_command":
		return true
	}
	return false
}

const shellCheckScript = "test -d / && command -v sh >/dev/null"

// shellCheckRetryBackoffs defines the short local retry delays for transient
// SSH network failures during shell_check so a brief drop reconnects in-step
// instead of restarting the whole preparation pass (FEN-1216).
var shellCheckRetryBackoffs = []time.Duration{
	500 * time.Millisecond,
	1500 * time.Millisecond,
}

func isRetryableShellCheckError(err error) bool {
	if err == nil {
		return false
	}
	switch telemetry.ErrorKind(err) {
	case "network", "timeout":
		return true
	default:
		return false
	}
}

func runShellCheckWithRetry(
	ctx context.Context,
	conn *ssh.Client,
	exec func(context.Context, *ssh.Client) error,
	reconnect func(context.Context) (*ssh.Client, error),
	onReconnect func(*ssh.Client),
	backoffs []time.Duration,
) error {
	err := exec(ctx, conn)
	if err == nil || !isRetryableShellCheckError(err) || ctx.Err() != nil {
		return err
	}
	for i, delay := range backoffs {
		log.Printf("session preparation shell_check retry=%d/%d backoff_ms=%d err=%s", i+1, len(backoffs), delay.Milliseconds(), setup.SanitizeFailureText(err.Error(), 256))
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		} else if ctx.Err() != nil {
			return ctx.Err()
		}
		next, reconnectErr := reconnect(ctx)
		if reconnectErr != nil {
			err = reconnectErr
			if !isRetryableShellCheckError(err) || ctx.Err() != nil {
				return err
			}
			continue
		}
		conn = next
		if onReconnect != nil {
			onReconnect(next)
		}
		err = exec(ctx, conn)
		if err == nil || !isRetryableShellCheckError(err) || ctx.Err() != nil {
			return err
		}
	}
	return err
}

// artifactsDir is where the Linux terminal service binaries the cloud
// computer receives live: the app bundle's Resources, or for the standalone
// fen CLI (install.sh puts fen in <prefix>/bin) <prefix>/share/fennec (FEN-540).
func artifactsDir(executable string) string {
	bundle := filepath.Join(filepath.Dir(executable), "..", "Resources")
	if _, err := os.Stat(filepath.Join(bundle, "fennec-terminal-linux-amd64")); err == nil {
		return bundle
	}
	standalone := filepath.Join(filepath.Dir(executable), "..", "share", "fennec")
	if _, err := os.Stat(filepath.Join(standalone, "fennec-terminal-linux-amd64")); err == nil {
		return standalone
	}
	return bundle
}
