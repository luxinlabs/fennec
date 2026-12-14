package fenbase

import (
	"bytes"
	"encoding/json"
	"errors"
	"fennec/internal/agent"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// nativeSocketStream adapts the supervisor's existing newline JSON transport
// to app-server WebSockets. The supervisor keeps observing the same thread.
type nativeSocketStream struct {
	conn    *websocket.Conn
	pending *bytes.Reader
}

func dialNativeSocket(path string, pid int, wait time.Duration) (*nativeSocketStream, error) {
	deadline := time.Now().Add(wait)
	dialer := websocket.Dialer{HandshakeTimeout: time.Second, NetDial: func(_, _ string) (net.Conn, error) {
		return net.DialTimeout("unix", nativeSocketPath(path, pid), time.Second)
	}}
	for {
		conn, _, err := dialer.Dial("ws://localhost/", nil)
		if err == nil {
			conn.SetReadLimit(8 << 20)
			return &nativeSocketStream{conn: conn}, nil
		}
		if time.Now().After(deadline) {
			return nil, errors.New("native app-server socket is unavailable")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Codex advertises a symlink into its fixed /tmp/codex-daemon-0 directory.
// That directory is inside this process's private mount namespace, not the
// server's /tmp. Resolve only this reserved alias through the live sandbox
// process; do not expose host temporary files or share socket directories.
func nativeSocketPath(path string, pid int) string {
	target, err := os.Readlink(path)
	if err == nil && pid > 0 && filepath.Dir(target) == "/tmp/codex-daemon-0" {
		return filepath.Join("/proc", strconv.Itoa(pid), "root", target)
	}
	return path
}
func (stream *nativeSocketStream) Read(data []byte) (int, error) {
	if stream.pending == nil || stream.pending.Len() == 0 {
		_, message, err := stream.conn.ReadMessage()
		if err != nil {
			return 0, err
		}
		stream.pending = bytes.NewReader(append(message, '\n'))
	}
	return stream.pending.Read(data)
}
func (stream *nativeSocketStream) Write(data []byte) (int, error) {
	stream.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if err := stream.conn.WriteMessage(websocket.TextMessage, bytes.TrimSpace(data)); err != nil {
		return 0, err
	}
	return len(data), nil
}
func (stream *nativeSocketStream) Close() error { return stream.conn.Close() }

// Each attachment has its own native client, scoped to one Fenbase principal,
// connection, runtime generation and thread. No provider credential crosses it.
type nativeAttachment struct {
	stream   *nativeSocketStream
	terminal *serverTerminal
	host     *Host
	messages chan json.RawMessage
	done     chan struct{}
	once     sync.Once
	write    sync.Mutex
}

func (attachment *nativeAttachment) close() {
	attachment.once.Do(func() {
		close(attachment.done)
		if attachment.stream != nil {
			attachment.stream.Close()
		}
		if attachment.terminal != nil {
			attachment.terminal.stop()
		}
		attachment.host.mu.Lock()
		attachment.host.nativeClients--
		attachment.host.mu.Unlock()
	})
}
func (connection *peer) closeNativeAttachments() {
	connection.mu.Lock()
	defer connection.mu.Unlock()
	for id, attachment := range connection.native {
		attachment.close()
		delete(connection.native, id)
	}
}

// nativeAttachmentLimit bounds one connection's native attachments. The Mac
// daemon carries every open native UI over its single connection (FEN-1395).
const nativeAttachmentLimit = 64

// NativeThreadPlaceholder stands for the attached thread's identifier in the
// startup requests a client sends before it knows which thread it will get.
const NativeThreadPlaceholder = "{{fenbase.thread}}"

type nativeOpenOptions struct {
	// Ensure prepares, starts and waits for the runtime first, so a client
	// needs one request instead of four (FEN-1395).
	Ensure bool
	// Only "app-server" leaves a terminal UI unopened and reports its kind.
	Only string
	// Preflight holds the native UI's predicted startup requests. The server
	// runs them next to the app-server and returns what it answered.
	Preflight []json.RawMessage
}

// ensureReady starts the session's runtime when it is not loaded and waits
// until it can accept a native client.
func (server *Server) ensureReady(connection *peer, session Session, wait time.Duration) (*Host, error) {
	if session.Location == "local" {
		return nil, errors.New("local_session: this session runs on " + session.Host + "; use it from that computer")
	}
	deadline := time.Now().Add(wait)
	started := false
	for {
		server.mu.Lock()
		host := server.hosts[session.ID]
		server.mu.Unlock()
		if host == nil {
			if started {
				return nil, errors.New("session runtime stopped before becoming ready")
			}
			if _, err := server.startHost(connection, session); err != nil && err.Error() != "session already running" {
				return nil, err
			}
			started = true
			continue
		}
		host.mu.Lock()
		ready := host.ready
		host.mu.Unlock()
		if ready {
			return host, nil
		}
		if time.Now().After(deadline) {
			return nil, errors.New("session runtime did not become ready in time")
		}
		timer := time.NewTimer(5 * time.Millisecond)
		select {
		case <-host.done:
			timer.Stop()
			return nil, errors.New("session runtime stopped before becoming ready")
		case <-connection.done:
			timer.Stop()
			return nil, io.EOF
		case <-timer.C:
		}
	}
}

func (server *Server) openNative(connection *peer, session Session, options nativeOpenOptions) (any, error) {
	var host *Host
	began := time.Now()
	if options.Ensure {
		if _, err := server.prepareNativeUI(connection, session); err != nil {
			return nil, err
		}
		var err error
		if host, err = server.ensureReady(connection, session, 30*time.Second); err != nil {
			return nil, err
		}
	} else {
		server.mu.Lock()
		host = server.hosts[session.ID]
		server.mu.Unlock()
	}
	if host == nil {
		return nil, errors.New("session is not running; resume it before attaching")
	}
	host.mu.Lock()
	socket, ready, thread := host.nativeSocket, host.ready, host.remote
	terminalHost := host.terminal
	host.mu.Unlock()
	if socket == "" && terminalHost == nil {
		return nil, errors.New("this agent runtime does not expose a native remote UI")
	}
	if !ready || (thread == "" && terminalHost == nil) {
		return nil, errors.New("native session is not ready")
	}
	if terminalHost != nil && options.Only == "app-server" {
		return map[string]any{"agent": session.Harness, "ui": "terminal", "ensured": options.Ensure}, nil
	}
	connection.mu.Lock()
	full := len(connection.native) >= nativeAttachmentLimit
	connection.mu.Unlock()
	if full {
		return nil, errors.New("too many native attachments")
	}
	if terminalHost != nil {
		terminal, err := terminalHost.attach()
		if err != nil {
			return nil, err
		}
		attachment := &nativeAttachment{terminal: terminal, host: host, done: make(chan struct{})}
		host.mu.Lock()
		host.nativeClients++
		host.mu.Unlock()
		id, err := connection.adoptNative(attachment)
		if err != nil {
			return nil, err
		}
		return map[string]any{"attachment": id, "agent": session.Harness, "ui": "terminal", "ensured": options.Ensure}, nil
	}
	readyAfter := time.Since(began)
	attachment, err := newNativeAttachment(host, socket)
	if err != nil {
		return nil, err
	}
	result := map[string]any{"thread_id": thread, "agent": session.Harness, "ensured": options.Ensure}
	// Where the server spent the request, for attributing a slow launch.
	result["ready_ms"], result["connect_ms"] = readyAfter.Milliseconds(), (time.Since(began) - readyAfter).Milliseconds()
	if len(options.Preflight) > 0 {
		replay, done, timings, err := attachment.preflight(options.Preflight, thread)
		if err != nil {
			attachment.close()
			return nil, err
		}
		result["preflight"], result["preflight_done"], result["preflight_timings"] = replay, done, timings
	}
	go attachment.pump()
	id, err := connection.adoptNative(attachment)
	if err != nil {
		return nil, err
	}
	result["attachment"] = id
	return result, nil
}

// newNativeAttachment connects a second client to the session's app-server.
func newNativeAttachment(host *Host, socket string) (*nativeAttachment, error) {
	stream, err := dialNativeSocket(socket, host.command.Process.Pid, time.Second)
	if err != nil {
		return nil, err
	}
	host.mu.Lock()
	host.nativeClients++
	host.mu.Unlock()
	return &nativeAttachment{stream: stream, host: host, messages: make(chan json.RawMessage, 256), done: make(chan struct{})}, nil
}

// pump queues what the app-server sends for the client's reads. Closing the
// attachment, which its connection does when it ends, stops it.
func (attachment *nativeAttachment) pump() {
	defer attachment.close()
	for {
		_, data, err := attachment.stream.conn.ReadMessage()
		if err != nil {
			return
		}
		select {
		case attachment.messages <- attachment.host.nativeClientMessage(data):
		case <-attachment.done:
			return
		case <-attachment.host.done:
			return
		}
	}
}

// adoptNative gives an attachment to this connection; a refused one is closed.
func (connection *peer) adoptNative(attachment *nativeAttachment) (string, error) {
	connection.mu.Lock()
	select {
	case <-connection.done:
		connection.mu.Unlock()
		attachment.close()
		return "", io.EOF
	default:
	}
	if len(connection.native) >= nativeAttachmentLimit {
		connection.mu.Unlock()
		attachment.close()
		return "", errors.New("too many native attachments")
	}
	id := randomToken()
	if connection.native == nil {
		connection.native = map[string]*nativeAttachment{}
	}
	connection.native[id] = attachment
	connection.mu.Unlock()
	return id, nil
}

// nativeThreadOverrides are the fields of a thread request the server never
// takes from a native client: it already prepared this session's history,
// policy and working directory.
var nativeThreadOverrides = []string{"path", "history", "cwd", "environments", "sandbox", "sandboxPolicy", "approvalPolicy", "approvalsReviewer", "config", "baseInstructions", "developerInstructions", "permissions", "permissionProfile"}

// NativeStartupRequest describes one message a native UI sent while starting.
type NativeStartupRequest struct {
	ID     json.RawMessage
	Method string
	// Key is equal for two requests the server answers alike: the method and
	// its parameters without the fields the server replaces or ignores, with
	// the thread written as NativeThreadPlaceholder.
	Key string
	// Portable is the message without its identifier and with the thread as
	// NativeThreadPlaceholder, as it is kept to predict the next startup.
	Portable json.RawMessage
	// Startup reports that the method may be run ahead of the UI.
	Startup bool
}

// ParseNativeStartupRequest reads a native UI's request or notification for
// the client side of the startup preflight. It reports false for a response.
func ParseNativeStartupRequest(data []byte, thread string) (NativeStartupRequest, bool) {
	if thread != "" {
		data = bytes.ReplaceAll(data, []byte(thread), []byte(NativeThreadPlaceholder))
	}
	var message map[string]json.RawMessage
	if json.Unmarshal(data, &message) != nil {
		return NativeStartupRequest{}, false
	}
	request := NativeStartupRequest{ID: message["id"]}
	if string(request.ID) == "null" {
		request.ID = nil
	}
	json.Unmarshal(message["method"], &request.Method)
	if request.Method == "" {
		return NativeStartupRequest{}, false
	}
	var params map[string]json.RawMessage
	if raw := message["params"]; len(raw) > 0 && string(raw) != "null" && json.Unmarshal(raw, &params) != nil {
		// Parameters that are not an object are compared as written.
		request.Key = request.Method + "\n" + string(raw)
	} else {
		switch {
		case strings.HasPrefix(request.Method, "thread/") || strings.HasPrefix(request.Method, "turn/"):
			for _, key := range nativeThreadOverrides {
				delete(params, key)
			}
			if request.Method == "thread/resume" {
				delete(params, "model")
				delete(params, "modelProvider")
			}
		case request.Method == "config/read" || request.Method == "permissionProfile/list":
			delete(params, "cwd")
		case request.Method == "skills/list":
			delete(params, "cwds")
		}
		request.Key = request.Method + "\n" + string(payload(params))
	}
	delete(message, "id")
	request.Portable = payload(message)
	switch request.Method {
	case "turn/start", "turn/steer", "turn/interrupt", "thread/compact/start", "thread/unsubscribe", "thread/name/set", "thread/settings/update":
	default:
		request.Startup = true
	}
	return request, true
}

// nativePreflightMethods are the startup requests a native UI makes before
// its first frame that only read state, plus the two that bind this
// attachment's own connection (initialize, thread/resume). Nothing here
// starts a turn or changes the thread.
var nativePreflightMethods = map[string]bool{
	"initialize": true, "initialized": true, "model/list": true, "modelProvider/list": true,
	"permissionProfile/list": true, "account/read": true, "account/rateLimits/read": true,
	"config/read": true, "configRequirements/read": true, "mcpServerStatus/list": true,
	"skills/list": true, "plugin/list": true, "experimentalFeature/list": true,
	"collaborationMode/list": true, "thread/resume": true, "thread/read": true,
	"thread/turns/list": true, "thread/items/list": true,
}

// nativePreflightTiming is how long the app-server took over one startup
// request, reported so a slow launch can be attributed.
type nativePreflightTiming struct {
	Method       string  `json:"method"`
	Milliseconds float64 `json:"ms"`
}

const (
	nativePreflightRequests = 96
	nativePreflightBytes    = 64 << 10
)

// preflight runs a native UI's predicted startup requests in order, before
// the UI itself is connected, and returns every message the app-server sent
// meanwhile. Across a slow link this replaces one round trip per request with
// none (FEN-1395). Each request passes the same validation as a live one; a
// request the attachment may not make gets the refusal a live one would get,
// and the first request outside the startup set ends the preflight. done
// counts the requests that were handled.
func (attachment *nativeAttachment) preflight(requests []json.RawMessage, thread string) ([]json.RawMessage, int, []nativePreflightTiming, error) {
	replay := []json.RawMessage{}
	done := 0
	timings := []nativePreflightTiming{}
	if len(requests) > nativePreflightRequests {
		requests = requests[:nativePreflightRequests]
	}
	deadline := time.Now().Add(8 * time.Second)
	defer attachment.stream.conn.SetReadDeadline(time.Time{})
	for _, raw := range requests {
		if len(raw) > nativePreflightBytes {
			break
		}
		raw = bytes.ReplaceAll(raw, []byte(NativeThreadPlaceholder), []byte(thread))
		var head struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(raw, &head) != nil || head.Method == "" {
			break
		}
		data, err := attachment.validate(raw)
		if err != nil {
			if len(head.ID) == 0 {
				break
			}
			replay = append(replay, payload(map[string]any{"id": head.ID, "error": map[string]any{"code": -32000, "message": err.Error()}}))
			done++
			continue
		}
		if !nativePreflightMethods[head.Method] {
			break
		}
		if err := attachment.host.authorized(); err != nil {
			return nil, 0, nil, err
		}
		started := time.Now()
		if _, err := attachment.stream.Write(data); err != nil {
			return nil, 0, nil, err
		}
		done++
		for len(head.ID) > 0 {
			attachment.stream.conn.SetReadDeadline(deadline)
			_, message, err := attachment.stream.conn.ReadMessage()
			if err != nil {
				return nil, 0, nil, errors.New("native startup preflight did not complete")
			}
			if visible := attachment.host.nativeClientMessage(message); visible != nil {
				replay = append(replay, visible)
			}
			var reply struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if json.Unmarshal(message, &reply) == nil && reply.Method == "" && bytes.Equal(bytes.TrimSpace(reply.ID), bytes.TrimSpace(head.ID)) {
				break
			}
		}
		if len(head.ID) > 0 {
			timings = append(timings, nativePreflightTiming{Method: head.Method, Milliseconds: float64(time.Since(started).Microseconds()) / 1000})
		}
	}
	return replay, done, timings, nil
}

func (server *Server) nativeOperation(connection *peer, session Session, message Message) (any, error) {
	var input struct {
		Attachment string            `json:"attachment"`
		Message    json.RawMessage   `json:"message"`
		Messages   []json.RawMessage `json:"messages"`
		Batch      bool              `json:"batch"`
		Ensure     bool              `json:"ensure"`
		Only       string            `json:"only"`
		Preflight  []json.RawMessage `json:"preflight"`
	}
	if err := json.Unmarshal(message.Data, &input); err != nil {
		return nil, err
	}
	if message.Type == "session.tui.open" {
		return server.openNative(connection, session, nativeOpenOptions{Ensure: input.Ensure, Only: input.Only, Preflight: input.Preflight})
	}
	connection.mu.Lock()
	attachment := connection.native[input.Attachment]
	connection.mu.Unlock()
	if attachment == nil || attachment.host.session.ID != session.ID {
		return nil, errors.New("native attachment expired; reattach to the session")
	}
	if message.Type == "session.tui.close" {
		attachment.close()
		connection.mu.Lock()
		delete(connection.native, input.Attachment)
		connection.mu.Unlock()
		return map[string]bool{"ok": true}, nil
	}
	select {
	case <-attachment.host.done:
		return nil, errors.New("native runtime exited; reattach to the session")
	default:
	}
	if attachment.terminal != nil {
		var request terminalInput
		if err := json.Unmarshal(message.Data, &request); err != nil {
			return nil, err
		}
		if message.Type == "session.tui.read" {
			request.WaitMS = 15000
		}
		return attachment.terminal.operate("terminal."+strings.TrimPrefix(message.Type, "session.tui."), request)
	}
	if message.Type == "session.tui.resize" {
		return nil, errors.New("native Codex UI sizes itself locally")
	}
	if message.Type == "session.tui.read" {
		timer := time.NewTimer(20 * time.Second)
		defer timer.Stop()
		select {
		case data := <-attachment.messages:
			if !input.Batch {
				return map[string]any{"message": data}, nil
			}
			// One answer carries everything already queued: across a slow
			// link a reply per message made streaming one message per round
			// trip (FEN-1395).
			batch, size := []json.RawMessage{data}, len(data)
			for len(batch) < 256 && size < 1<<20 {
				select {
				case next := <-attachment.messages:
					batch = append(batch, next)
					size += len(next)
					continue
				default:
				}
				break
			}
			return map[string]any{"messages": batch}, nil
		case <-attachment.done:
			return nil, io.EOF
		case <-connection.done:
			return nil, io.EOF
		case <-timer.C:
			return map[string]any{}, nil
		}
	}
	attachment.write.Lock()
	defer attachment.write.Unlock()
	if len(input.Messages) > 0 {
		// A batch keeps the order the UI wrote in. Each message is judged
		// alone; a refused one is reported at its position.
		if len(input.Messages) > 256 {
			return nil, errors.New("too many native messages")
		}
		if err := attachment.host.authorized(); err != nil {
			return nil, err
		}
		refused := make([]string, len(input.Messages))
		for index, item := range input.Messages {
			if len(item) == 0 || len(item) > 1<<20 {
				refused[index] = "invalid native message size"
				continue
			}
			data, err := attachment.validate(item)
			if err != nil {
				refused[index] = err.Error()
				continue
			}
			if _, err := attachment.stream.Write(data); err != nil {
				return nil, err
			}
		}
		return map[string]any{"ok": true, "errors": refused}, nil
	}
	if len(input.Message) == 0 || len(input.Message) > 1<<20 {
		return nil, errors.New("invalid native message size")
	}
	if err := attachment.host.authorized(); err != nil {
		return nil, err
	}
	data, err := attachment.validate(input.Message)
	if err != nil {
		return nil, err
	}
	_, err = attachment.stream.Write(data)
	return map[string]bool{"ok": err == nil}, err
}

// A native client can operate this thread, never create a second thread,
// change server credentials/configuration, or invoke an unconfined exec API.
func (attachment *nativeAttachment) validate(data json.RawMessage) ([]byte, error) {
	var message map[string]json.RawMessage
	if err := json.Unmarshal(data, &message); err != nil {
		return nil, err
	}
	var method string
	json.Unmarshal(message["method"], &method)
	if method == "" {
		// Native server requests are answered on the connection that received
		// them. App-server validates the request ID and approval payload.
		if len(message["id"]) == 0 || (len(message["result"]) == 0 && len(message["error"]) == 0) {
			return nil, errors.New("invalid native response")
		}
		return data, nil
	}
	var params map[string]json.RawMessage
	if raw := message["params"]; len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, err
		}
	}
	if params == nil {
		params = map[string]json.RawMessage{}
	}
	// Explicit native permission changes affect only Codex's inner sandbox.
	// Fenbase's outer tenant sandbox remains authoritative, even in full access.
	// Resume must not import the local computer's policy or filesystem roots.
	var approval, sandbox, permissions json.RawMessage
	if method == "thread/settings/update" {
		approval = params["approvalPolicy"]
		permissions = params["permissions"]
		if raw := params["sandboxPolicy"]; len(raw) > 0 && string(raw) != "null" {
			var policy map[string]json.RawMessage
			if err := json.Unmarshal(raw, &policy); err != nil {
				return nil, errors.New("invalid native sandbox policy")
			}
			var kind string
			json.Unmarshal(policy["type"], &kind)
			switch kind {
			case "readOnly", "dangerFullAccess":
			case "workspaceWrite":
				policy["writableRoots"] = payload([]string{})
			default:
				return nil, errors.New("unsupported native sandbox policy")
			}
			sandbox = payload(policy)
		}
	}
	attachment.host.mu.Lock()
	thread := attachment.host.remote
	attachment.host.mu.Unlock()
	switch method {
	case "initialize", "initialized", "model/list", "modelProvider/list", "permissionProfile/list", "account/read", "account/rateLimits/read", "config/read", "configRequirements/read", "mcpServerStatus/list", "skills/list", "plugin/list", "experimentalFeature/list", "collaborationMode/list":
	case "thread/resume", "thread/read", "thread/turns/list", "thread/items/list", "thread/name/set", "thread/settings/update", "turn/start", "turn/steer", "turn/interrupt", "thread/compact/start", "thread/unsubscribe":
		var requested string
		json.Unmarshal(params["threadId"], &requested)
		if requested != thread {
			return nil, errors.New("native request must target the attached thread")
		}
		// Never accept alternate history/path or execution-policy overrides from
		// local configuration. The server already prepared this session's policy.
		for _, key := range nativeThreadOverrides {
			delete(params, key)
		}
	default:
		return nil, errors.New("native method is not available for this attachment: " + method)
	}
	if method == "thread/resume" {
		// Resume the server's effective model, not a local CLI default.
		delete(params, "model")
		delete(params, "modelProvider")
	}
	if method == "thread/settings/update" {
		if len(approval) > 0 {
			params["approvalPolicy"] = approval
			params["approvalsReviewer"] = payload("user")
		}
		if len(sandbox) > 0 {
			params["sandboxPolicy"] = sandbox
		}
		if len(permissions) > 0 {
			params["permissions"] = permissions
		}
	}
	if method == "config/read" || method == "permissionProfile/list" {
		params["cwd"] = payload(attachment.host.server.Store.WorkPath(attachment.host.session.Workspace))
	}
	if method == "skills/list" {
		params["cwds"] = payload([]string{attachment.host.server.Store.WorkPath(attachment.host.session.Workspace)})
	}
	message["params"] = payload(params)
	return json.Marshal(message)
}

// app-server fans a resolved request out to all thread subscribers. Retire
// the supervisor's durable approval when a native UI supplies the answer.
func (host *Host) observeNativeResolution(message map[string]any) {
	if host.protocol != "codex" || message["method"] != "serverRequest/resolved" {
		return
	}
	params, _ := message["params"].(map[string]any)
	id := string(payload(params["requestId"]))
	host.mu.Lock()
	defer host.mu.Unlock()
	for key, approval := range host.approvals {
		if string(payload(approval.NativeID)) != id || approval.Request.State != "pending" {
			continue
		}
		approval.Request.State = "resolved"
		approval.Request.Decision = "native_ui"
		if _, err := host.server.Store.AppendEvent(host.session, "request.resolved", approval.Request); err == nil {
			host.approvals[key] = approval
		}
	}
}

// UI entries opt into persistent native terminals. Headless automation keeps
// its protocol adapter until a person explicitly attaches. Never interrupt an
// in-flight headless turn merely to switch its presentation.
func (server *Server) prepareNativeUI(connection *peer, session Session) (any, error) {
	if agent.ConfigID(session.Harness) == "codex" || session.NativeUI {
		return map[string]bool{"ok": true}, nil
	}
	lock := server.workspaceLock("native-ui/" + session.ID)
	lock.Lock()
	defer lock.Unlock()
	server.mu.Lock()
	host := server.hosts[session.ID]
	server.mu.Unlock()
	if host != nil && host.currentTurn() != "" {
		return nil, errors.New("this session is finishing a headless turn; attach again when it completes")
	}
	if err := server.Store.Update(func(state *State) error {
		item := state.Sessions[session.ID]
		item.NativeUI = true
		state.Sessions[session.ID] = item
		return nil
	}); err != nil {
		return nil, err
	}
	if host != nil {
		host.Stop()
		timer := time.NewTimer(30 * time.Second)
		defer timer.Stop()
		select {
		case <-host.done:
		case <-connection.done:
			return nil, io.EOF
		case <-timer.C:
			return nil, errors.New("waiting for the previous runtime to stop; attach again")
		}
	}
	return map[string]bool{"ok": true}, nil
}

// Keep protocol IDs, enum values and method names intact. Credential
// configuration fields are not UI state; redact them before forwarding.
func (host *Host) nativeClientMessage(data []byte) json.RawMessage {
	var value any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if decoder.Decode(&value) != nil {
		return nil
	}
	var visit func(any)
	visit = func(value any) {
		switch object := value.(type) {
		case map[string]any:
			for key, item := range object {
				normalized := strings.ToLower(strings.ReplaceAll(key, "_", ""))
				switch normalized {
				case "apikey", "token", "authtoken", "accesstoken", "refreshtoken", "idtoken", "bearertoken", "authorization", "password", "secret":
					object[key] = "[credential]"
					continue
				}
				upper := strings.ToUpper(key)
				if strings.HasSuffix(upper, "_TOKEN") || strings.HasSuffix(upper, "_API_KEY") || strings.HasSuffix(upper, "_SECRET") {
					object[key] = "[credential]"
					continue
				}
				if text, ok := item.(string); ok && (key == "text" || key == "delta" || key == "output") {
					object[key] = host.redact(text)
				} else {
					visit(item)
				}
			}
		case []any:
			for _, item := range object {
				visit(item)
			}
		}
	}
	visit(value)
	return payload(value)
}
