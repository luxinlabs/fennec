package fenbase

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fennec/internal/agentservice"
	"fennec/internal/control"
	"fennec/internal/magpieweb"
	runtimeinfo "fennec/internal/runtime"
	"fennec/internal/tailnet"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

type Config struct {
	MagpieBinary     string                   `json:"magpie_binary,omitempty"`
	Listen           string                   `json:"listen"`
	TLSCert          string                   `json:"tls_cert,omitempty"`
	TLSKey           string                   `json:"tls_key,omitempty"`
	InsecureLoopback bool                     `json:"insecure_loopback,omitempty"`
	HBA              []HBARule                `json:"hba"`
	Harnesses        map[string]HarnessConfig `json:"harnesses,omitempty"`
	Cloud            CloudConfig              `json:"cloud,omitempty"`
	MCPURL           string                   `json:"mcp_url,omitempty"`
	Gateways         []string                 `json:"gateways,omitempty"`
	MaxJobsPerUser   int                      `json:"max_jobs_per_user,omitempty"`
	Lifecycle        LifecycleConfig          `json:"lifecycle,omitempty"`
	SSHHosts         []SSHHost                `json:"ssh_hosts,omitempty"`
	// DisableSpareRuntimes turns off preparing the next native Codex launch
	// ahead of its request (FEN-1395), which keeps one idle runtime per
	// person and workspace that launched one.
	DisableSpareRuntimes bool `json:"disable_spare_runtimes,omitempty"`
}
type Message struct {
	Version   int             `json:"v"`
	ID        string          `json:"id,omitempty"`
	Type      string          `json:"type"`
	Workspace string          `json:"workspace,omitempty"`
	Session   string          `json:"session,omitempty"`
	Data      json.RawMessage `json:"data,omitempty"`
	Error     string          `json:"error,omitempty"`
	fault     *control.Fault
}

func payload(value any) json.RawMessage { data, _ := json.Marshal(value); return data }

type peer struct {
	conn            *websocket.Conn
	write           sync.Mutex
	user            User
	workspace       string
	epoch           uint64
	address         string
	done            chan struct{}
	attached        map[string]uint64
	mu              sync.Mutex
	attachMu        sync.Mutex
	controlProtocol bool
	native          map[string]*nativeAttachment
}

func (connection *peer) send(message Message) error {
	connection.write.Lock()
	defer connection.write.Unlock()
	connection.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return connection.conn.WriteJSON(message)
}

type Server struct {
	Store            *Store
	Config           Config
	mu               sync.Mutex
	hosts            map[string]*Host
	workers          map[string]*executionWorker
	pending          map[string]chan ToolResult
	locks            sync.Map
	agentInstalls    sync.Map
	tokens           map[string]string
	controllers      map[string]*peer
	peers            map[*peer]bool
	closing          bool
	hostWG           sync.WaitGroup
	peerWG           sync.WaitGroup
	backgroundWG     sync.WaitGroup
	backgroundCancel context.CancelFunc
	jobsMu           sync.Mutex
	jobs             map[string]*activeExecution
	panels           sync.Map
	providerUsages   sync.Map
	terminals        sync.Map
	terminalCore     terminalCore
	monitors         sync.Map
	notified         sync.Map
	admin            *adminMetrics
	adminWeb         *adminWeb
	// resolveCloud fills a ready cloud machine's SSH address, user, host key
	// and signer; nil uses Runta (tests substitute a local SSH server).
	resolveCloud func(context.Context, *agentMachine) error

	// notifyMu guards notifyClosed and notifyWG.Add so Close can wait for
	// every push notification goroutine before the store is closed.
	// spares are the runtimes prepared ahead of the next launch, by owner,
	// workspace and agent (FEN-1395).
	spareMu        sync.Mutex
	spares         map[string]*spareRuntime
	sparePreparing map[string]bool
	notifyMu       sync.Mutex
	notifyClosed   bool
	notifyWG       sync.WaitGroup
}

func NewServer(store *Store, config Config) *Server {
	return &Server{Store: store, Config: config, admin: newAdminMetrics(), hosts: map[string]*Host{}, workers: map[string]*executionWorker{}, pending: map[string]chan ToolResult{}, tokens: map[string]string{}, controllers: map[string]*peer{}, peers: map[*peer]bool{}}
}

func (server *Server) Start(ctx context.Context) {
	server.mu.Lock()
	defer server.mu.Unlock()
	if server.closing || server.backgroundCancel != nil {
		return
	}
	ctx, server.backgroundCancel = context.WithCancel(ctx)
	runtimeinfo.StartMetricsSampler(ctx)
	server.removeStaleSpares()
	server.recoverExecutions()
	server.backgroundWG.Add(1)
	go func() { defer server.backgroundWG.Done(); server.maintainLeases(ctx) }()
	server.backgroundWG.Add(1)
	go func() { defer server.backgroundWG.Done(); server.maintainBoards(ctx) }()
	server.backgroundWG.Add(1)
	go func() { defer server.backgroundWG.Done(); server.maintainMonitors(ctx) }()
	server.backgroundWG.Add(1)
	go func() { defer server.backgroundWG.Done(); server.maintainLifecycle(ctx) }()
}

func (server *Server) Close() {
	server.mu.Lock()
	server.closing = true
	if server.backgroundCancel != nil {
		server.backgroundCancel()
	}
	hosts := []*Host{}
	for connection := range server.peers {
		connection.conn.Close()
	}
	for _, host := range server.hosts {
		hosts = append(hosts, host)
	}
	server.mu.Unlock()
	for _, host := range hosts {
		host.Stop()
	}
	server.peerWG.Wait()
	server.panels.Range(func(_, value any) bool { value.(*magpieweb.Cloud).Close(); return true })
	server.hostWG.Wait()
	server.terminalCore.mu.Lock()
	server.terminalCore.closeLocked()
	server.terminalCore.mu.Unlock()
	server.backgroundWG.Wait()
	server.notifyMu.Lock()
	server.notifyClosed = true
	server.notifyMu.Unlock()
	server.notifyWG.Wait()
}

func (server *Server) releaseControl(connection *peer, session string) {
	server.mu.Lock()
	defer server.mu.Unlock()
	for id, controller := range server.controllers {
		if controller == connection && (session == "" || session == id) {
			delete(server.controllers, id)
		}
	}
}
func (server *Server) workspaceLock(id string) *sync.Mutex {
	lock, _ := server.locks.LoadOrStore(id, &sync.Mutex{})
	return lock.(*sync.Mutex)
}
func (server *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1", server.serveConnection)
	mux.HandleFunc("/mcp/", server.serveMCP)
	mux.HandleFunc("/mcp/machines", server.serveMachines)
	mux.HandleFunc("/mcp/machines/", server.serveMachines)
	mux.HandleFunc("/admin", server.serveAdmin)
	mux.HandleFunc("/admin/", server.serveAdmin)
	return mux
}

func (server *Server) serveConnection(writer http.ResponseWriter, request *http.Request) {
	if request.Header.Get("Origin") != "" {
		http.Error(writer, "browser origins are not accepted", http.StatusForbidden)
		return
	}
	upgrader := websocket.Upgrader{HandshakeTimeout: 10 * time.Second, EnableCompression: true}
	conn, err := upgrader.Upgrade(writer, request, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	conn.SetReadLimit(linkMessageLimit)
	conn.SetReadDeadline(time.Now().Add(20 * time.Second))
	connection := &peer{conn: conn, done: make(chan struct{}), attached: map[string]uint64{}, address: request.RemoteAddr}
	var requests sync.WaitGroup
	var streamDone chan struct{}
	registered := false
	defer func() {
		close(connection.done)
		connection.conn.Close()
		server.removeWorker(connection)
		requests.Wait()
		if streamDone != nil {
			<-streamDone
		}
		server.releaseControl(connection, "")
		connection.closeNativeAttachments()
		if registered {
			server.peerWG.Done()
		}
	}()
	var hello Message
	if readLinkJSON(conn, &hello) != nil || hello.Version != 1 || hello.Type != "auth.begin" {
		return
	}
	var begin struct {
		Username  string `json:"username"`
		Workspace string `json:"workspace"`
		First     string `json:"first"`
		Protocol  string `json:"protocol"`
	}
	if json.Unmarshal(hello.Data, &begin) != nil {
		return
	}
	state := server.Store.Snapshot()
	user, exists := userByName(state, begin.Username)
	workspace, workspaceExists := workspaceByName(state, begin.Workspace)
	if !exists || !allowedHBA(server.Config.HBA, request.RemoteAddr, begin.Username, begin.Workspace) || (!workspaceExists && begin.Workspace != "" && !user.Admin) || workspaceExists && !canAccess(user, workspace) {
		connection.send(Message{Version: 1, Type: "error", Error: "authentication failed"})
		return
	}
	exchange, err := beginSCRAM(begin.Username, begin.First, user.Verifier)
	if err != nil {
		return
	}
	if connection.send(Message{Version: 1, Type: "auth.challenge", Data: payload(map[string]string{"server": exchange.server})}) != nil {
		return
	}
	var final Message
	if readLinkJSON(conn, &final) != nil || final.Type != "auth.final" {
		return
	}
	var proof struct {
		Final string `json:"final"`
	}
	if json.Unmarshal(final.Data, &proof) != nil {
		return
	}
	signature, err := exchange.finish(proof.Final)
	if err != nil {
		connection.send(Message{Version: 1, Type: "error", Error: "authentication failed"})
		return
	}
	connection.user = user
	connection.epoch = user.Epoch
	connection.workspace = workspace.ID
	connection.controlProtocol = begin.Protocol == "control/1"
	server.mu.Lock()
	if server.closing {
		server.mu.Unlock()
		return
	}
	server.peerWG.Add(1)
	server.peers[connection] = true
	server.mu.Unlock()
	registered = true
	defer func() {
		server.mu.Lock()
		delete(server.peers, connection)
		server.mu.Unlock()
	}()
	connection.send(Message{Version: 1, Type: "auth.ok", Workspace: workspace.ID, Data: payload(map[string]string{"server": signature, "protocol": "control/1"})})
	conn.SetReadDeadline(time.Time{})
	streamDone = make(chan struct{})
	go func() { defer close(streamDone); server.streamEvents(connection) }()
	slots := make(chan struct{}, 32)
	for {
		var raw json.RawMessage
		if readLinkJSON(conn, &raw) != nil {
			return
		}
		message, standard, decodeErr := decodeRequest(raw, connection.workspace)
		if decodeErr != nil {
			return
		}
		if message.Version != 1 || message.ID == "" || len(message.ID) > 128 {
			return
		}
		select {
		case slots <- struct{}{}:
		default:
			if standard {
				connection.sendControl(control.Response{Version: control.Version, ID: message.ID, Error: &control.Fault{Code: "busy", Message: "too many outstanding requests", Retryable: true}})
			} else {
				connection.send(Message{Version: 1, ID: message.ID, Type: "error", Error: "too many outstanding requests"})
			}
			continue
		}
		requests.Add(1)
		go func(message Message, standard bool) {
			defer requests.Done()
			defer func() { <-slots }()
			if message.Type == "session.attach" || message.Type == "session.detach" {
				connection.attachMu.Lock()
				defer connection.attachMu.Unlock()
			}
			result, err := server.dispatch(connection, message)
			if standard {
				response := control.Response{Version: control.Version, ID: message.ID, Result: payload(result)}
				if err != nil {
					response.Result = nil
					response.Error = &control.Fault{Code: "request_failed", Message: err.Error()}
					var fault *control.Fault
					if errors.As(err, &fault) {
						response.Error = fault
					}
				}
				err = connection.sendControl(response)
				if err != nil {
					connection.conn.Close()
				}
				return
			}
			response := Message{Version: 1, ID: message.ID, Type: "result", Data: payload(result)}
			if err != nil {
				response.Type = "error"
				response.Data = nil
				response.Error = err.Error()
			}
			if connection.send(response) != nil {
				connection.conn.Close()
			}
		}(message, standard)
	}
}

func (server *Server) authorize(connection *peer, workspaceID string) (Workspace, error) {
	state := server.Store.Snapshot()
	user, exists := state.Users[connection.user.ID]
	if !exists || user.Epoch != connection.epoch {
		return Workspace{}, errors.New("authentication revoked")
	}
	workspace, exists := state.Workspaces[workspaceID]
	if !exists || !canAccess(user, workspace) {
		return Workspace{}, errors.New("workspace access denied")
	}
	if connection.address != "" && !allowedHBA(server.Config.HBA, connection.address, user.Name, workspace.Name) {
		return Workspace{}, errors.New("workspace access denied by HBA")
	}
	return workspace, nil
}

func (server *Server) dispatch(connection *peer, message Message) (any, error) {
	var input struct {
		Name         string            `json:"name"`
		User         string            `json:"user"`
		Harness      string            `json:"harness"`
		Model        string            `json:"model"`
		Project      string            `json:"project"`
		Text         string            `json:"text"`
		After        uint64            `json:"after"`
		Path         string            `json:"path"`
		Offset       int64             `json:"offset"`
		Limit        int               `json:"limit"`
		Change       FileWrite         `json:"change"`
		Command      []string          `json:"command"`
		Result       ToolResult        `json:"result"`
		Job          string            `json:"job"`
		Provider     string            `json:"provider"`
		Lease        string            `json:"lease"`
		Seconds      int               `json:"seconds"`
		Turn         string            `json:"turn"`
		Operation    string            `json:"operation_id"`
		Request      string            `json:"request_id"`
		Decision     string            `json:"decision"`
		Output       []byte            `json:"output"`
		Stderr       bool              `json:"stderr"`
		Capabilities []string          `json:"capabilities"`
		OS           string            `json:"os"`
		Metrics      *tailnet.Metrics  `json:"metrics"`
		ReleaseLease bool              `json:"release_lease"`
		RetainUntil  *time.Time        `json:"retain_until"`
		AtSequence   uint64            `json:"at_sequence"`
		Location     string            `json:"location"`
		Host         string            `json:"host"`
		State        string            `json:"state"`
		NativeID     string            `json:"native_id"`
		NativeUI     bool              `json:"native_ui"`
		TUI          string            `json:"tui"`
		Preflight    []json.RawMessage `json:"preflight"`
		Cursor       int64             `json:"cursor"`
		Next         int64             `json:"next"`
		Events       []RecordedEvent   `json:"events"`
	}
	if len(message.Data) > 0 {
		if err := json.Unmarshal(message.Data, &input); err != nil {
			return nil, errors.New("invalid request")
		}
	}
	state := server.Store.Snapshot()
	current, exists := state.Users[connection.user.ID]
	if !exists || current.Epoch != connection.epoch {
		return nil, errors.New("authentication revoked")
	}
	switch message.Type {
	case "ping":
		return map[string]string{"protocol": "fenbase/1"}, nil
	case "api.methods":
		methods := append([]string{"sessions.list", "sessions.attach", "sessions.send", "sessions.read", "sessions.stop", "session.create", "session.launch", "session.prepare", "session.record", "session.start", "session.detach", "session.runtime", "session.respond", "session.request", "session.operation", "session.interrupt", "machine.enroll", "machine.read", "machine.remove", "operations.job", "operations.audit", "operations.status", "compute.acquire", "compute.list", "compute.renew", "compute.release", "compute.execute"}, boardMethods...)
		methods = append(methods, "session.tui.prepare", "session.tui.open", "session.tui.read", "session.tui.write", "session.tui.close", "session.tui.resize")
		methods = append(methods, panelMethods...)
		methods = append(methods, operationsBoardMethods...)
		methods = append(methods, previewMethods...)
		methods = append(methods, "operations.reconcile")
		methods = append(methods, pushMethods...)
		methods = append(methods, computerMethods...)
		methods = append(methods, lifecycleMethods...)
		methods = append(methods, backupMethods...)
		methods = append(methods, buildMethods...)
		methods = append(methods, "admin.status")
		return map[string]any{"version": control.Version, "methods": methods, "capabilities": []string{"native_tui_v1", "native_tui_preflight_v1", "launch_v1", "prepare_v1", "cursor_attach_v1", "turn_item_v1", "pending_request_v1", "input_operation_v1", "board_v1", "operations_v1", "preview_v1", "monitors_v1", "push_v1", "computer_v1", "lifecycle_v1", "backup_v1", "build_v1"}}, nil
	case "harness.list":
		return HarnessCatalog(), nil
	case "harness.capabilities":
		if !knownHarness(input.Harness) {
			return nil, errors.New("unknown harness")
		}
		return agentservice.AdapterCapabilities(input.Harness), nil
	case "workspace.list":
		workspaces := []Workspace{}
		for _, workspace := range state.Workspaces {
			if canAccess(current, workspace) {
				workspaces = append(workspaces, workspace)
			}
		}
		return workspaces, nil
	case "workspace.create":
		return server.Store.CreateWorkspace(current, input.Name)
	case "admin.status":
		// Server-wide, so it needs no workspace; only administrators.
		if !current.Admin {
			return nil, errAdminRequired
		}
		return server.AdminStatus(), nil
	}
	workspaceID := message.Workspace
	if workspaceID == "" {
		workspaceID = connection.workspace
	}
	workspace, err := server.authorize(connection, workspaceID)
	if err != nil {
		return nil, err
	}
	if slices.Contains(panelMethods, message.Type) {
		return server.panelOperation(connection, workspace, message)
	}
	lock := server.workspaceLock(workspace.ID)
	if message.Type == "files.download" {
		return server.downloadOperation(workspace, message)
	}
	if strings.HasPrefix(message.Type, "machine.") {
		return server.machineOperation(connection, workspace, message)
	}
	if strings.HasPrefix(message.Type, "preview.") {
		return server.previewOperation(connection, workspace, message)
	}
	if strings.HasPrefix(message.Type, "operations.") {
		return server.operations(connection, workspace, message)
	}
	if strings.HasPrefix(message.Type, "board.") {
		return server.boardOperation(connection, workspace, message)
	}
	if strings.HasPrefix(message.Type, "provider.") {
		return server.providerOperation(connection, workspace, message)
	}
	if strings.HasPrefix(message.Type, "push.") {
		return server.pushOperation(connection, workspace, message)
	}
	if strings.HasPrefix(message.Type, "computer.") {
		return server.computerOperation(connection, workspace, message)
	}
	if strings.HasPrefix(message.Type, "backup.") {
		return server.backupOperation(connection, workspace, message)
	}
	if strings.HasPrefix(message.Type, "build.") {
		return server.buildOperation(connection, workspace, message)
	}
	if strings.HasPrefix(message.Type, "lifecycle.") || strings.HasPrefix(message.Type, "retention.") {
		return server.lifecycleOperation(connection, workspace, message)
	}
	if strings.HasPrefix(message.Type, "compute.") && message.Type != "compute.execute" {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		switch message.Type {
		case "compute.acquire":
			if current.ID != workspace.Owner {
				return nil, errors.New("workspace owner required to manage cloud resources")
			}
			return server.acquireLease(ctx, workspace, input.Provider, input.Seconds)
		case "compute.list":
			leases := []Lease{}
			for _, lease := range state.Leases {
				if lease.Workspace == workspace.ID {
					leases = append(leases, lease)
				}
			}
			return leases, nil
		case "compute.renew", "compute.release":
			if current.ID != workspace.Owner {
				return nil, errors.New("workspace owner required to manage cloud resources")
			}
			lease, ok := server.Store.Snapshot().Leases[input.Lease]
			if !ok || lease.Workspace != workspace.ID {
				return nil, errors.New("lease not found")
			}
			if message.Type == "compute.release" {
				return map[string]bool{"released": true}, server.releaseLease(ctx, lease)
			}
			leaseLock := server.workspaceLock("cloud-job-" + lease.ID)
			leaseLock.Lock()
			defer leaseLock.Unlock()
			lease = server.Store.Snapshot().Leases[input.Lease]
			if lease.State != "ready" || time.Now().After(lease.Expires) {
				return nil, errors.New("lease is not renewable")
			}
			if input.Seconds <= 0 || input.Seconds > 3600 {
				return nil, errors.New("renewal must be between 1 and 3600 seconds")
			}
			lease.Expires = time.Now().Add(time.Duration(input.Seconds) * time.Second)
			return lease, server.saveLease(lease)
		}
	}
	switch message.Type {
	case "workspace.rename", "workspace.grant", "workspace.revoke":
		if workspace.Owner != current.ID && !current.Admin {
			return nil, errors.New("workspace owner required")
		}
		err := server.Store.Update(func(next *State) error {
			item := next.Workspaces[workspace.ID]
			if message.Type == "workspace.rename" {
				if !validName(input.Name) {
					return errors.New("invalid name")
				}
				if other, found := workspaceByName(*next, input.Name); found && other.ID != item.ID {
					return errors.New("workspace name already exists")
				}
				item.Name = input.Name
			} else {
				target, found := userByName(*next, input.User)
				if !found {
					return errors.New("user not found")
				}
				if message.Type == "workspace.grant" {
					item.Grants[target.ID] = true
				} else {
					delete(item.Grants, target.ID)
				}
			}
			next.Workspaces[item.ID] = item
			return nil
		})
		if err == nil && message.Type == "workspace.revoke" {
			state := server.Store.Snapshot()
			server.mu.Lock()
			stopping := []*Host{}
			for _, host := range server.hosts {
				if host.session.Workspace == workspace.ID && !canAccess(state.Users[host.session.Owner], state.Workspaces[workspace.ID]) {
					stopping = append(stopping, host)
				}
			}
			server.mu.Unlock()
			for _, host := range stopping {
				host.Stop()
			}
		}
		return map[string]bool{"ok": err == nil}, err
	case "files.list":
		lock.Lock()
		defer lock.Unlock()
		files, used, err := manifest(server.Store.WorkPath(workspace.ID))
		return map[string]any{"files": files, "used_bytes": used, "nominal_quota_bytes": workspace.Quota}, err
	case "files.read":
		lock.Lock()
		defer lock.Unlock()
		if input.Limit == 0 {
			input.Limit = MaxFileBytes
		}
		data, err := readFile(server.Store.WorkPath(workspace.ID), input.Path, input.Offset, input.Limit)
		return map[string]any{"data": data}, err
	case "files.write":
		lock.Lock()
		defer lock.Unlock()
		err := writeFile(server.Store.WorkPath(workspace.ID), workspace.Quota, input.Change)
		return map[string]any{"hash": digest(input.Change.Data)}, err
	case "session.list", "sessions.list":
		sessions := []Session{}
		for _, session := range state.Sessions {
			if session.Workspace == workspace.ID && !session.Spare {
				sessions = append(sessions, session)
			}
		}
		if message.Type == "sessions.list" {
			return server.clientSessionListing(sessions), nil
		}
		return sessions, nil
	case "session.prepare":
		// FEN-1395: a client that shows this workspace's sessions says a
		// launch may follow. The runtime is prepared ahead as after a launch,
		// so the first launch after a server start is as fast as the next.
		eligible := spareEligible(input.Harness, input.TUI, "", "", "", "", input.NativeUI)
		if eligible {
			server.prepareSpare(connection, current, workspace, input.Harness, input.Preflight)
		}
		return map[string]any{"preparing": eligible && !server.Config.DisableSpareRuntimes}, nil
	case "session.create", "session.launch":
		// FEN-1388: request_id makes creation idempotent. A caller that
		// cannot tell whether its request arrived repeats it with the same
		// identifier and gets the session that request already created.
		if len(input.Request) > 128 || strings.ContainsAny(input.Request, "\x00\r\n") {
			return nil, errors.New("invalid request_id")
		}
		if message.Type == "session.launch" && input.Location == "local" {
			return nil, errors.New("session.launch starts sessions on the server; a local session is started on its computer")
		}
		session, found := createdByRequest(state, workspace.ID, current.ID, input.Request)
		// A launch a prepared runtime can serve takes it instead of starting
		// one (FEN-1395).
		spare := message.Type == "session.launch" && spareEligible(input.Harness, input.TUI, input.Model, input.Project, input.Location, input.Host, input.NativeUI)
		var prepared map[string]any
		if !found && spare {
			session, prepared, found = server.claimSpare(connection, current, workspace, input.Harness, input.Request, input.Preflight)
		}
		if !found {
			var err error
			session, err = server.newSession(current, workspace, input.Harness, input.Model, input.Project, input.Location, input.Host)
			session.NativeUI = input.NativeUI
			session.CreateRequest = input.Request
			if err != nil {
				return nil, err
			}
			err = server.Store.Update(func(next *State) error {
				if existing, found := createdByRequest(*next, workspace.ID, current.ID, input.Request); found {
					session = existing
					return nil
				}
				id, err := newSessionID(next)
				if err != nil {
					return err
				}
				session.ID = id
				next.Sessions[session.ID] = session
				return nil
			})
			if err != nil {
				return nil, err
			}
		}
		if message.Type == "session.create" {
			return session, nil
		}
		// FEN-1395: one request creates the session, starts its runtime,
		// waits until it is ready and, when asked, opens the native UI's
		// attachment. Each of these was its own round trip before.
		if session.Owner != current.ID {
			return nil, errors.New("session owner required to use its provider account")
		}
		launched := map[string]any{}
		if prepared != nil {
			launched["tui"] = prepared
		} else if input.TUI != "" {
			opened, err := server.openNative(connection, session, nativeOpenOptions{Ensure: true, Only: input.TUI, Preflight: input.Preflight})
			if err != nil {
				return nil, err
			}
			launched["tui"] = opened
		} else if _, err := server.ensureReady(connection, session, 30*time.Second); err != nil {
			return nil, err
		}
		if current, exists := server.Store.Snapshot().Sessions[session.ID]; exists {
			session = current
		}
		launched["session"] = session
		if spare {
			server.prepareSpare(connection, current, workspace, input.Harness, input.Preflight)
		}
		return launched, nil
	case "worker.attach":
		return server.addWorker(connection, workspace, input.Name, input.Capabilities...)
	case "worker.result":
		return server.workerResult(connection, input.Job, input.Result)
	case "worker.output":
		return server.workerOutput(connection, input.Job, input.Output, input.Stderr)
	case "worker.metrics":
		return server.updateWorkerMetrics(connection, workspace, input.OS, input.Metrics)
	}
	session, exists := state.Sessions[message.Session]
	if !exists {
		if id, err := uuid.Parse(message.Session); err == nil {
			session, exists = state.Sessions[id.String()]
		}
	}
	if !exists || session.Workspace != workspace.ID {
		return nil, errors.New("session not found")
	}
	if session.Owner != current.ID && (message.Type == "session.start" || message.Type == "session.input" || message.Type == "session.respond" || message.Type == "session.stop" || message.Type == "session.unload" || message.Type == "session.interrupt" || message.Type == "session.archive" || message.Type == "session.unarchive" || message.Type == "session.delete" || message.Type == "session.retention" || message.Type == "session.record" || message.Type == "compute.execute") {
		return nil, errors.New("session owner required to use its provider account")
	}
	if session.Location == "local" {
		if value, handled, err := server.localSessionOperation(current, session, message.Type, input.State, input.NativeID, input.Cursor, input.Next, input.Events); handled {
			return value, err
		}
	}
	switch message.Type {
	case "session.tui.prepare", "session.tui.open", "session.tui.read", "session.tui.write", "session.tui.close", "session.tui.resize":
		if session.Owner != current.ID {
			return nil, errors.New("session owner required to attach its native UI")
		}
		if message.Type == "session.tui.prepare" {
			return server.prepareNativeUI(connection, session)
		}
		return server.nativeOperation(connection, session, message)
	case "session.runtime":
		server.mu.Lock()
		host := server.hosts[session.ID]
		server.mu.Unlock()
		if host == nil {
			return map[string]any{"loaded": false, "provenance": session.Runtime}, nil
		}
		host.mu.Lock()
		ready := host.ready
		host.mu.Unlock()
		return map[string]any{"loaded": true, "ready": ready, "turn": host.currentTurn(), "compatibility": host.Compatibility(), "capabilities": host.Capabilities(), "provenance": session.Runtime}, nil
	case "session.attach":
		server.mu.Lock()
		host := server.hosts[session.ID]
		generation := ""
		if host != nil {
			generation = host.generation
		}
		result, err := server.Store.Attach(session, input.After, generation)
		server.mu.Unlock()
		if err != nil {
			return nil, err
		}
		connection.mu.Lock()
		connection.attached[session.ID] = input.After
		connection.mu.Unlock()
		return result, nil
	case "session.detach":
		server.releaseControl(connection, session.ID)
		connection.mu.Lock()
		delete(connection.attached, session.ID)
		connection.mu.Unlock()
		return map[string]bool{"ok": true}, nil
	case "trajectory.export":
		return server.Store.Events(session, input.After, 128)
	case "session.operation":
		return server.Store.Operation(session, input.Operation)
	case "session.request":
		return server.Store.Request(session, input.Request)
	case "session.respond":
		server.mu.Lock()
		host := server.hosts[session.ID]
		server.mu.Unlock()
		if host == nil {
			return nil, errors.New("approval callback expired with its runtime")
		}
		return host.respond(connection, input.Request, input.Decision)
	case "session.start":
		return server.startHost(connection, session)
	case "session.interrupt":
		server.mu.Lock()
		host := server.hosts[session.ID]
		server.mu.Unlock()
		if host == nil {
			return nil, errors.New("session is not running")
		}
		err := host.Interrupt(session.ID, input.Turn)
		return map[string]bool{"accepted": err == nil}, err
	case "session.archive":
		return server.archiveSession(connection, session, input.ReleaseLease)
	case "session.unarchive":
		return server.unarchiveSession(connection, session)
	case "session.delete":
		return map[string]bool{"deleted": true}, server.deleteSession(connection, session)
	case "session.fork":
		boundary := input.AtSequence
		if boundary == 0 {
			boundary = input.After
		}
		return server.forkSession(connection, session, boundary, input.Turn)
	case "session.retention":
		service, err := server.service(session.Owner, session.Workspace)
		if err != nil {
			return nil, err
		}
		if err := server.Store.UpdateSession(context.Background(), service.Scope, session.ID, func(current *Session) error {
			current.RetainUntil = input.RetainUntil
			return nil
		}); err != nil {
			return nil, err
		}
		return server.Store.LoadSession(context.Background(), service.Scope, session.ID)
	case "session.input":
		if session.State == "archived" {
			return nil, errors.New("unarchive session before sending input")
		}
		if input.Text == "" || len(input.Text) > 1<<20 {
			return nil, errors.New("input must contain 1-1048576 bytes")
		}
		if input.Operation == "" {
			return nil, errors.New("operation_id required; query session.operation before retrying uncertain input")
		}
		server.mu.Lock()
		if controller := server.controllers[session.ID]; controller != nil && controller != connection {
			server.mu.Unlock()
			return nil, errors.New("session input is controlled by another attached client")
		}
		host := server.hosts[session.ID]
		server.mu.Unlock()
		if host == nil {
			return nil, errors.New("session is not running")
		}
		operation, fresh, err := server.Store.ReserveInput(session, input.Operation, input.Text)
		if err != nil || !fresh {
			return operation, err
		}
		server.mu.Lock()
		if controller := server.controllers[session.ID]; controller != nil && controller != connection {
			server.mu.Unlock()
			return nil, errors.New("session input is controlled by another attached client")
		}
		host = server.hosts[session.ID]
		if host != nil {
			server.controllers[session.ID] = connection
		}
		server.mu.Unlock()
		if host == nil {
			return nil, errors.New("session is not running")
		}
		err = host.Send(session.ID, input.Text)
		if err != nil {
			server.releaseControl(connection, session.ID)
		}
		if err == nil {
			operation.State = "submitted"
		}
		if _, persistErr := server.Store.AppendEvent(session, "operation.updated", operation); persistErr != nil {
			return nil, &control.Fault{Code: "operation_uncertain", Message: persistErr.Error()}
		}
		if err != nil {
			return operation, &control.Fault{Code: "operation_uncertain", Message: err.Error()}
		}
		return operation, nil
	case "session.stop", "session.unload":
		server.mu.Lock()
		host := server.hosts[session.ID]
		server.mu.Unlock()
		if host != nil {
			if err := host.Unload(session.ID); err != nil {
				return nil, err
			}
			if host.done != nil {
				select {
				case <-host.done:
				case <-connection.done:
					return nil, errors.New("connection closed while waiting for session stop")
				}
			}
		}
		return map[string]bool{"ok": true}, nil
	case "compute.execute":
		return server.executeOperation(context.Background(), connection, session, input.Command, input.Operation)
	}
	return nil, &control.Fault{Code: "unsupported_operation", Message: "unsupported operation"}
}

func (server *Server) streamEvents(connection *peer) {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-connection.done:
			return
		case <-ticker.C:
		}
		connection.attachMu.Lock()
		if err := server.streamBatch(connection); err != nil {
			connection.attachMu.Unlock()
			connection.conn.Close()
			return
		}
		connection.attachMu.Unlock()
	}
}

func (server *Server) streamBatch(connection *peer) error {
	connection.mu.Lock()
	attached := map[string]uint64{}
	for id, cursor := range connection.attached {
		attached[id] = cursor
	}
	connection.mu.Unlock()
	state := server.Store.Snapshot()
	for id, cursor := range attached {
		session, exists := state.Sessions[id]
		if !exists {
			continue
		}
		if _, err := server.authorize(connection, session.Workspace); err != nil {
			return err
		}
		events, err := server.Store.Events(session, cursor, 32)
		if err != nil {
			return err
		}
		for _, event := range events {
			if err = connection.sendEvent(session, event); err != nil {
				return err
			}
			cursor = event.Sequence
		}
		connection.mu.Lock()
		if previous, exists := connection.attached[id]; exists && previous == attached[id] {
			connection.attached[id] = cursor
		}
		connection.mu.Unlock()
	}
	return nil
}

func Init(directory, username, password string) error {
	if _, err := os.Stat(filepath.Join(directory, "config.json")); err == nil {
		return errors.New("already initialized")
	}
	store, err := OpenStore(directory)
	if err != nil {
		return err
	}
	defer store.Close()
	if len(store.Snapshot().Users) != 0 {
		return errors.New("data directory already contains users")
	}
	if err = store.AddUser(username, password, true); err != nil {
		return err
	}
	config := Config{Listen: "127.0.0.1:7443", HBA: []HBARule{{"127.0.0.0/8", "*", "*", "scram-sha-256"}, {"::1/128", "*", "*", "scram-sha-256"}}, Harnesses: map[string]HarnessConfig{}}
	data, _ := json.MarshalIndent(config, "", "  ")
	return os.WriteFile(filepath.Join(directory, "config.json"), append(data, '\n'), 0600)
}

func (server *Server) tokenSession(token string) (Session, error) {
	server.mu.Lock()
	defer server.mu.Unlock()
	for known, id := range server.tokens {
		if subtle.ConstantTimeCompare([]byte(token), []byte(known)) == 1 {
			session, exists := server.Store.Snapshot().Sessions[id]
			if exists {
				host := server.hosts[id]
				if host != nil && host.authorized() == nil {
					return session, nil
				}
			}
		}
	}
	return Session{}, fmt.Errorf("invalid session capability")
}
