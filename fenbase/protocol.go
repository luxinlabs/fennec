package fenbase

import (
	"encoding/json"
	"errors"
	"fennec/internal/agentservice"
	"fennec/internal/control"
	cloudruntime "fennec/internal/runtime"
	"strings"
	"time"

	"github.com/google/uuid"
)

func (connection *peer) sendControl(response control.Response) error {
	connection.write.Lock()
	defer connection.write.Unlock()
	connection.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return connection.conn.WriteJSON(response)
}

func (connection *peer) sendEvent(session Session, event Event) error {
	if !connection.controlProtocol {
		return connection.send(Message{Version: 1, Type: "session.output", Session: session.ID, Workspace: session.Workspace, Data: payload(event)})
	}
	connection.write.Lock()
	defer connection.write.Unlock()
	connection.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return connection.conn.WriteJSON(control.Request{Version: control.Version, Method: "sessions.event", Params: payload(agentservice.SessionNotification{SessionID: session.ID, Workspace: session.Workspace, Event: event})})
}

func decodeRequest(raw json.RawMessage, workspace string) (Message, bool, error) {
	var request control.Request
	if err := json.Unmarshal(raw, &request); err != nil {
		return Message{}, false, err
	}
	if request.Method == "" {
		var message Message
		err := json.Unmarshal(raw, &message)
		return message, false, err
	}
	if request.Version != control.Version || request.ID == "" {
		return Message{}, true, errors.New("unsupported control protocol version or missing request ID")
	}
	var params agentservice.SessionParams
	if len(request.Params) > 0 && json.Unmarshal(request.Params, &params) != nil {
		return Message{}, true, errors.New("invalid session parameters")
	}
	method := request.Method
	if strings.HasPrefix(method, "sessions.") {
		method = "session." + strings.TrimPrefix(method, "sessions.")
	}
	if method == "session.resume" {
		method = "session.start"
	}
	if request.Method == "sessions.list" || request.Method == "sessions.refresh" {
		method = "sessions.list"
	}
	if method == "session.read" {
		method = "trajectory.export"
	}
	if method == "session.send" {
		method = "session.input"
	}
	if params.ExpectedRuntimeID != "" && params.ExpectedRuntimeID != workspace {
		return Message{}, true, errors.New("session runtime mismatch")
	}
	return Message{Version: 1, ID: request.ID, Type: method, Workspace: workspace, Session: params.SessionID, Data: request.Params}, true, nil
}

func (server *Server) clientSessionListing(sessions []Session) any {
	terminals := make([]cloudruntime.LocalTerminal, 0, len(sessions))
	for _, session := range sessions {
		id := session.ID
		if parsed, err := uuid.Parse(id); err == nil {
			id = strings.ReplaceAll(parsed.String(), "-", "")
		}
		state := "live"
		if session.State == "stopped" || session.State == "failed" || session.State == "archived" {
			state = "exited"
		}
		status := "idle"
		if session.State == "failed" {
			status = "error"
		}
		server.mu.Lock()
		host := server.hosts[session.ID]
		server.mu.Unlock()
		if host != nil {
			host.mu.Lock()
			if host.terminal != nil && host.terminal.status != "" {
				status = host.terminal.status
			}
			if host.trajectoryTurn != "" {
				status = "working"
			}
			for _, approval := range host.approvals {
				if approval.Request.State == "pending" {
					status = "blocked"
				}
			}
			host.mu.Unlock()
		}
		terminals = append(terminals, cloudruntime.LocalTerminal{ID: id, Address: "tfenbase" + id, Name: session.Harness, Title: server.adminState().title(server.Store, session), Agent: session.Harness, State: state, Status: payload(map[string]string{"state": status}), Labels: map[string]string{"fennec.session": id, "fennec.agent": session.Harness, "fennec.workspace": session.Workspace}})
	}
	return map[string]any{"terminals": terminals, "sessions": sessions}
}
