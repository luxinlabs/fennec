package fenbase

import (
	"context"
	"errors"
	"fennec/internal/agentservice"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var _ agentservice.RuntimeHost = (*Host)(nil)
var _ agentservice.SessionStore = (*Store)(nil)

func runtimeProvenance(service agentservice.Service, session Session, profile agentservice.Profile, config HarnessConfig, epoch uint64) (agentservice.Provenance, error) {
	result := agentservice.Provenance{Profile: profile.Public(), ResumeNative: session.NativeID, Prepared: time.Now().UTC(), Source: "user/workspace", SandboxLocked: true}
	path, err := filepath.EvalSymlinks(config.Command[0])
	if err != nil {
		return result, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return result, err
	}
	executable, err := agentservice.Fingerprint([]any{path, info.Size(), info.ModTime().UnixNano(), config.Version})
	if err != nil {
		return result, err
	}
	configuration, err := agentservice.Fingerprint([]any{config, profile.Public()})
	if err != nil {
		return result, err
	}
	sandbox, err := agentservice.Fingerprint([]any{"fenbase-confined-v1", session.ID, config.ReadOnly, config.NetworkAllow, config.RemoteToolsOnly, profile.Gateway})
	if err != nil {
		return result, err
	}
	result.Key = agentservice.RuntimeKey{User: service.Scope.User, Workspace: service.Scope.Workspace, Harness: session.Harness, Executable: executable, Credential: service.CredentialReference(profile.Agent), CredentialRevision: profile.CredentialRevision, Config: configuration, Sandbox: sandbox, PrincipalEpoch: epoch}
	return result, nil
}

func (host *Host) Compatibility() agentservice.RuntimeKey { return host.key }
func (host *Host) Capabilities() agentservice.Capabilities {
	return agentservice.AdapterCapabilities(host.session.Harness)
}

func (host *Host) currentTurn() string {
	host.mu.Lock()
	defer host.mu.Unlock()
	if host.trajectoryTurn != "" {
		return host.trajectoryTurn
	}
	return host.turn
}

func (host *Host) redact(value string) string {
	host.mu.Lock()
	defer host.mu.Unlock()
	return host.redactInput(value)
}

func (host *Host) redactInput(value string) string {
	for _, secret := range host.secrets {
		value = strings.ReplaceAll(value, secret, "[credential]")
	}
	return value
}

func (host *Host) observeTurn(message map[string]any) {
	host.mu.Lock()
	defer host.mu.Unlock()
	if host.session.Harness == "opencode" {
		if message["id"] == host.turn {
			host.turn = ""
		}
		return
	}
	if host.protocol != "codex" {
		return
	}
	params, _ := message["params"].(map[string]any)
	if thread, _ := params["threadId"].(string); thread != "" && host.remote != "" && thread != host.remote {
		return
	}
	turn, _ := params["turn"].(map[string]any)
	id, _ := turn["id"].(string)
	if message["method"] == "turn/started" && id != "" && host.trajectoryTurn != "" {
		host.turn = id
	}
	if message["method"] == "turn/completed" && id == host.turn {
		host.turn = ""
	}
	if result, ok := message["result"].(map[string]any); ok && message["id"] == host.promptID && host.trajectoryTurn != "" {
		if turn, ok := result["turn"].(map[string]any); ok {
			if id, ok := turn["id"].(string); ok {
				host.turn = id
			}
		}
	}
}

func (host *Host) authorized() error {
	state := host.server.Store.Snapshot()
	owner, exists := state.Users[host.session.Owner]
	if !exists || owner.Epoch != host.key.PrincipalEpoch || !canAccess(owner, state.Workspaces[host.session.Workspace]) {
		return errors.New("session authority revoked")
	}
	return nil
}

func (host *Host) Send(session, text string) error {
	if session != host.session.ID {
		return errors.New("native runtime belongs to another session")
	}
	return host.Input(text)
}

func (host *Host) Unload(session string) error {
	if session != host.session.ID {
		return errors.New("native runtime belongs to another session")
	}
	host.mu.Lock()
	host.unloaded = true
	host.mu.Unlock()
	host.Stop()
	return nil
}

func (host *Host) Interrupt(session, turn string) error {
	if session != host.session.ID {
		return errors.New("native runtime belongs to another session")
	}
	if err := host.authorized(); err != nil {
		return err
	}
	if host.terminal != nil {
		_, err := host.terminal.call("terminal.interrupt", nil)
		return err
	}
	if !host.Capabilities().InterruptTurn {
		return errors.New("adapter does not support turn interruption")
	}
	host.mu.Lock()
	defer host.mu.Unlock()
	active := host.trajectoryTurn
	if active == "" {
		active = host.turn
	}
	if !host.ready || host.turn == "" || turn != active {
		return errors.New("active turn identity mismatch")
	}
	if err := host.authorized(); err != nil {
		return err
	}
	host.sequence++
	request := map[string]any{"jsonrpc": "2.0", "id": "interrupt", "method": "session/cancel", "params": map[string]any{"sessionId": host.remote}}
	if host.protocol == "codex" {
		request["method"] = "turn/interrupt"
		request["params"] = map[string]any{"threadId": host.remote, "turnId": host.turn}
	}
	if err := host.writeLocked(request); err != nil {
		return err
	}
	host.server.cancelExecutions(session, turn)
	_, err := host.server.Store.AppendEvent(host.session, "turn.interrupt_requested", agentservice.TurnItem{Turn: host.trajectoryTurn, State: "requested"})
	return err
}

func (server *Server) recordRuntime(service agentservice.Service, session Session, provenance agentservice.Provenance) error {
	if err := server.Store.UpdateSession(context.Background(), service.Scope, session.ID, func(current *Session) error {
		if current.Origin == nil {
			current.Origin = &provenance
		}
		current.Runtime = &provenance
		return nil
	}); err != nil {
		return err
	}
	_, err := server.Store.AppendEvent(session, "runtime.prepared", provenance)
	return err
}
