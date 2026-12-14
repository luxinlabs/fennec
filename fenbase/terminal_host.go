package fenbase

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fennec/internal/agent"
	"fennec/internal/agentcmd"
	"fennec/internal/agentservice"
	r "fennec/internal/runtime"
	"fennec/internal/setup"
	"fennec/internal/transcript"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/creack/pty"
	"github.com/google/uuid"
)

// Native agents without a remote UI remain full TUIs owned by hc, as in
// Fennec. Only the protocol suffix is removed; pinned executables/interpreters
// and all sandbox/provider preparation are shared with the protocol hosts.
func nativeTerminalCommand(id string, command []string) []string {
	command = append([]string(nil), command...)
	suffix := installedLaunches[agent.ConfigID(id)].arguments
	if len(suffix) > 0 && len(command) > len(suffix) && slices.Equal(command[len(command)-len(suffix):], suffix) {
		command = command[:len(command)-len(suffix)]
	}
	switch id {
	case "codex":
		// As on a Fennec cloud computer: the session's sandbox is the
		// confinement, Codex's own would be a second one inside it.
		command = append(command, "--no-daemon", "-c", `sandbox_mode="danger-full-access"`, "-c", `approval_policy="never"`)
	case "claude":
		command = append(command, "--permission-mode", "bypassPermissions")
	case "cursor":
		command = append(command, "--force", "--trust", "--sandbox", "disabled")
	case "grok":
		command = append(command, "--always-approve", "--trust")
	case "agy":
		command = append(command, "--dangerously-skip-permissions")
	case "kimi":
		command = append(command, "--auto")
	case "zcode":
		command = append(command, "--mode", "yolo")
	}
	return append(command, agentcmd.NoUpdateArguments(id)...)
}

type hostTerminal struct {
	host                                *Host
	core                                *terminalCore
	address, home, agentHome, directory string
	status                              string
	stopRequested                       atomic.Bool
}

func (terminal *hostTerminal) call(method string, params map[string]any) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if params == nil {
		params = map[string]any{}
	}
	params["terminal"] = terminal.address
	return terminal.core.call(ctx, method, params)
}
func (terminal *hostTerminal) send(text string) error {
	if err := terminal.host.authorized(); err != nil {
		return err
	}
	_, err := terminal.call("terminal.send", map[string]any{"text": text, "force": false})
	return err
}
func (terminal *hostTerminal) stop() {
	terminal.stopRequested.Store(true)
	terminal.call("terminal.kill", nil)
}
func terminalAgentHome(home, id string, environment []string) string {
	locations := map[string][2]string{"claude": {"CLAUDE_CONFIG_DIR", ".claude"}, "pi": {"PI_CODING_AGENT_DIR", ".pi/agent"}, "kimi": {"KIMI_CODE_HOME", ".kimi-code"}, "opencode": {"XDG_DATA_HOME", ".local/share"}, "cursor": {"CURSOR_CONFIG_DIR", ".cursor"}, "grok": {"GROK_HOME", ".grok"}}
	location := locations[id]
	root := filepath.Join(home, location[1])
	for _, entry := range environment {
		if value, ok := strings.CutPrefix(entry, location[0]+"="); ok {
			root = value
		}
	}
	return root
}
func (server *Server) startTerminalHost(connection *peer, session Session, service agentservice.Service, prepared agentservice.Prepared, provenance agentservice.Provenance, config HarnessConfig, sandbox sandboxProfile, token, mcpURL string, stopAgent func()) (any, error) {
	home := filepath.Join(server.Store.SessionPath(session.Workspace, session.ID), "home")
	agentHome := terminalAgentHome(home, session.Harness, sandbox.Environment)
	if session.Harness == "claude" {
		if err := setup.PrepareClaudeLaunch(setup.ClaudeProfile(home, agentHome), sandbox.Directory); err != nil {
			stopAgent()
			return nil, err
		}
		sandbox.Environment = append(sandbox.Environment, "IS_SANDBOX=1")
	}
	if session.Harness == "opencode" && strings.HasPrefix(config.Version, "2.") {
		sandbox.Command = append(sandbox.Command, "--auto")
	}
	if session.Harness == "claude" && session.NativeID != "" {
		matches, _ := filepath.Glob(filepath.Join(agentHome, "projects", "*", session.NativeID+".jsonl"))
		if len(matches) == 0 {
			for i := 1; i+1 < len(sandbox.Command); i++ {
				if sandbox.Command[i] == "--resume" && sandbox.Command[i+1] == session.NativeID {
					sandbox.Command = append(sandbox.Command[:i], sandbox.Command[i+2:]...)
					break
				}
			}
			sandbox.Command = append(sandbox.Command, "--session-id", session.NativeID)
		}
	}
	if session.Harness == "claude" && session.NativeID == "" {
		session.NativeID = uuid.NewString()
		sandbox.Command = append(sandbox.Command, "--session-id", session.NativeID)
	}
	// The same native history resolver used by Fennec supplies exact resume
	// arguments. Every agent has a session-private home, never another chat's
	// latest conversation in a shared account directory.
	if session.Harness != "claude" && session.Harness != "pi" {
		if _, args, err := r.ResumeArguments(agentHome, session.Harness, sandbox.Directory, session.ID, sandbox.Command[0]); err == nil {
			sandbox.Command = append(sandbox.Command, args...)
		} else if !errors.Is(err, r.ErrResumeUnavailable) {
			stopAgent()
			return nil, err
		}
	}
	// /dev/tty resolves only this process's controlling terminal. Some
	// native UIs open it directly instead of using their inherited stdin.
	if _, err := os.Stat("/dev/tty"); err == nil {
		sandbox.Writable = append(sandbox.Writable, "/dev/tty")
	}
	sandbox.Environment = append(sandbox.Environment, "TERM=xterm-256color", "LANG=C.UTF-8")
	if session.Harness != "claude" {
		sandbox.Environment = append(sandbox.Environment, agentcmd.NoUpdateEnvironment(session.Harness)...)
	}
	// Reconcile an uncertain earlier launch before issuing another mutation.
	listing, err := server.terminalCore.call(context.Background(), "terminal.list", map[string]any{"all": true})
	if err != nil {
		stopAgent()
		return nil, err
	}
	var terminals struct {
		Terminals []r.LocalTerminal `json:"terminals"`
	}
	if err := json.Unmarshal(listing, &terminals); err != nil {
		stopAgent()
		return nil, err
	}
	for _, existing := range terminals.Terminals {
		if existing.Labels["fennec.session"] == session.ID && existing.Labels["fennec.workspace"] == session.Workspace && existing.State != "finished" && existing.State != "exited" {
			stopAgent()
			return nil, errors.New("a terminal from a previous launch is still alive; reconcile its runtime before starting another")
		}
	}
	path := filepath.Join(server.Store.SessionPath(session.Workspace, session.ID), "terminal-launch.json")
	if err := os.WriteFile(path, payload(sandbox), 0600); err != nil {
		stopAgent()
		return nil, err
	}
	executable, err := os.Executable()
	if err != nil {
		os.Remove(path)
		stopAgent()
		return nil, err
	}
	if err := server.recordRuntime(service, session, provenance); err != nil {
		os.Remove(path)
		stopAgent()
		return nil, err
	}
	raw, err := server.terminalCore.call(context.Background(), "terminal.run", map[string]any{"argv": []string{executable, "_terminal", path}, "cwd": sandbox.Directory, "env": map[string]string{"TERM": "xterm-256color"}, "labels": map[string]string{"fennec.session": session.ID, "fennec.agent": session.Harness, "fennec.workspace": session.Workspace, "fenbase.owner": session.Owner}, "size": map[string]int{"cols": 120, "rows": 40}})
	if err != nil {
		stopAgent()
		return nil, err
	}
	var started r.LocalTerminal
	if json.Unmarshal(raw, &started) != nil || started.Address == "" {
		stopAgent()
		return nil, errors.New("native terminal launch was not confirmed")
	}
	host := &Host{server: server, session: session, protocol: harnessProtocol(session.Harness), done: make(chan struct{}), token: token, mcpURL: mcpURL, generation: randomToken(), key: provenance.Key, profile: config, lastActive: time.Now().UTC(), started: time.Now().UTC(), secrets: append([]string{token}, prepared.Secrets...)}
	terminal := &hostTerminal{host: host, core: &server.terminalCore, address: started.Address, home: home, agentHome: agentHome, directory: sandbox.Directory}
	host.terminal = terminal
	server.hosts[session.ID] = host
	server.tokens[token] = session.ID
	host.markReady(session.NativeID)
	go host.watchWorkspaceLimits()
	server.hostWG.Add(1)
	go func() {
		defer server.hostWG.Done()
		defer close(host.done)
		defer stopAgent()
		credentialCtx, cancelCredentials := context.WithCancel(context.Background())
		credentialsDone := make(chan struct{})
		go func() {
			defer close(credentialsDone)
			if prepared.Profile.Mode != "native" {
				return
			}
			agentservice.WatchRuntimeCredentials(credentialCtx, home, func(secrets []string) error {
				host.mu.Lock()
				host.secrets = append(host.secrets, secrets...)
				host.mu.Unlock()
				lock := server.workspaceLock("services/" + service.Scope.Key())
				lock.Lock()
				defer lock.Unlock()
				return service.Collect(credentialCtx, prepared, home)
			})
		}()
		defer func() { cancelCredentials(); <-credentialsDone }()
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			// A service manager can terminate the resident hc connection along
			// with the server. A failed kill on that connection is not a stopped
			// terminal. Retry this idempotent stop after reconnecting, so shutdown
			// cannot wait forever for a persistent child that never got the signal.
			if terminal.stopRequested.Load() {
				terminal.call("terminal.kill", nil)
			}
			raw, err := terminal.call("terminal.get", nil)
			if err != nil {
				continue
			} // Unavailable is not evidence the program ended.
			var state r.LocalTerminal
			if json.Unmarshal(raw, &state) != nil {
				continue
			}
			var status struct {
				State string `json:"state"`
			}
			json.Unmarshal(state.Status, &status)
			host.mu.Lock()
			terminal.status = status.State
			host.mu.Unlock()
			terminal.syncHistory()
			if err := host.authorized(); err != nil {
				terminal.stop()
				continue
			}
			if state.State == "finished" || state.State == "exited" {
				break
			}
		}
		server.releaseSessionMachines(session)
		lock := server.workspaceLock("services/" + service.Scope.Key())
		lock.Lock()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		if prepared.Profile.Revision > 0 {
			service.Collect(ctx, prepared, home)
		}
		cancel()
		lock.Unlock()
		server.Store.AppendEvent(session, "host.exit", map[string]string{"state": "stopped"})
		server.Store.Update(func(state *State) error {
			item := state.Sessions[session.ID]
			item.State = "stopped"
			state.Sessions[session.ID] = item
			return nil
		})
		server.mu.Lock()
		delete(server.hosts, session.ID)
		delete(server.tokens, token)
		delete(server.controllers, session.ID)
		server.mu.Unlock()
	}()
	return map[string]any{"state": "running", "address": started.Address, "ui": "terminal"}, nil
}

func (terminal *hostTerminal) syncHistory() {
	host := terminal.host
	bundle, _, err := r.CollectLocalSession(terminal.agentHome, host.session.Harness, terminal.directory, host.session.ID, []string{"--continue"})
	if err != nil || bundle == nil {
		return
	}
	var log []byte
	for _, file := range bundle.Files {
		if strings.HasSuffix(file.Path, ".jsonl") && !strings.Contains(file.Path, "subagents/") {
			log = file.Data
			if strings.Contains(file.Path, bundle.Conversation) {
				break
			}
		}
	}
	if len(log) == 0 {
		return
	}
	events := []RecordedEvent{}
	turn := "terminal-0"
	offset := int64(0)
	for len(log) > 0 {
		end := bytes.IndexByte(log, '\n')
		if end < 0 {
			break
		}
		for _, item := range transcript.Parse([]byte(host.redact(string(log[:end]))), offset) {
			item.Images = nil
			if len(item.Text) > 65536 {
				item.Text = item.Text[:65536]
			}
			kind := "item.updated"
			if item.Kind == "user" && !item.Steer {
				turn = fmt.Sprintf("terminal-%d", offset)
				kind = "turn.started"
			}
			if item.Kind == "end" {
				kind = "turn.completed"
			}
			value := item
			events = append(events, RecordedEvent{Kind: kind, Data: payload(agentservice.TurnItem{Turn: turn, ItemID: fmt.Sprintf("%d-%d", item.ID, len(events)), Item: &value})})
		}
		offset += int64(end) + 1
		log = log[end+1:]
	}
	state := host.server.Store.Snapshot()
	session := state.Sessions[host.session.ID]
	for session.RecordCursor < int64(len(events)) {
		start := session.RecordCursor
		batch := events[start:min(start+16, int64(len(events)))]
		_, _, err := host.server.localSessionOperation(state.Users[session.Owner], session, "session.record", "", bundle.Conversation, start, start+int64(len(batch)), batch)
		if err != nil {
			return
		}
		host.mu.Lock()
		for _, event := range batch {
			var item agentservice.TurnItem
			json.Unmarshal(event.Data, &item)
			if event.Kind == "turn.started" {
				host.trajectoryTurn = item.Turn
				host.turn = item.Turn
			}
			if event.Kind == "turn.completed" {
				host.trajectoryTurn = ""
				host.turn = ""
			}
		}
		host.mu.Unlock()
		session = host.server.Store.Snapshot().Sessions[host.session.ID]
		if session.RecordCursor <= start {
			return
		}
	}
}

// hc creates the first paint from its terminal state and owns all history.
// This PTY belongs only to the attach client; closing it never kills the agent.
func (terminal *hostTerminal) attach() (*serverTerminal, error) {
	command := terminal.core.command("attach", "--history", "10000", terminal.address)
	file, err := pty.StartWithSize(command, &pty.Winsize{Cols: 120, Rows: 40})
	if err != nil {
		return nil, err
	}
	attached := &serverTerminal{file: file, command: command, changed: make(chan struct{})}
	go func() {
		buffer := make([]byte, 16384)
		for {
			count, err := file.Read(buffer)
			if count > 0 {
				attached.mu.Lock()
				attached.output = append(attached.output, buffer[:count]...)
				if extra := len(attached.output) - terminalBacklog; extra > 0 {
					attached.output = append([]byte(nil), attached.output[extra:]...)
					attached.base += int64(extra)
				}
				close(attached.changed)
				attached.changed = make(chan struct{})
				attached.mu.Unlock()
			}
			if err != nil {
				break
			}
		}
		code := 0
		if command.Wait() != nil {
			code = 1
		}
		file.Close()
		attached.mu.Lock()
		attached.exited = true
		attached.code = code
		close(attached.changed)
		attached.changed = make(chan struct{})
		attached.mu.Unlock()
	}()
	return attached, nil
}
