package fenbase

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fennec/internal/agent"
	"fennec/internal/agentcmd"
	"fennec/internal/agentservice"
	"fennec/internal/setup"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

type HarnessInfo = agent.Harness
type HarnessConfig struct {
	Version         string            `json:"version,omitempty"`
	Command         []string          `json:"command"`
	ReadOnly        []string          `json:"read_only"`
	Environment     map[string]string `json:"environment,omitempty"`
	RemoteToolsOnly bool              `json:"remote_tools_only"`
	NetworkAllow    []string          `json:"network_allow"`
	Files           map[string]string `json:"files,omitempty"`
	SessionModel    map[string]any    `json:"session_model,omitempty"`
	ThoughtLevel    string            `json:"thought_level,omitempty"`
}

func HarnessCatalog() []HarnessInfo {
	return agent.HarnessCatalog()
}
func knownHarness(id string) bool {
	for _, harness := range HarnessCatalog() {
		if harness.ID == id {
			return true
		}
	}
	return false
}
func harnessProtocol(id string) string {
	for _, harness := range HarnessCatalog() {
		if harness.ID == id {
			return harness.Protocol
		}
	}
	return ""
}

type Host struct {
	command        *exec.Cmd
	input          io.WriteCloser
	mu             sync.Mutex
	session        Session
	protocol       string
	remote         string
	sequence       int
	ready          bool
	cleanup        func()
	server         *Server
	token          string
	mcpURL         string
	done           chan struct{}
	secrets        []string
	profile        HarnessConfig
	key            agentservice.RuntimeKey
	turn           string
	unloaded       bool
	generation     string
	trajectoryTurn string
	promptID       string
	itemSequence   uint64
	itemIDs        map[string]int64
	streamKind     string
	streamItem     string
	approvals      map[string]nativeApproval
	lastActive     time.Time
	started        time.Time
	freshThread    bool
	nativeSocket   string
	nativeTurn     bool
	terminal       *hostTerminal
	// startStages is how long each step of starting this host took, in
	// milliseconds, reported with the terminal's receipt (FEN-1395).
	startStages map[string]float64
}

// startClock times the steps of one host start. A nil clock records nothing.
type startClock struct {
	at     time.Time
	stages map[string]float64
}

func newStartClock() *startClock {
	return &startClock{at: time.Now(), stages: map[string]float64{}}
}

func (clock *startClock) mark(stage string) {
	if clock == nil {
		return
	}
	now := time.Now()
	clock.stages[stage] += float64(now.Sub(clock.at).Microseconds()) / 1000
	clock.at = now
}

func (server *Server) startHost(connection *peer, session Session) (any, error) {
	clock := newStartClock()
	service, err := server.service(session.Owner, session.Workspace)
	if err != nil {
		return nil, err
	}
	serviceLock := server.workspaceLock("services/" + service.Scope.Key())
	serviceLock.Lock()
	defer serviceLock.Unlock()
	if _, err := server.authorize(connection, session.Workspace); err != nil {
		return nil, err
	}
	session, err = server.Store.LoadSession(context.Background(), service.Scope, session.ID)
	if err != nil {
		return nil, err
	}
	if session.State == "archived" {
		return nil, errors.New("unarchive session before starting")
	}
	clock.mark("start_service_load")
	server.mu.Lock()
	defer server.mu.Unlock()
	clock.mark("start_server_lock")
	server.starting = clock
	defer func() { server.starting = nil }()
	if server.closing {
		return nil, errors.New("server is shutting down")
	}
	if _, exists := server.hosts[session.ID]; exists {
		return nil, errors.New("session already running")
	}
	if _, err := server.Store.Attach(session, 0, ""); err != nil {
		return nil, err
	}
	state := server.Store.Snapshot()
	owner, exists := state.Users[session.Owner]
	if !exists || !canAccess(owner, state.Workspaces[session.Workspace]) {
		return nil, errors.New("session owner's workspace access revoked")
	}
	clock.mark("start_store_attach")
	config, err := server.launchProfile(service.Scope.Home, session.Harness)
	if err != nil {
		return nil, err
	}
	clock.mark("start_launch_profile")
	if !config.RemoteToolsOnly {
		return nil, errors.New("harness native tools must be disabled or explicitly routed remotely; profile is not certified")
	}
	home := filepath.Join(server.Store.SessionPath(session.Workspace, session.ID), "home")
	if err := os.MkdirAll(home, 0700); err != nil {
		return nil, err
	}
	work := server.Store.WorkPath(session.Workspace)
	token := randomToken()
	mcpURL := server.Config.MCPURL
	if mcpURL == "" {
		scheme := "https"
		if server.Config.InsecureLoopback {
			scheme = "http"
		}
		mcpURL = scheme + "://" + server.Config.Listen + "/mcp/"
	}
	render := strings.NewReplacer("{home}", home, "{workspace}", work, "{mcp_url}", mcpURL, "{mcp_token}", token)
	if !server.Config.InsecureLoopback && len(config.Files) > 0 {
		return nil, errors.New("provider files must be configured per user and workspace")
	}
	for name, content := range config.Files {
		if err := privateConfig(home, name, []byte(render.Replace(content))); err != nil {
			return nil, err
		}
	}
	command := append([]string{}, config.Command...)
	interactive := session.NativeUI && (session.TerminalUI || agent.ConfigID(session.Harness) != "codex")
	if interactive {
		command = nativeTerminalCommand(session.Harness, command)
	}
	if session.Harness == "claude" && session.NativeID != "" {
		resume, err := agentcmd.ClaudeResume(session.NativeID)
		if err != nil {
			return nil, err
		}
		command = append(command, resume...)
	}
	for index, value := range command {
		command[index] = render.Replace(value)
	}
	if !filepath.IsAbs(command[0]) {
		return nil, errors.New("harness executable must be an absolute pinned path")
	}
	readOnly := append([]string{}, config.ReadOnly...)
	environment := []string{"HOME=" + home, "TMPDIR=/tmp", "CODEX_HOME=" + home, "XDG_CONFIG_HOME=" + home, "XDG_CACHE_HOME=" + home, "FENBASE_SESSION_TOKEN=" + token, "FENBASE_URL=" + mcpURL, "FENBASE_WORKSPACE=" + work, "FENNEC_PURPOSE=isolated-v1"}
	for key, value := range config.Environment {
		if strings.HasPrefix(value, "env:") {
			return nil, errors.New("host environment credentials are not available to tenant harnesses")
		}
		if !server.Config.InsecureLoopback && providerEnvironment(key) {
			return nil, errors.New("provider credentials must be configured per user and workspace")
		}
		if key == "HOME" || key == "FENBASE_SESSION_TOKEN" || key == "FENBASE_URL" || key == "FENBASE_WORKSPACE" || key == "SSH_AUTH_SOCK" {
			return nil, errors.New("reserved harness environment")
		}
		environment = append(environment, key+"="+render.Replace(value))
	}
	profile, err := activeProfile(service, session.Harness)
	if err != nil {
		return nil, err
	}
	prepareContext, cancelPrepare := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelPrepare()
	clock.mark("start_active_profile")
	if profile, err = server.currentGatewayProfile(prepareContext, service, profile); err != nil {
		return nil, err
	}
	clock.mark("start_gateway_profile")
	// A session's own model wins over the agent's default for this run only.
	var prepared agentservice.Prepared
	sessionRoute := session.Model != "" && gatewayModel(session.Harness, session.Model)
	if sessionRoute {
		route, configuration, routed, err := server.sessionGateway(prepareContext, service, session.Harness, session.Model, environment)
		if err != nil {
			return nil, err
		}
		route.Revision = profile.Revision
		profile = route
		prepared = agentservice.Prepared{Environment: routed, Configuration: configuration, Secrets: []string{route.Token}, Profile: route}
	} else if session.Model != "" && (profile.Revision == 0 || profile.Mode != "native") {
		return nil, errors.New("model_unavailable: this session's model needs the agent's own signed-in account, or a provider/model of this workspace's gateway")
	}
	provenance, err := runtimeProvenance(service, session, profile, config, connection.epoch)
	if err != nil {
		return nil, err
	}
	if profile.Revision > 0 || sessionRoute {
		if !sessionRoute {
			prepared, err = service.Prepare(prepareContext, session.Harness, home, environment)
			if err != nil {
				return nil, err
			}
		}
		environment = prepared.Environment
		for name, data := range prepared.Configuration.Files {
			if err := privateConfig(home, name, data); err != nil {
				return nil, err
			}
		}
		if prepared.Configuration.SessionModel != nil {
			config.SessionModel = prepared.Configuration.SessionModel
		}
		if session.Harness == "kimi" && profile.Mode == "native" {
			ensureKimiDefaultModel(home)
		}
		if session.Model != "" && !sessionRoute {
			id := agent.ConfigID(session.Harness)
			state, err := service.NativeModels(prepareContext, id, false)
			if err != nil {
				return nil, err
			}
			if err := setup.ApplyNativeSessionModel(home, setup.NativeModelSelection{Agent: id, Model: session.Model}, state); err != nil {
				return nil, errors.New("model_unavailable: " + err.Error())
			}
		}
	}
	clock.mark("start_credentials")
	// Claude is installed and upgraded by the server operator. Apply the policy
	// after provider preparation for both protocol hosts and native terminals.
	if agent.ConfigID(session.Harness) == "claude" {
		environment = append(environment, agentcmd.NoUpdateEnvironment("claude")...)
	}
	command, err = wireHarnessToolsEnvironment(session.Harness, home, mcpURL, token, command, environment)
	if err != nil {
		return nil, err
	}
	clock.mark("start_tools")
	endpoint, err := url.Parse(mcpURL)
	if err != nil {
		return nil, err
	}
	port := endpoint.Port()
	if port == "" {
		port = "443"
		if endpoint.Scheme == "http" {
			port = "80"
		}
	}
	network := append(append([]string{}, config.NetworkAllow...), net.JoinHostPort(endpoint.Hostname(), port))
	if profile.Mode == "magpie" {
		gateway, err := url.Parse(profile.Gateway)
		if err != nil {
			return nil, errors.New("invalid gateway")
		}
		gatewayPort := gateway.Port()
		if gatewayPort == "" {
			gatewayPort = "443"
			if gateway.Scheme == "http" {
				gatewayPort = "80"
			}
		}
		network = append(network, net.JoinHostPort(gateway.Hostname(), gatewayPort))
	}
	var sidecar []string
	if session.Harness == "opencode" && !interactive {
		readOnly = append(readOnly, command[0])
		sidecar = []string{command[0], "serve", "--hostname", "127.0.0.1", "--port", "29999"}
		executable, _ := os.Executable()
		command = []string{executable, "_opencode"}
		environment = append(environment, "OPENCODE_PASSWORD="+token, "OPENCODE_SERVER_PASSWORD="+token)
	}
	// The workspace is a writable (noexec) bind mount: harnesses read and
	// write it with their own file tools, and their shell runs only the
	// allowlisted commands, ssh among them (FEN-1235).
	agentSocket, stopAgent, err := server.startSessionAgent(session)
	if err != nil {
		return nil, err
	}
	clock.mark("start_ssh_agent")
	if err = server.writeSSHConfig(context.Background(), session); err != nil {
		stopAgent()
		return nil, err
	}
	clock.mark("start_ssh_config")
	sandbox := sandboxProfile{DiagnosticLog: filepath.Join(filepath.Dir(home), "diagnostics.log"), Command: command, Directory: work, ReadOnly: readOnly, Writable: []string{home, work}, Environment: environment, NetworkAllow: network, Sidecar: sidecar, SidecarReady: "127.0.0.1:29999"}
	centralShell(&sandbox, home, agentSocket)
	if interactive {
		return server.startTerminalHost(connection, session, service, prepared, provenance, config, sandbox, token, mcpURL, stopAgent)
	}
	// Keep the lightweight app-server, but allow its native TUI to attach
	// through a second authenticated client. The socket stays inside this
	// session's private home; it is never a public network listener.
	nativeSocket := ""
	if agent.ConfigID(session.Harness) == "codex" {
		for i := 1; i+1 < len(sandbox.Command); i++ {
			if sandbox.Command[i] == "--listen" && sandbox.Command[i+1] == "stdio://" {
				nativeSocket = filepath.Join(home, "a.sock")
				if err := os.Remove(nativeSocket); err != nil && !os.IsNotExist(err) {
					stopAgent()
					return nil, err
				}
				sandbox.Command[i+1] = "unix://" + nativeSocket
				break
			}
		}
	}
	process, cleanupSandbox, err := sandboxCommand(sandbox)
	if err != nil {
		stopAgent()
		return nil, err
	}
	cleanup := func() { cleanupSandbox(); stopAgent() }
	input, err := process.StdinPipe()
	if err != nil {
		cleanup()
		return nil, err
	}
	output, err := process.StdoutPipe()
	if err != nil {
		cleanup()
		return nil, err
	}
	stderr, err := process.StderrPipe()
	if err != nil {
		cleanup()
		return nil, err
	}
	host := &Host{command: process, input: input, session: session, protocol: harnessProtocol(session.Harness), cleanup: cleanup, server: server, token: token, mcpURL: mcpURL, done: make(chan struct{}), lastActive: time.Now().UTC(), started: time.Now().UTC()}
	host.nativeSocket = nativeSocket
	host.generation = randomToken()
	host.profile = config
	host.key = provenance.Key
	host.secrets = append([]string{token}, prepared.Secrets...)
	for _, entry := range environment {
		key, value, _ := strings.Cut(entry, "=")
		key = strings.ToUpper(key)
		if len(value) >= 8 && (strings.Contains(key, "TOKEN") || strings.Contains(key, "PASSWORD") || strings.Contains(key, "API_KEY") || strings.Contains(key, "SECRET")) {
			host.secrets = append(host.secrets, value)
		}
	}
	if _, err = server.authorize(connection, session.Workspace); err != nil {
		cleanup()
		return nil, err
	}
	if err = server.recordRuntime(service, session, provenance); err != nil {
		cleanup()
		return nil, err
	}
	if err = process.Start(); err != nil {
		cleanup()
		return nil, err
	}
	if nativeSocket != "" {
		// Drain process stdout independently; JSON-RPC is on the socket.
		go io.Copy(io.Discard, output)
		transport, err := dialNativeSocket(nativeSocket, process.Process.Pid, 20*time.Second)
		if err != nil {
			process.Process.Kill()
			process.Wait()
			cleanup()
			return nil, err
		}
		input.Close()
		host.input = transport
		output = transport
		previousCleanup := host.cleanup
		host.cleanup = func() { transport.Close(); previousCleanup() }
		cleanup = host.cleanup
	}
	server.hosts[session.ID] = host
	server.hostWG.Add(1)
	go host.watchWorkspaceLimits()
	server.tokens[token] = session.ID
	credentialContext, cancelCredentials := context.WithCancel(context.Background())
	approvalDone := make(chan struct{})
	go func() { defer close(approvalDone); host.watchApprovalDeadlines(credentialContext) }()
	credentialDone := make(chan struct{})
	go func() {
		defer close(credentialDone)
		if profile.Revision == 0 || profile.Mode != "native" {
			return
		}
		err := agentservice.WatchRuntimeCredentials(credentialContext, home, func(secrets []string) error {
			host.mu.Lock()
			host.secrets = append(host.secrets, secrets...)
			host.mu.Unlock()
			serviceLock.Lock()
			defer serviceLock.Unlock()
			return service.Collect(credentialContext, prepared, home)
		})
		if err != nil && credentialContext.Err() == nil {
			server.Store.AppendEvent(session, "provider.sync.deferred", map[string]string{"message": "live credential synchronization deferred"})
		}
	}()
	var readers sync.WaitGroup
	readers.Add(2)
	go func() { defer readers.Done(); host.read(output, false) }()
	go func() { defer readers.Done(); host.read(stderr, true) }()
	go func() {
		defer server.hostWG.Done()
		defer close(host.done)
		readers.Wait()
		err := process.Wait()
		cleanup()
		cancelCredentials()
		<-credentialDone
		<-approvalDone
		host.finishRuntime()
		server.releaseSessionMachines(session)
		if profile.Revision > 0 {
			serviceLock.Lock()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			collectErr := service.Collect(ctx, prepared, home)
			cancel()
			serviceLock.Unlock()
			if collectErr != nil {
				server.Store.AppendEvent(session, "provider.sync.deferred", map[string]string{"message": "credential refresh synchronization deferred"})
			}
		}
		state := "stopped"
		host.mu.Lock()
		unloaded := host.unloaded
		host.mu.Unlock()
		if err != nil && !unloaded {
			state = "failed"
		}
		server.Store.AppendEvent(session, "host.exit", map[string]any{"state": state})
		server.Store.Update(func(next *State) error {
			item, exists := next.Sessions[session.ID]
			if !exists {
				return nil
			}
			item.State = state
			next.Sessions[item.ID] = item
			return nil
		})
		server.mu.Lock()
		delete(server.hosts, session.ID)
		delete(server.tokens, token)
		delete(server.controllers, session.ID)
		server.mu.Unlock()
	}()
	if err = host.initialize(); err != nil {
		host.Stop()
		return nil, err
	}
	go func() {
		timer := time.NewTimer(time.Minute)
		defer timer.Stop()
		select {
		case <-host.done:
			return
		case <-timer.C:
			host.mu.Lock()
			ready := host.ready
			host.mu.Unlock()
			if !ready {
				server.Store.AppendEvent(session, "session.error", map[string]string{"message": "harness initialization timed out"})
				host.Stop()
			}
		}
	}()
	return map[string]any{"state": "starting", "pid": process.Process.Pid}, nil
}

func (host *Host) write(value any) error {
	host.mu.Lock()
	defer host.mu.Unlock()
	return host.writeLocked(value)
}

func (host *Host) writeLocked(value any) error {
	if err := host.authorized(); err != nil {
		return err
	}
	if writer, ok := host.input.(interface{ SetWriteDeadline(time.Time) error }); ok {
		if err := writer.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
			return err
		}
	}
	return json.NewEncoder(host.input).Encode(value)
}
func (host *Host) initialize() error {
	switch host.protocol {
	case "codex":
		return host.write(map[string]any{"id": "init", "method": "initialize", "params": map[string]any{"clientInfo": map[string]string{"name": "fenbase", "version": "1"}, "capabilities": map[string]bool{"experimentalApi": true}}})
	case "acp":
		return host.write(map[string]any{"jsonrpc": "2.0", "id": "init", "method": "initialize", "params": map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{"fs": map[string]bool{"readTextFile": false, "writeTextFile": false}, "terminal": false}}})
	case "claude":
		return host.write(map[string]any{"type": "control_request", "request_id": "init", "request": map[string]any{"subtype": "initialize", "hooks": map[string]any{}}})
	case "pi":
		return host.write(map[string]string{"type": "get_state", "id": "init"})
	case "zcode":
		work := host.server.Store.WorkPath(host.session.Workspace)
		params := map[string]any{"workspace": map[string]string{"workspacePath": work, "workspaceKey": work}, "titleGenerationEnabled": false, "mcpServers": host.mcpServers(), "toolAllowlist": zcodeTools}
		config := host.profile
		if config.SessionModel != nil {
			params["model"] = config.SessionModel
		}
		if config.ThoughtLevel != "" {
			params["thoughtLevel"] = config.ThoughtLevel
		}
		method, params := agentcmd.SessionRequest("zcode", host.session.NativeID, params)
		return host.write(map[string]any{"id": "new", "method": method, "params": params})
	default:
		return errors.New("installed protocol needs a verified adapter; central execution remains denied")
	}
}

func (host *Host) read(reader io.Reader, stderr bool) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for scanner.Scan() {
		host.touchActivity()
		line := scanner.Text()
		line = host.redact(line)
		kind := "harness.output"
		if stderr {
			kind = "harness.stderr"
		}
		if _, err := host.server.Store.AppendEvent(host.session, kind, map[string]string{"line": line}); err != nil {
			host.Stop()
			return
		}
		if stderr {
			continue
		}
		var message map[string]any
		if json.Unmarshal(scanner.Bytes(), &message) != nil {
			continue
		}
		if err := host.recordTrajectory(line, message); err != nil {
			host.Stop()
			return
		}
		host.observeTurn(message)
		host.observeNativeResolution(message)
		if message["id"] == "new" && message["error"] != nil && host.retryCodexThread(message["error"]) {
			continue
		}
		if (message["id"] == "init" || message["id"] == "new" || message["id"] == "native-ready") && message["error"] != nil {
			detail := string(payload(message["error"]))
			detail = host.redact(detail)
			host.server.Store.AppendEvent(host.session, "session.error", map[string]string{"message": detail})
			host.server.Store.Update(func(state *State) error {
				session := state.Sessions[host.session.ID]
				session.Error = detail
				session.State = "failed"
				state.Sessions[session.ID] = session
				return nil
			})
			host.Stop()
			return
		}
		if message["id"] == "init" && message["error"] == nil {
			switch host.protocol {
			case "codex":
				host.write(map[string]string{"method": "initialized"})
				host.startCodexThread()
			case "acp":
				params := map[string]any{"cwd": host.server.Store.WorkPath(host.session.Workspace), "mcpServers": host.mcpServers()}
				method, params := agentcmd.SessionRequest("acp", host.session.NativeID, params)
				host.write(map[string]any{"jsonrpc": "2.0", "id": "new", "method": method, "params": params})
			case "pi":
				host.markReady("")
			}
		}
		if message["id"] == "new" && message["error"] == nil {
			result, _ := message["result"].(map[string]any)
			remote, _ := result["sessionId"].(string)
			if thread, ok := result["thread"].(map[string]any); ok {
				remote, _ = thread["id"].(string)
			}
			if session, ok := result["session"].(map[string]any); ok {
				remote, _ = session["id"].(string)
				if remote == "" {
					remote, _ = session["sessionId"].(string)
				}
			}
			if remote == "" && !host.freshThread {
				remote = host.session.NativeID
			}
			if remote != "" && host.protocol == "codex" && (host.session.NativeID == "" || host.freshThread) {
				// Naming checkpoints an empty native thread without making a
				// model request. A second client can then resume it before the
				// first prompt; otherwise Codex has no rollout to resume yet.
				host.mu.Lock()
				host.remote = remote
				host.mu.Unlock()
				host.write(map[string]any{"id": "native-ready", "method": "thread/name/set", "params": map[string]string{"threadId": remote, "name": host.session.ID}})
			} else if remote != "" {
				host.markReady(remote)
			}
			if remote != "" && host.protocol == "zcode" {
				host.write(map[string]any{"id": "subscribe", "method": "session/subscribe", "params": map[string]any{"sessionId": remote, "deliveryKind": "desktop-continuous"}})
			}
		}
		if message["id"] == "native-ready" && message["error"] == nil {
			host.mu.Lock()
			remote := host.remote
			host.mu.Unlock()
			host.markReady(remote)
		}
		if host.protocol == "claude" && message["type"] == "control_response" {
			host.markReady(host.session.NativeID)
		}
		if host.protocol == "claude" && message["type"] == "system" && message["subtype"] == "init" {
			if native, ok := message["session_id"].(string); ok && agentcmd.ConversationID(native) {
				host.markReady(native)
			}
		}
		if method, ok := message["method"].(string); ok && message["id"] != nil {
			if approvalMethod(method) {
				if err := host.queueApproval(message["id"], method, message["params"]); err != nil {
					host.Stop()
					return
				}
			} else {
				go host.clientRequest(message["id"], method, message["params"])
			}
		}
	}
	if scanner.Err() != nil {
		host.server.Store.AppendEvent(host.session, "session.error", map[string]string{"message": "native output exceeded limit or could not be read"})
		host.Stop()
	}
}

// startCodexThread resumes the session's Codex thread, or starts a new one
// when there is nothing to resume. Codex writes a thread's rollout only once
// the first turn starts, so a session that was never prompted has a
// native_id that thread/resume rejects with "no rollout found" after a
// restart (FEN-1242). Such a session starts a fresh thread instead.
func (host *Host) startCodexThread() {
	host.mu.Lock()
	native := host.session.NativeID
	if native != "" && !host.freshThread {
		prompted, err := host.server.Store.SessionPrompted(host.session)
		if err == nil && !prompted {
			host.freshThread = true
		}
	}
	if host.freshThread {
		native = ""
	}
	fresh := host.freshThread && host.session.NativeID != ""
	host.mu.Unlock()
	if fresh {
		host.server.Store.AppendEvent(host.session, "session.thread.fresh", map[string]string{"previous_native_id": host.session.NativeID, "reason": "never_prompted"})
	}
	params := map[string]any{"cwd": host.server.Store.WorkPath(host.session.Workspace), "approvalPolicy": "never", "sandbox": "danger-full-access"}
	method, params := agentcmd.SessionRequest("codex", native, params)
	host.write(map[string]any{"id": "new", "method": method, "params": params})
}

// retryCodexThread handles a thread/resume that Codex rejected because the
// thread has no rollout: it starts a new thread once instead of failing the
// session. It reports whether it took over the error.
func (host *Host) retryCodexThread(failure any) bool {
	if host.protocol != "codex" {
		return false
	}
	detail, _ := failure.(map[string]any)
	message, _ := detail["message"].(string)
	if !strings.Contains(message, "no rollout found") {
		return false
	}
	host.mu.Lock()
	if host.freshThread || host.session.NativeID == "" {
		host.mu.Unlock()
		return false
	}
	host.freshThread = true
	previous := host.session.NativeID
	host.mu.Unlock()
	host.server.Store.AppendEvent(host.session, "session.thread.fresh", map[string]string{"previous_native_id": previous, "reason": "no_rollout"})
	params := map[string]any{"cwd": host.server.Store.WorkPath(host.session.Workspace), "approvalPolicy": "never", "sandbox": "danger-full-access"}
	method, params := agentcmd.SessionRequest("codex", "", params)
	host.write(map[string]any{"id": "new", "method": method, "params": params})
	return true
}

func (host *Host) markReady(native string) {
	host.mu.Lock()
	host.remote = native
	host.ready = true
	host.mu.Unlock()
	host.server.Store.Update(func(state *State) error {
		session := state.Sessions[host.session.ID]
		session.State = "running"
		session.Error = ""
		if native != "" {
			session.NativeID = native
		}
		state.Sessions[session.ID] = session
		return nil
	})
	host.server.Store.AppendEvent(host.session, "session.ready", map[string]string{"native_id": native})
}

func (host *Host) mcpServers() []any {
	return []any{map[string]any{"name": "fenbase", "type": "http", "url": host.mcpURL, "headers": []any{map[string]string{"name": "Authorization", "value": "Bearer " + host.token}}}}
}

func (host *Host) Input(text string) error {
	if host.terminal != nil {
		return host.terminal.send(text)
	}
	if err := host.authorized(); err != nil {
		return err
	}
	host.mu.Lock()
	ready, remote := host.ready, host.remote
	if !ready || host.trajectoryTurn != "" {
		host.mu.Unlock()
		return errors.New("harness is not ready or a turn is already active")
	}
	host.sequence++
	id := randomToken()
	if err := host.beginTurnLocked(host.redactInput(text), id); err != nil {
		host.mu.Unlock()
		return err
	}
	if host.session.Harness == "opencode" {
		host.turn = id
	}
	host.mu.Unlock()
	switch host.protocol {
	case "codex":
		return host.write(map[string]any{"id": id, "method": "turn/start", "params": map[string]any{"threadId": remote, "input": []any{map[string]string{"type": "text", "text": text}}}})
	case "acp":
		return host.write(map[string]any{"jsonrpc": "2.0", "id": id, "method": "session/prompt", "params": map[string]any{"sessionId": remote, "prompt": []any{map[string]string{"type": "text", "text": text}}}})
	case "claude":
		return host.write(map[string]any{"type": "user", "message": map[string]string{"role": "user", "content": text}})
	case "pi":
		return host.write(map[string]string{"type": "prompt", "message": text, "id": id})
	case "zcode":
		return host.write(map[string]any{"id": id, "method": "session/send", "params": map[string]any{"sessionId": remote, "content": text}})
	}
	return errors.New("unsupported prompt protocol")
}

func (host *Host) Stop() {
	if host.terminal != nil {
		host.terminal.stop()
		return
	}
	if host.server != nil {
		host.server.cancelExecutions(host.session.ID, "")
	}
	if host.command != nil && host.command.Process != nil {
		syscall.Kill(-host.command.Process.Pid, syscall.SIGKILL)
		host.command.Process.Kill()
	}
	if host.nativeSocket != "" && host.input != nil {
		// The socket reader must not keep shutdown waiting for a WebSocket
		// close frame from the process we have just terminated.
		host.input.Close()
	}
}

func (host *Host) clientRequest(id any, method string, _ any) {
	if err := host.authorized(); err != nil {
		host.write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32000, "message": "session authority revoked"}})
		return
	}
	var result any
	var err error
	switch method {
	case "session/requestRuntimePreferences":
		result = map[string]any{"nativeSearchEnhancementsEnabled": false, "toolSearchMode": "off", "memoryEnabled": false, "agentAlwaysBackgroundEnabled": false}
	default:
		err = errors.New("not provided by Fenbase: use your own file and shell tools; run workloads on a machine with ssh <machine> '<command>'")
	}
	response := map[string]any{"jsonrpc": "2.0", "id": id, "result": result}
	if host.protocol == "zcode" {
		delete(response, "jsonrpc")
	}
	if err != nil {
		delete(response, "result")
		response["error"] = map[string]any{"code": -32000, "message": err.Error()}
	}
	host.write(response)
}

var zcodeTools = func() []string {
	tools := []string{"Bash", "Read", "Write", "Edit", "Glob", "Grep"}
	for _, name := range []string{"preview_register", "thread_report", "thread_ask", "computer_action", "build_dispatch"} {
		tools = append(tools, "mcp__fenbase__"+name)
	}
	return tools
}()
