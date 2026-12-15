package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fennec/internal/account"
	"fennec/internal/agent"
	"fennec/internal/audit"
	"fennec/internal/cloudtarget"
	"fennec/internal/connectivity"
	"fennec/internal/control"
	"fennec/internal/guardian"
	"fennec/internal/launcher"
	"fennec/internal/launchprofile"
	"fennec/internal/localssh"
	"fennec/internal/runta"
	"fennec/internal/sandbox"
	"fennec/internal/telemetry"
	"fennec/internal/terminalstream"
	"fmt"
	"golang.org/x/crypto/ssh"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// daemonServices owns the account-scoped processes. UI clients never own these
// contexts, pipes, credentials, preferences or reconnect timers.
type daemonServices struct {
	directRoutes                               map[string]directRouteUpdate
	preparationUsableStarted                   time.Time
	preparationUsableEpoch                     uint64
	boardScopes                                rememberedBoardScopes
	boardCore                                  *boardLocalCore
	boardCloudWrites                           atomic.Uint64
	auditStore                                 *audit.Store
	fenbase                                    *fenbaseControl
	settings                                   *desktopSettings
	sandboxPolicy                              func() sandbox.Policy
	network                                    *connectivity.Monitor
	nativeLoginMu                              sync.Mutex
	loginObserver                              func(context.Context, string, []byte)
	nativeAccountMu                            sync.Mutex
	nativeAccountCache                         map[string]cachedNativeAccount
	nativeAccountPending                       map[string]chan struct{}
	metricsAPIMu                               sync.Mutex
	metricsRuntimeID                           string
	metricsRefresh                             *runtimeMetricsAPIRefresh
	metricsMinMiB                              uint64
	metricsCurMiB                              uint64
	metricsMaxMiB                              uint64
	metricsVCPUs                               int
	metricsCache                               map[string]any
	metricsCacheAt                             time.Time
	metricsDemandAt                            time.Time
	metricsWake                                chan struct{}
	channel                                    *terminalChannel
	channelSet                                 chan struct{}
	onRuntimeDeleted                           func(ctx context.Context, epoch uint64, owner, runtimeID string) error
	transferSlots                              chan struct{}
	syncMigrationRuntime                       string
	syncMigrationCancel                        context.CancelFunc
	initializeMu                               sync.Mutex
	user                                       string
	mu                                         sync.Mutex
	home                                       string
	account                                    *account.Manager
	epoch                                      uint64
	ctx                                        context.Context
	cancel                                     context.CancelFunc
	workers                                    sync.WaitGroup
	config                                     brokerConfiguration
	selected                                   map[string]bool
	routingClaim                               bool
	ready                                      map[string]bool
	preparing                                  bool
	inventory                                  map[string]bool
	brokerRunning, brokerReady, connectorReady bool
	// liveCredentials is the running native credential sync, for an
	// explicit import to resend an agent's sign-in at once (FEN-1264).
	liveCredentials       *credentialSync
	connectorCancel       context.CancelFunc
	connectorAddress      string
	connectorInput        *io.PipeWriter
	decisionMu            sync.Mutex
	linkCancel            context.CancelFunc
	linkAddress           string
	approvals             map[string]localssh.Event
	approvalOrder         []string
	status                map[string]string
	coverage              map[string]string
	entryQueue            chan string
	entryPending          map[string]bool
	entryInstaller        func(context.Context, string) (string, error)
	integrationReconciler func(string, string, string)
	trustWait             chan bool
	permissions           *localssh.Broker
	relayDrain            *localssh.RelayDrain
	relayMetrics          *localssh.RelayLinkMetrics
	// relayPause carries the runtime's paused or stopped state from the shared
	// cloud connection's reconnects to the Relay link (FEN-1367).
	relayPause *localssh.RuntimePause
	hookLeases map[string]hookLease
	chatgpt    *chatgptBridge
}

func newDaemonServices(home string, account *account.Manager, monitors ...*connectivity.Monitor) *daemonServices {
	executable, _ := os.Executable()
	var network *connectivity.Monitor
	if len(monitors) > 0 {
		network = monitors[0]
	}
	return &daemonServices{network: network, home: home, account: account, integrationReconciler: reconcileTerminalIntegrationOnSelection, entryInstaller: func(ctx context.Context, id string) (string, error) {
		return installManagedEntryAt(ctx, executable, id)
	}}
}

func (s *daemonServices) setFenbase(fb *fenbaseControl) {
	s.mu.Lock()
	s.fenbase = fb
	s.mu.Unlock()
}

func (s *daemonServices) activeFenbase() *fenbaseControl {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fenbase
}
func writePublicJSON(path string, value any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".state-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

// user is supplied only from EnsureShared's freshly verified runtime owner.
func (s *daemonServices) initialize(lifecycle context.Context, computer cloudComputer, epoch uint64, user string) error {
	s.initializeMu.Lock()
	defer s.initializeMu.Unlock()
	if lifecycle.Err() != nil {
		return lifecycle.Err()
	}
	if user == "" {
		return fmt.Errorf("verified account identity required")
	}
	s.mu.Lock()
	if s.epoch == epoch && s.ctx != nil {
		matches := s.user == user
		s.mu.Unlock()
		if !matches {
			return fmt.Errorf("account identity changed within lifecycle")
		}
		return nil
	}
	old := s.cancel
	oldUser := s.user
	s.mu.Unlock()
	if old != nil {
		old()
		s.workers.Wait()
	}
	if s.chatgpt != nil && oldUser != "" && oldUser != user {
		_ = s.chatgpt.reset()
	}
	directory := filepath.Join(s.home, ".config/fennec/ssh")
	if err := localssh.BindOwner(directory, user); err != nil {
		return err
	}
	deviceFile := filepath.Join(directory, "device_id")
	device, err := os.ReadFile(deviceFile)
	if os.IsNotExist(err) {
		var nonce [16]byte
		if _, err = rand.Read(nonce[:]); err != nil {
			return err
		}
		device = []byte(hex.EncodeToString(nonce[:]))
		err = os.WriteFile(deviceFile, device, 0600)
	}
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(lifecycle)
	s.mu.Lock()
	s.epoch = epoch
	s.user = user
	s.ctx = ctx
	s.cancel = cancel
	token := ""
	if managed, ok := computer.(runtaComputer); ok {
		token = managed.token
	}
	s.config = brokerConfiguration{Network: s.network, Computer: computer, Token: token, Device: strings.TrimSpace(string(device)), Socket: filepath.Join(s.home, ".config/fennec/ipc/launch.sock"), AutoProjects: true}
	s.selected = map[string]bool{}
	s.ready = map[string]bool{}
	s.approvals = map[string]localssh.Event{}
	s.hookLeases = map[string]hookLease{}
	s.approvalOrder = nil
	s.status = map[string]string{"stage": "connecting"}
	controllerOnly := s.isControllerOnly()
	if controllerOnly {
		s.status = map[string]string{"stage": "disabled", "detail": "controller-only"}
	}
	s.coverage = map[string]string{}
	s.entryQueue = make(chan string, 8)
	s.entryPending = map[string]bool{}
	s.brokerRunning = false
	s.channel = nil
	s.relayPause.Observe(false)
	s.transferSlots = nil
	s.syncMigrationRuntime = ""
	s.syncMigrationCancel = nil
	s.brokerReady = false
	s.connectorReady = false
	s.connectorCancel = nil
	s.connectorAddress = ""
	s.connectorInput = nil
	s.linkAddress = ""
	s.linkCancel = nil
	if !controllerOnly {
		s.startConnectorLocked()
	}
	s.mu.Unlock()
	s.workers.Add(1)
	go func() { defer s.workers.Done(); s.runEntryRepair(ctx, epoch) }()
	s.workers.Add(1)
	go func() { defer s.workers.Done(); s.runMetricsCollector(ctx, epoch) }()
	s.workers.Add(1)
	go func() { defer s.workers.Done(); s.runRuntimePresence(ctx, epoch) }()
	s.workers.Add(1)
	go func() { defer s.workers.Done(); s.runCredentialSync(ctx, epoch) }()
	s.startMagpieCredentialSync(ctx, epoch)
	return nil
}
func (s *daemonServices) prepare(ctx context.Context, principal account.Principal, output io.Writer) error {
	lifecycle, _, epoch, ok := s.account.Session()
	if !ok {
		return wrapPreparationStep("prepare_precheck", "login_required", "auth", fmt.Errorf("login required"))
	}
	computer, err := newCloudComputer(s.home, principal, true)
	if err != nil {
		return wrapPreparationStep("prepare_precheck", "not_signed_in", "auth", err)
	}
	s.mu.Lock()
	s.preparationUsableStarted, s.preparationUsableEpoch = time.Now(), epoch
	if s.epoch == epoch && s.brokerReady {
		s.recordPreparationUsableLocked(epoch)
	}
	s.mu.Unlock()
	s.setInventory(epoch, true, nil)
	defer s.setInventory(epoch, false, nil)
	s.mu.Lock()
	deadChannel := s.epoch == epoch && s.channel != nil && s.channel.needsRecovery()
	owner, runtimeID := s.user, s.config.RuntimeID
	s.mu.Unlock()
	if deadChannel && owner != "" && runtimeID != "" {
		if err := s.quiesceCloud(ctx, owner, runtimeID, epoch); err != nil {
			if strings.Contains(err.Error(), "identity changed") {
				return wrapPreparationStep("prepare_precheck", "account_changed", "conflict", err)
			}
			return wrapPreparationStep("prepare_precheck", "cloud_quiesce_failed", "unavailable", err)
		}
	}
	if handled, err := s.reconfigureExisting(ctx, epoch, output); handled {
		return err
	}
	configurationMode := newDesktopSettings(s.home).value
	preparationStarted := time.Now()
	events := &serviceEvents{emit: func(event map[string]json.RawMessage) {
		if ctx.Err() == nil && newDesktopSettings(s.home).value.sameMagpie(configurationMode) {
			s.preserveDirectRoutes(epoch, preparationStarted, event)
			json.NewEncoder(output).Encode(event)
			s.runtimeEvent(epoch, event)
		}
	}}
	return prepareRuntime(ctx, computer, events, preparationRetainer{Runtime: func(resolved resolvedComputer) error {
		if err := s.initialize(lifecycle, computer, epoch, resolved.Owner); err != nil {
			return err
		}
		if s.chatgpt != nil {
			_ = s.chatgpt.bind(resolved.Owner, resolved.ID)
		}
		return nil
	}, Inventory: func(ids []string) {
		s.setInventory(epoch, true, ids)
	}, Connection: func(runtimeID string, connection *ssh.Client) bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.epoch != epoch || s.ctx == nil || s.ctx.Err() != nil || s.brokerRunning {
			return false
		}
		if s.config.PreparedSSH != nil {
			s.config.PreparedSSH.Close()
		}
		s.config.PreparedSSH = connection
		s.config.PreparedTerminal = nil
		s.config.PreparedRuntimeID = runtimeID
		owner := s.ctx
		s.workers.Add(1)
		go func() { defer s.workers.Done(); <-owner.Done(); connection.Close() }()
		return true
	}, Terminal: func(runtimeID string, transport *terminalstream.Transport) bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.epoch != epoch || s.ctx == nil || s.ctx.Err() != nil || s.brokerRunning || s.config.PreparedRuntimeID != runtimeID {
			return false
		}
		s.config.PreparedTerminal = transport
		return true
	}})
}

func (s *daemonServices) recordPreparationUsableLocked(epoch uint64) {
	if s.preparationUsableStarted.IsZero() || s.preparationUsableEpoch != epoch {
		return
	}
	telemetry.Record("preparation_usable", telemetry.Fields{"duration_ms": time.Since(s.preparationUsableStarted).Milliseconds()})
	s.preparationUsableStarted = time.Time{}
}

// setInventory records whether a preparation pass is running and the agents it
// has fixed for configuration. A nil ids means the pass has not taken its
// inventory yet, or that none is running.
func (s *daemonServices) setInventory(epoch uint64, preparing bool, ids []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.epoch != epoch {
		return
	}
	s.preparing = preparing
	s.inventory = nil
	if ids != nil {
		s.inventory = make(map[string]bool, len(ids))
		for _, id := range ids {
			s.inventory[id] = true
		}
	}
}

// needsPass reports whether enabling agent requires another preparation. A
// running pass decides by its own inventory, since the readiness published by
// an earlier pass says nothing about what this one will configure. With no
// pass running, readiness already published is enough.
func (s *daemonServices) needsPass(agent string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.preparing {
		return !s.inventory[agent]
	}
	return !s.ready[agent]
}

func decodeText(event map[string]json.RawMessage, key string) string {
	var value string
	json.Unmarshal(event[key], &value)
	return value
}
func (s *daemonServices) runtimeEvent(epoch uint64, event map[string]json.RawMessage) {
	kind := decodeText(event, "type")
	if kind == "preparation_progress" {
		return
	}
	runtimeID := decodeText(event, "runtime_id")
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.epoch != epoch || s.ctx == nil || s.ctx.Err() != nil {
		return
	}
	if kind == "runtime_progress" && decodeText(event, "stage") == "replacing" {
		s.config.RuntimeID = ""
		s.config.PreparedRuntimeID = ""
	}
	if runtimeID != "" && s.config.RuntimeID == "" {
		s.config.RuntimeID = runtimeID
		if saved, ok := cloudtarget.ReadTakeoverPreferences(cloudtarget.TakeoverPreferencesPath(s.home), runtimeID); ok {
			for _, id := range saved.Agents {
				if launcher.Supported[id] {
					s.selected[id] = true
				}
			}
			s.config.Roots = saved.Roots
		} else {
			// A cloud computer this Mac never chose agents for starts with
			// none: a replacement does not inherit the old one's Run in cloud
			// (its provider consent is gone too), so Get started asks again.
			s.selected = map[string]bool{}
			s.config.Roots = nil
		}
		// Outside s.mu: settings.update takes s.mu while holding its own lock.
		if settings, home := s.settings, s.home; settings != nil {
			go func() {
				if settings.bindOnboardingRuntime(runta.ActiveEnvironment(home).Name, runtimeID) {
					log.Printf("onboarding: cloud computer %s is new to this Mac; Get started and agent confirmations start over", runtimeID)
				}
			}()
		}
	}
	switch kind {
	case "connector_ready":
		if s.isControllerOnly() {
			return
		}
		s.connectorReady = true
		s.startLinkLocked()
	case "runtime_progress":
		_ = writePublicJSON(filepath.Join(s.home, ".config/fennec/preparation.json"), event)
	case "route_results":
		var routes []struct {
			Agent  string `json:"agent"`
			Status string `json:"status"`
		}
		data := []byte(decodeText(event, "results"))
		if json.Unmarshal(data, &routes) == nil {
			s.ready = map[string]bool{}
			for _, route := range routes {
				if route.Status == "configured" {
					s.ready[route.Agent] = true
				}
			}
			_ = writePublicJSON(filepath.Join(s.home, ".config/fennec/route-results.json"), json.RawMessage(data))
		}
		// Route results follow an applied cloud configuration, so the agent mode
		// on the runtime now matches the Magpie setting.
		if s.chatgpt != nil {
			go s.chatgpt.reconcileMode(newDesktopSettings(s.home).value.magpieFor("codex"))
		}
	case "agent_routes":
		data := json.RawMessage(decodeText(event, "routes"))
		if json.Valid(data) {
			_ = writePublicJSON(filepath.Join(s.home, ".config/fennec/agent-routes.json"), data)
		}
	}
	s.reconcileSelectionLocked()
	if kind == "shared_services_ready" && !s.brokerRunning && s.config.RuntimeID != "" {
		s.brokerRunning = true
		ctx := s.ctx
		s.workers.Add(1)
		go func() {
			defer s.workers.Done()
			delay := time.Second
			for ctx.Err() == nil {
				events := &serviceEvents{emit: func(event map[string]json.RawMessage) {
					s.mu.Lock()
					defer s.mu.Unlock()
					if s.epoch != epoch {
						return
					}
					switch decodeText(event, "type") {
					case "broker_ready":
						s.brokerReady = true
						s.recordPreparationUsableLocked(epoch)
						s.startSyncMigrationLocked()
						notifyConnectionReady(s.home)
					case "entry_coverage":
						s.coverage[decodeText(event, "agent")] = decodeText(event, "coverage")
					}
				}}
				_ = serveLaunchBroker(ctx, s.home, func() brokerConfiguration { s.mu.Lock(); defer s.mu.Unlock(); return s.config }, events, func(channel *terminalChannel) {
					s.mu.Lock()
					defer s.mu.Unlock()
					if s.epoch == epoch {
						s.channel = channel
						s.channelSetLocked()
						listingStarted := time.Now()
						var firstListing sync.Once
						// A new connection has read nothing yet: unknown.
						pause := s.relayPauseLocked()
						pause.Observe(false)
						channel.mu.Lock()
						channel.pause = pause
						channel.checkStatus = func(checkCtx context.Context) string {
							return s.diagnoseUnreachableRuntime(checkCtx, epoch, channel.runtimeID)
						}
						channel.onListing = func(ctx context.Context, data []byte) {
							firstListing.Do(func() {
								log.Printf("session preparation first list ready elapsed_ms=%d", time.Since(listingStarted).Milliseconds())
								launchprofile.Record("prepare.first_list", listingStarted, time.Since(listingStarted))
							})
							s.mu.Lock()
							observe := s.loginObserver
							s.mu.Unlock()
							if observe != nil {
								observe(ctx, channel.runtimeID, data)
							}
						}
						channel.mu.Unlock()
					}
				})
				s.mu.Lock()
				if s.epoch == epoch {
					s.brokerReady = false
					s.channel = nil
					s.relayPause.Observe(false)
				}
				s.mu.Unlock()
				timer := time.NewTimer(delay)
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
				delay = min(delay*2, 30*time.Second)
			}
		}()
	}
}
func (s *daemonServices) reconcileSelectionLocked() {
	if s.config.RuntimeID == "" {
		return
	}
	selected, active := []string{}, []string{}
	for id := range s.selected {
		selected = append(selected, id)
		s.queueEntryLocked(id)
		if s.ready[id] {
			active = append(active, id)
		}
	}
	sort.Strings(selected)
	sort.Strings(active)
	s.config.Selected = selected
	s.config.Agents = active
	_ = launcher.PublishEnabled(filepath.Join(s.home, ".config/fennec/takeover.json"), selected)
	// With no agent left the reconciler takes the terminal integration away.
	if executable, err := os.Executable(); err == nil && s.integrationReconciler != nil {
		s.integrationReconciler(s.home, executable, strings.Join(selected, ","))
	}
}

var errControllerOnly = errors.New("this device is controller-only")

func deviceMode(controllerOnly bool) string {
	if controllerOnly {
		return "controller-only"
	}
	return "default"
}

func (s *daemonServices) isControllerOnly() bool {
	if s.settings != nil {
		return s.settings.controllerOnlyEnabled()
	}
	return controllerOnlyFromHome(s.home)
}

func (s *daemonServices) startConnectorLocked() {
	if s.ctx == nil || s.ctx.Err() != nil || s.connectorCancel != nil {
		return
	}
	connCtx, cancel := context.WithCancel(s.ctx)
	s.connectorCancel = cancel
	epoch := s.epoch
	s.workers.Add(1)
	go func() { defer s.workers.Done(); s.runConnector(connCtx, epoch) }()
}

func (s *daemonServices) syncControllerOnly(enabled bool) {
	s.mu.Lock()
	if s.ctx == nil || s.ctx.Err() != nil {
		s.mu.Unlock()
		return
	}
	if enabled {
		cancel := s.connectorCancel
		s.connectorCancel = nil
		if s.linkCancel != nil {
			s.linkCancel()
			s.linkCancel = nil
		}
		s.linkAddress = ""
		s.status = map[string]string{"stage": "disabled", "detail": "controller-only"}
		s.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		return
	}
	s.status = map[string]string{"stage": "connecting"}
	s.startConnectorLocked()
	s.mu.Unlock()
}

func (s *daemonServices) runConnector(ctx context.Context, epoch uint64) {
	delay := time.Second
	for ctx.Err() == nil {
		input, writer := io.Pipe()
		stop := context.AfterFunc(ctx, func() { writer.Close(); input.Close() })
		s.mu.Lock()
		s.connectorInput = writer
		s.mu.Unlock()
		events := &serviceEvents{emit: func(raw map[string]json.RawMessage) {
			data, _ := json.Marshal(raw)
			var event localssh.Event
			if json.Unmarshal(data, &event) != nil {
				return
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.epoch != epoch || ctx.Err() != nil {
				return
			}
			switch event.Type {
			case "listening":
				s.connectorAddress = event.Address
				s.startLinkLocked()
			case "approval":
				if _, exists := s.approvals[event.ID]; !exists {
					s.approvalOrder = append(s.approvalOrder, event.ID)
				}
				s.approvals[event.ID] = event
			case "dismiss":
				delete(s.approvals, event.ID)
				for i, id := range s.approvalOrder {
					if id == event.ID {
						s.approvalOrder = append(s.approvalOrder[:i], s.approvalOrder[i+1:]...)
						break
					}
				}
			case "trust_cleared", "trust_clear_failed":
				s.status["trust_result"] = event.Type
				if s.trustWait != nil {
					select {
					case s.trustWait <- event.Type == "trust_cleared":
					default:
					}
				}
			}
		}}
		permissions := localssh.NewBroker(filepath.Join(s.home, ".config/fennec/ssh"), events)
		relayDrain := localssh.NewRelayDrain()
		permissions.Drain = relayDrain
		permissions.Audit = s.auditStore
		permissions.Policy = s.sandboxPolicy
		// Moving ChatGPT to the cloud computer (confirmed in the Agents tab) covers
		// its desktop tools and continuing Mac conversations; both stay limited to
		// ChatGPT.app executables and single rollouts, and every use is audited.
		permissions.Preapproved = func(capability string) bool {
			if s.chatgpt == nil {
				return false
			}
			enabled, _ := s.chatgpt.location()
			return enabled && (capability == localssh.DesktopMCPCommand || capability == localssh.CodexRolloutCommand)
		}
		// "Approve for me" calls Codex auto-review on the Responses API with the local Codex sign-in.
		permissions.Reviewer = &guardian.Reviewer{Home: s.home, DeniedReadPaths: sandbox.ProtectedPaths(s.home)}
		s.mu.Lock()
		s.permissions = permissions
		s.relayDrain = relayDrain
		s.mu.Unlock()
		_ = localssh.RunWithApproval(ctx, filepath.Join(s.home, ".config/fennec/ssh"), input, events, true, permissions)
		stop()
		writer.Close()
		input.Close()
		s.mu.Lock()
		if s.connectorInput == writer {
			s.connectorInput = nil
			s.permissions = nil
			s.relayDrain = nil
			s.connectorAddress = ""
			s.approvals = map[string]localssh.Event{}
			s.approvalOrder = nil
			if s.linkCancel != nil {
				s.linkCancel()
			}
			s.linkAddress = ""
		}
		s.mu.Unlock()
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		delay = min(delay*2, 30*time.Second)
	}
}

// relayPauseLocked is the daemon's one RuntimePause, shared by the cloud
// connection that writes it and every Relay link that waits on it.
func (s *daemonServices) relayPauseLocked() *localssh.RuntimePause {
	if s.relayPause == nil {
		s.relayPause = localssh.NewRuntimePause()
	}
	return s.relayPause
}
func (s *daemonServices) startLinkLocked() {
	if s.isControllerOnly() || !s.connectorReady || s.connectorAddress == "" || s.config.RuntimeID == "" || s.linkAddress == s.connectorAddress {
		return
	}
	if s.linkCancel != nil {
		s.linkCancel()
	}
	ctx, cancel := context.WithCancel(s.ctx)
	s.linkCancel = cancel
	s.linkAddress = s.connectorAddress
	epoch := s.epoch
	token := s.config.Token
	name, _ := os.Hostname()
	runtimeID := s.config.RuntimeID
	if s.relayMetrics == nil {
		s.relayMetrics = localssh.NewRelayLinkMetrics(filepath.Join(s.home, ".config/fennec/ssh"), s.network)
	}
	metrics := s.relayMetrics
	config := localssh.LinkConfig{RuntimeID: runtimeID, LocalAddress: s.connectorAddress, Name: name, Directory: filepath.Join(s.home, ".config/fennec/ssh"), Network: s.network, VerifiedOwner: s.user, Drain: s.relayDrain, Metrics: metrics, Pause: s.relayPauseLocked()}
	config.SharedSSH = func(ctx context.Context) (*ssh.Client, error) { return s.linkSSH(ctx, epoch, runtimeID) }
	config.VerifyShared = func(ctx context.Context) error { return s.verifyLinkTransport(ctx, epoch, runtimeID) }
	config.Bootstrap = func(ctx context.Context, request localssh.LinkBootstrap) (localssh.LinkBootstrapResult, error) {
		return s.bootstrapLink(ctx, epoch, runtimeID, request)
	}
	config.RelayDial = func(ctx context.Context, device string, port int) (net.Conn, error) {
		return s.dialResidentRelay(ctx, epoch, runtimeID, device, port)
	}
	config.Health = func(ctx context.Context, health localssh.LinkHealth) error {
		_, err := s.connectorHealthOperation(ctx, epoch, runtimeID, "connector_health", health)
		return err
	}
	config.Notify = func(ctx context.Context, health localssh.LinkHealth) {
		health.Fresh, health.First = false, false
		for ctx.Err() == nil {
			step, cancel := context.WithTimeout(ctx, 15*time.Second)
			result, err := s.connectorHealthOperation(step, epoch, runtimeID, "mac_online", health)
			cancel()
			if err == nil {
				var counts map[string]int
				if json.Unmarshal(result, &counts) == nil && counts["pending"] == 0 {
					return
				}
			}
			if err != nil && ctx.Err() == nil {
				log.Printf("Mac online delivery: %v", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
			}
		}
	}
	config.RelayFailure = func(phase string, err error) {
		log.Printf("device relay retry: phase=%s error=%v", phase, err)
	}
	s.workers.Add(1)
	go func() {
		defer s.workers.Done()
		delay := time.Second
		for ctx.Err() == nil {
			if s.network != nil {
				if s.network.WaitOnline(ctx) != nil {
					return
				}
			}
			err := localssh.Link(ctx, runta.NewClient(s.home, token), config, func(stage, detail string) {
				if stage == "connected" {
					delay = time.Second
				}
				s.mu.Lock()
				defer s.mu.Unlock()
				if s.epoch != epoch || ctx.Err() != nil {
					return
				}
				s.status["stage"] = stage
				s.status["detail"] = detail
				_ = writePublicJSON(filepath.Join(s.home, ".config/fennec/connector-status.json"), s.status)
			})
			if ctx.Err() != nil {
				// Replaced by a new connector, account or computer; a daemon
				// stop was already recorded by relayLinkStopping.
				metrics.Rotated()
				return
			}
			log.Printf("device relay link ended: error=%v retry=%s", err, delay)
			s.mu.Lock()
			if s.epoch == epoch {
				s.status["stage"] = "reconnecting"
				s.status["detail"] = ""
				_ = writePublicJSON(filepath.Join(s.home, ".config/fennec/connector-status.json"), s.status)
			}
			s.mu.Unlock()
			if s.network != nil && !s.network.Refresh() {
				delay = time.Second
				continue
			}
			var netChanged <-chan struct{}
			if s.network != nil {
				netChanged = s.network.Changes()
			}
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-netChanged:
				timer.Stop()
				if s.network != nil && s.network.Online() {
					delay = time.Second
				}
				continue
			case <-timer.C:
			}
			delay = min(delay*2, 30*time.Second)
		}
	}()
}
func (s *daemonServices) snapshot() any {
	account := s.account.Snapshot()
	controllerOnly := s.isControllerOnly()
	mode := deviceMode(controllerOnly)
	s.mu.Lock()
	defer s.mu.Unlock()
	if account.Epoch != s.epoch {
		state := map[string]any{"mode": mode, "broker_ready": false, "approvals": []localssh.Event{}, "prepared_before": s.preparedBefore()}
		if controllerOnly {
			state["connector"] = map[string]string{"stage": "disabled", "detail": "controller-only"}
		}
		return state
	}
	approvals := []localssh.Event{}
	for _, id := range s.approvalOrder {
		if event, ok := s.approvals[id]; ok {
			approvals = append(approvals, event)
		}
	}
	status := map[string]string{}
	if controllerOnly {
		status["stage"] = "disabled"
		status["detail"] = "controller-only"
	} else {
		for k, v := range s.status {
			status[k] = v
		}
	}
	coverage := map[string]string{}
	for k, v := range s.coverage {
		coverage[k] = v
	}
	selected, active := append([]string{}, s.config.Selected...), append([]string{}, s.config.Agents...)
	if s.chatgpt != nil {
		if enabled, listening := s.chatgpt.location(); enabled {
			selected = append(selected, agent.CodexDesktopID)
			if listening && s.brokerReady {
				active = append(active, agent.CodexDesktopID)
			}
		}
	}
	state := map[string]any{"mode": mode, "broker_ready": s.brokerReady, "selection_known": s.config.RuntimeID != "", "selected": selected, "active": active, "connector": status, "approvals": approvals, "coverage": coverage}
	state["prepared_before"] = s.preparedBefore()
	// Session lists are fetched independently through sessions.list.
	return state
}
func (s *daemonServices) decide(ctx context.Context, raw json.RawMessage) (any, error) {
	if s.isControllerOnly() {
		return nil, &control.Fault{Code: "controller_only", Message: errControllerOnly.Error()}
	}
	_, _, epoch, authorized := s.account.Session()
	if !authorized {
		return nil, &control.Fault{Code: "login_required", Message: "Sign in first"}
	}
	var decision localssh.Decision
	if json.Unmarshal(raw, &decision) != nil {
		return nil, &control.Fault{Code: "invalid_params", Message: "Invalid approval decision"}
	}
	if decision.Action != "" && decision.Action != "clear_trust" {
		return nil, &control.Fault{Code: "invalid_params", Message: "Invalid approval action"}
	}
	s.decisionMu.Lock()
	defer s.decisionMu.Unlock()
	s.mu.Lock()
	writer := s.connectorInput
	_, pending := s.approvals[decision.ID]
	if s.epoch != epoch || s.ctx == nil || s.ctx.Err() != nil {
		writer = nil
	}
	confirmation := make(chan bool, 1)
	if decision.Action == "clear_trust" {
		s.trustWait = confirmation
	} else if pending {
		delete(s.approvals, decision.ID)
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if s.trustWait == confirmation {
			s.trustWait = nil
		}
		s.mu.Unlock()
	}()
	if writer == nil || decision.Action != "clear_trust" && !pending {
		return nil, &control.Fault{Code: "approval_expired", Message: "Approval is no longer pending"}
	}
	result := make(chan error, 1)
	go func() { result <- json.NewEncoder(writer).Encode(decision) }()
	select {
	case err := <-result:
		if err != nil {
			return nil, err
		}
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if decision.Action == "clear_trust" {
		select {
		case success := <-confirmation:
			if !success {
				return nil, &control.Fault{Code: "trust_clear_failed", Message: "Unable to clear device trust"}
			}
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return map[string]bool{"accepted": true}, nil
}

type serviceEvents struct {
	mu      sync.Mutex
	pending []byte
	emit    func(map[string]json.RawMessage)
}

func (w *serviceEvents) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.pending)+len(data) > 4<<20 {
		return 0, fmt.Errorf("event too large")
	}
	w.pending = append(w.pending, data...)
	for {
		index := bytes.IndexByte(w.pending, '\n')
		if index < 0 {
			break
		}
		var event map[string]json.RawMessage
		if json.Unmarshal(w.pending[:index], &event) != nil {
			return 0, fmt.Errorf("invalid service event")
		}
		w.pending = w.pending[index+1:]
		w.emit(event)
	}
	return len(data), nil
}

func (s *daemonServices) activeRelayCommands() int {
	s.mu.Lock()
	drain := s.relayDrain
	s.mu.Unlock()
	if drain == nil {
		return 0
	}
	return drain.Active()
}

func (s *daemonServices) drainRelay(limit time.Duration) localssh.RelayDrainResult {
	s.mu.Lock()
	drain := s.relayDrain
	s.mu.Unlock()
	if drain == nil {
		return localssh.RelayDrainResult{}
	}
	if active := drain.Active(); active > 0 {
		log.Printf("device relay drain started: active=%d limit=%s", active, limit)
	}
	result := drain.Drain(limit)
	if result.Initial > 0 || result.Preserved > 0 || result.Interrupted > 0 {
		log.Printf("device relay drain finished: initial=%d preserved=%d interrupted=%d elapsed_ms=%d timed_out=%v",
			result.Initial, result.Preserved, result.Interrupted, result.Elapsed.Milliseconds(), result.TimedOut)
	}
	return result
}

// relayLinkStopping records that the daemon is stopping, so the next daemon
// reports the gap as a restart rather than a Relay drop (FEN-1111).
func (s *daemonServices) relayLinkStopping() {
	s.mu.Lock()
	metrics := s.relayMetrics
	s.mu.Unlock()
	metrics.Stopping()
}

func (s *daemonServices) close() {
	s.initializeMu.Lock()
	defer s.initializeMu.Unlock()
	s.mu.Lock()
	cancel := s.cancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.workers.Wait()
}

// preparedBefore reports that a runtime preparation has completed on this Mac
// before, so the UI keeps routine re-preparation out of the full-screen setup.
func (s *daemonServices) preparedBefore() bool {
	_, err := os.Stat(checkpointPath(s.home))
	return err == nil
}
