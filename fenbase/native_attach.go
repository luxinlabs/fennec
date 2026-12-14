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
		time.Sleep(50 * time.Millisecond)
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
func (server *Server) nativeOperation(connection *peer, session Session, message Message) (any, error) {
	var input struct {
		Attachment string          `json:"attachment"`
		Message    json.RawMessage `json:"message"`
	}
	if err := json.Unmarshal(message.Data, &input); err != nil {
		return nil, err
	}
	if message.Type == "session.tui.open" {
		server.mu.Lock()
		host := server.hosts[session.ID]
		server.mu.Unlock()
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
		connection.mu.Lock()
		defer connection.mu.Unlock()
		if len(connection.native) >= 4 {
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
			id := randomToken()
			if connection.native == nil {
				connection.native = map[string]*nativeAttachment{}
			}
			connection.native[id] = attachment
			return map[string]string{"attachment": id, "agent": session.Harness, "ui": "terminal"}, nil
		}
		stream, err := dialNativeSocket(socket, host.command.Process.Pid, time.Second)
		if err != nil {
			return nil, err
		}
		attachment := &nativeAttachment{stream: stream, host: host, messages: make(chan json.RawMessage, 32), done: make(chan struct{})}
		host.mu.Lock()
		host.nativeClients++
		host.mu.Unlock()
		id := randomToken()
		if connection.native == nil {
			connection.native = map[string]*nativeAttachment{}
		}
		connection.native[id] = attachment
		go func() {
			defer attachment.close()
			for {
				_, data, err := stream.conn.ReadMessage()
				if err != nil {
					return
				}
				select {
				case attachment.messages <- host.nativeClientMessage(data):
				case <-attachment.done:
					return
				case <-host.done:
					return
				case <-connection.done:
					return
				}
			}
		}()
		return map[string]string{"attachment": id, "thread_id": thread, "agent": session.Harness}, nil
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
			return map[string]any{"message": data}, nil
		case <-attachment.done:
			return nil, io.EOF
		case <-connection.done:
			return nil, io.EOF
		case <-timer.C:
			return map[string]any{}, nil
		}
	}
	if len(input.Message) == 0 || len(input.Message) > 1<<20 {
		return nil, errors.New("invalid native message size")
	}
	attachment.write.Lock()
	defer attachment.write.Unlock()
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
		for _, key := range []string{"path", "history", "cwd", "environments", "sandbox", "sandboxPolicy", "approvalPolicy", "approvalsReviewer", "config", "baseInstructions", "developerInstructions", "permissions", "permissionProfile"} {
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
