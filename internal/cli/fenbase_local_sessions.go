package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fennec/internal/agentcmd"
	"fennec/internal/agentservice"
	"fennec/internal/board"
	"fennec/internal/control"
	"fennec/internal/fenbaselink"
	"fennec/internal/launcher"
	r "fennec/internal/runtime"
	"fennec/internal/setup"
	"fennec/internal/threadrunner"
	"fennec/internal/transcript"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Reuse the Mac's resident terminal core. Labels fence every lookup by the
// selected Fenbase context; a local choice never falls through to Runta.
func (h *fenbaseControl) localCore() *boardLocalCore {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.fenbaseLocalCore == nil {
		life := h.ctx
		if life == nil {
			life = context.Background()
		}
		h.fenbaseLocalCore = &boardLocalCore{lifetime: life}
	}
	return h.fenbaseLocalCore
}
func (h *fenbaseControl) localFenbaseTerminals(ctx context.Context, runtimeID string) ([]r.LocalTerminal, error) {
	core := h.localCore()
	if _, ok := core.available(); !ok {
		return nil, nil
	}
	raw, err := core.call(ctx, "terminal.list", map[string]any{"all": true})
	if err != nil {
		return nil, err
	}
	var list struct {
		Terminals []r.LocalTerminal `json:"terminals"`
	}
	if err = json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	result := []r.LocalTerminal{}
	for _, t := range list.Terminals {
		if t.Labels["fennec.fenbase"] == runtimeID {
			t.ID = t.Labels["fennec.session"]
			t.Agent = t.Labels["fennec.agent"]
			result = append(result, t)
		}
	}
	return result, nil
}

// fenbaseLocalHost names this computer in the server's record of a local
// session, so another client can tell where it runs.
func fenbaseLocalHost() string {
	name, err := os.Hostname()
	if err != nil || strings.TrimSpace(name) == "" {
		return "this computer"
	}
	return strings.TrimSuffix(strings.TrimSpace(name), ".local")
}

func fenbaseLocalDirectory(home, id string) string {
	return filepath.Join(home, ".fen", "fenbase-sessions", id)
}

// fenbaseProjectIntro binds a session to the workspace's board project the way
// a Fennec session is: the agent is told which project it works in.
func fenbaseProjectIntro(ctx context.Context, link *fenbaselink.Link, reference, message string) (string, error) {
	if reference == "" {
		return message, nil
	}
	var project board.Project
	if err := link.Call(ctx, "board.read", "", nil, &project); err != nil || project.ID == "" || reference != project.ID && !strings.EqualFold(reference, project.Name) {
		return "", &control.Fault{Code: "not_found", Message: "Project not found"}
	}
	intro := fmt.Sprintf("You are working in the %s project", project.Name)
	if project.Repository != "" {
		intro += fmt.Sprintf(" (github.com/%s; use a checkout of it, cloning it if missing)", project.Repository)
	}
	intro += "."
	if message == "" {
		return intro + " Wait for instructions.", nil
	}
	return intro + "\n\n" + message, nil
}

func (h *fenbaseControl) runLocalFenbase(ctx context.Context, runtimeID, id, agent, project, directory string, arguments []string) (r.LocalTerminal, error) {
	exe, err := os.Executable()
	if err != nil {
		return r.LocalTerminal{}, err
	}
	args := []string{exe, "local-agent", agent}
	args = append(args, agentcmd.NoUpdateArguments(agent)...)
	args = append(args, arguments...)
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/zsh"
	}
	argv := append([]string{shell, "-lc", `exec "$@"`, "fenbase-session"}, args...)
	labels := map[string]string{"fennec.session": id, "fennec.agent": agent, "fennec.fenbase": runtimeID, "fennec.source": "fenbase", "fennec.location": "local", "fennec.directory": directory}
	if project != "" {
		labels["fennec.fenbase.project"] = project
	}
	env := map[string]string{"TERM": "xterm-256color"}
	for _, entry := range agentcmd.NoUpdateEnvironment(agent) {
		key, value, _ := strings.Cut(entry, "=")
		env[key] = value
	}
	raw, err := h.localCore().call(ctx, "terminal.run", map[string]any{"argv": argv, "cwd": directory, "env": env, "labels": labels, "size": map[string]int{"cols": 120, "rows": 40}})
	if err != nil {
		return r.LocalTerminal{}, err
	}
	var terminal r.LocalTerminal
	if json.Unmarshal(raw, &terminal) != nil || terminal.Address == "" {
		return r.LocalTerminal{}, errors.New("local launch was not confirmed")
	}
	return terminal, nil
}

// startLocalFenbase runs the agent on this Mac and keeps its record on the
// Fenbase server: the session's identity, state and conversation are there
// for every client, while the process and its credentials stay here.
//
// directory and arguments come from a terminal command started with Fenbase
// selected (FEN-1380): the agent runs where it was typed, with its arguments.
func (h *fenbaseControl) startLocalFenbase(ctx context.Context, link *fenbaselink.Link, runtimeID, agent, model, project, message, directory string, arguments []string) (any, error) {
	if !launcher.Supported[agent] {
		return nil, &control.Fault{Code: "not_supported", Message: "This agent does not support local CLI sessions"}
	}
	var state setup.NativeModelState
	if err := link.Call(ctx, "model.get", "", map[string]string{"agent": agent}, &state); err != nil {
		return nil, err
	}
	effort := state.Effort
	if model == "" {
		model = state.Model
	} else if model != state.Model {
		// The saved effort belongs to the default model.
		effort = ""
	}
	launch, _, err := threadrunner.LaunchArguments(board.Project{}, board.Request{Agent: agent, Model: model, Effort: effort}, agent)
	if err != nil {
		return nil, &control.Fault{Code: "invalid_params", Message: err.Error()}
	}
	message, err = fenbaseProjectIntro(ctx, link, project, message)
	if err != nil {
		return nil, err
	}
	var created agentservice.Session
	if err := link.Call(ctx, "session.create", "", map[string]string{"harness": agent, "location": "local", "host": fenbaseLocalHost(), "model": model, "project": project}, &created); err != nil {
		return nil, fenbaseFault("launch_failed", err)
	}
	id := created.ID
	if info, statErr := os.Stat(directory); directory == "" || statErr != nil || !info.IsDir() {
		directory = fenbaseLocalDirectory(h.home, id)
		if err = os.MkdirAll(directory, 0700); err != nil {
			return nil, err
		}
	}
	launch = append(launch, arguments...)
	if message != "" {
		launch = append(launch, message)
	}
	terminal, err := h.runLocalFenbase(ctx, runtimeID, id, agent, created.Project, directory, launch)
	if err != nil {
		h.recordLocalState(link, id, "failed")
		return nil, err
	}
	h.recordLocalState(link, id, "running")
	h.recordSessionOwner(id, runtimeID)
	h.followLocalFenbase(link, runtimeID, id, agent, directory)
	h.notifyChanged()
	return map[string]string{"session_id": normalizeFenbaseSessionID(id), "runtime_id": runtimeID, "location": "local", "address": terminal.Address}, nil
}

func (h *fenbaseControl) recordLocalState(link *fenbaselink.Link, id, state string) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = link.Call(ctx, "session.record", id, map[string]string{"state": state}, nil)
}

// fenbaseLocalEvents turns the agent's own conversation log into the
// trajectory events a Fenbase session records. The result only grows as the
// log grows, so its length is the position of an upload.
func fenbaseLocalEvents(log []byte) []map[string]any {
	events := []map[string]any{}
	turn := "local-0"
	offset := int64(0)
	for len(log) > 0 {
		end := bytes.IndexByte(log, '\n')
		if end < 0 {
			// A line still being written is read on the next pass.
			break
		}
		line := log[:end]
		for _, item := range transcript.Parse(line, offset) {
			item.Images = nil
			if len(item.Text) > 65536 {
				item.Text = item.Text[:65536]
			}
			kind := "item.updated"
			switch item.Kind {
			case "user":
				if !item.Steer {
					turn, kind = "local-"+strconv.FormatInt(offset, 10), "turn.started"
				}
			case "end":
				kind = "turn.completed"
			}
			value := item
			events = append(events, map[string]any{"kind": kind, "data": agentservice.TurnItem{Turn: turn, ItemID: strconv.FormatInt(item.ID, 10) + "-" + strconv.Itoa(len(events)), Item: &value}})
		}
		offset += int64(end) + 1
		log = log[end+1:]
	}
	return events
}

// fenbaseLocalLog finds the conversation this session's agent keeps in its
// own directory, never the agent's latest conversation elsewhere.
func fenbaseLocalLog(ctx context.Context, agent, directory, id string) ([]byte, string) {
	arguments := []string{"--continue"}
	if agent == "codex" {
		arguments = []string{"resume", "--last"}
	}
	bundle, _, err := r.CollectLocalSession(setup.LocalAgentHome(ctx, agent), agent, directory, id, arguments)
	if err != nil || bundle == nil {
		return nil, ""
	}
	var chosen *r.SessionFile
	for index := range bundle.Files {
		file := &bundle.Files[index]
		if !strings.HasSuffix(file.Path, ".jsonl") || strings.Contains(file.Path, "subagents/") {
			continue
		}
		if chosen == nil || bundle.Conversation != "" && strings.Contains(filepath.Base(file.Path), bundle.Conversation) && !strings.Contains(filepath.Base(chosen.Path), bundle.Conversation) {
			chosen = file
		}
	}
	if chosen == nil {
		return nil, bundle.Conversation
	}
	return chosen.Data, bundle.Conversation
}

// syncLocalFenbase uploads the part of the conversation the server does not
// have yet. The server's cursor makes a repeated upload harmless.
func (h *fenbaseControl) syncLocalFenbase(ctx context.Context, link *fenbaselink.Link, id, agent, directory string) error {
	log, conversation := fenbaseLocalLog(ctx, agent, directory, id)
	events := fenbaseLocalEvents(log)
	var status struct {
		Cursor int64 `json:"cursor"`
	}
	if err := link.Call(ctx, "session.record", id, map[string]string{"native_id": conversation}, &status); err != nil {
		return err
	}
	for status.Cursor < int64(len(events)) {
		batch := events[status.Cursor:]
		size := 0
		for index, event := range batch {
			data, _ := json.Marshal(event)
			if size += len(data); index == 128 || size > 512<<10 {
				batch = batch[:max(index, 1)]
				break
			}
		}
		previous := status.Cursor
		if err := link.Call(ctx, "session.record", id, map[string]any{"cursor": previous, "next": previous + int64(len(batch)), "events": batch}, &status); err != nil {
			return err
		}
		if status.Cursor <= previous {
			return errors.New("session record did not advance")
		}
	}
	return nil
}

// followLocalFenbase keeps the server's record of one local session current
// until its terminal ends, then records that it stopped.
func (h *fenbaseControl) followLocalFenbase(link *fenbaselink.Link, runtimeID, id, agent, directory string) {
	h.mu.Lock()
	if h.localFollowers == nil {
		h.localFollowers = map[string]bool{}
	}
	key := runtimeID + "/" + id
	if h.localFollowers[key] {
		h.mu.Unlock()
		return
	}
	h.localFollowers[key] = true
	life := h.runCtx
	if life == nil {
		life = h.ctx
	}
	h.mu.Unlock()
	if life == nil {
		life = context.Background()
	}
	go func() {
		defer func() {
			h.mu.Lock()
			delete(h.localFollowers, key)
			h.mu.Unlock()
		}()
		ticker := time.NewTicker(4 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-life.Done():
				return
			case <-ticker.C:
			}
			if h.current() != link {
				return
			}
			ctx, cancel := context.WithTimeout(life, 30*time.Second)
			live := false
			terminals, err := h.localFenbaseTerminals(ctx, runtimeID)
			for _, terminal := range terminals {
				live = live || terminal.ID == id && terminal.State == "live"
			}
			syncErr := h.syncLocalFenbase(ctx, link, id, agent, directory)
			cancel()
			if err == nil && !live {
				if syncErr == nil {
					h.recordLocalState(link, id, "stopped")
					h.notifyChanged()
				}
				return
			}
		}
	}()
}

// resumeLocalFenbase continues a local session's own conversation in a new
// terminal on the computer that holds it.
func (h *fenbaseControl) resumeLocalFenbase(ctx context.Context, link *fenbaselink.Link, runtimeID string, session agentservice.Session) (any, error) {
	if session.Host != fenbaseLocalHost() {
		return nil, &control.Fault{Code: "not_supported", Message: "This session runs on " + session.Host + "; continue it there"}
	}
	terminals, err := h.localFenbaseTerminals(ctx, runtimeID)
	if err != nil {
		return nil, err
	}
	for _, terminal := range terminals {
		if terminal.ID == session.ID && terminal.State == "live" {
			return map[string]string{"session_id": session.ID, "runtime_id": runtimeID, "location": "local", "address": terminal.Address}, nil
		}
	}
	directory := fenbaseLocalDirectory(h.home, session.ID)
	if info, err := os.Stat(directory); err != nil || !info.IsDir() {
		return nil, &control.Fault{Code: "not_supported", Message: "This session's folder is no longer on this Mac"}
	}
	_, arguments, err := r.ResumeArguments(setup.LocalAgentHome(ctx, session.Harness), session.Harness, directory, session.ID, "")
	if errors.Is(err, r.ErrResumeUnavailable) {
		return nil, &control.Fault{Code: "not_supported", Message: "This session has no conversation to continue; start a new one"}
	}
	if err != nil {
		return nil, err
	}
	terminal, err := h.runLocalFenbase(ctx, runtimeID, session.ID, session.Harness, session.Project, directory, arguments)
	if err != nil {
		return nil, err
	}
	h.recordLocalState(link, session.ID, "running")
	h.recordSessionOwner(session.ID, runtimeID)
	h.followLocalFenbase(link, runtimeID, session.ID, session.Harness, directory)
	h.notifyChanged()
	return map[string]string{"session_id": session.ID, "runtime_id": runtimeID, "location": "local", "address": terminal.Address}, nil
}

// localFenbaseRecord returns the server's record of a session when it is a
// local one.
func localFenbaseRecord(ctx context.Context, link *fenbaselink.Link, id string) (agentservice.Session, bool) {
	var listing fenbaseSessionListPayload
	if link.Call(ctx, "sessions.list", "", nil, &listing) != nil {
		return agentservice.Session{}, false
	}
	for _, session := range listing.Sessions {
		if normalizeFenbaseSessionID(session.ID) == normalizeFenbaseSessionID(id) && session.Location == "local" {
			return session, true
		}
	}
	return agentservice.Session{}, false
}

func (h *fenbaseControl) localFenbaseOperation(ctx context.Context, link *fenbaselink.Link, runtimeID, operation string, raw json.RawMessage) (any, bool, error) {
	var params struct {
		SessionID string `json:"session_id"`
		Text      string `json:"text"`
	}
	if json.Unmarshal(raw, &params) != nil || params.SessionID == "" {
		return nil, false, nil
	}
	switch operation {
	case "stop", "read", "send", "resume":
	default:
		return nil, false, nil
	}
	terminals, err := h.localFenbaseTerminals(ctx, runtimeID)
	if err != nil {
		return nil, true, err
	}
	var terminal *r.LocalTerminal
	for index := range terminals {
		if terminals[index].ID == params.SessionID && (terminal == nil || terminals[index].State == "live") {
			terminal = &terminals[index]
		}
	}
	if operation == "resume" || terminal == nil || terminal.State != "live" && operation != "read" {
		// Without a live terminal here the server's record decides.
		session, local := localFenbaseRecord(ctx, link, params.SessionID)
		if !local {
			return nil, false, nil
		}
		switch operation {
		case "resume":
			result, err := h.resumeLocalFenbase(ctx, link, runtimeID, session)
			return result, true, err
		case "stop":
			if session.Host == fenbaseLocalHost() {
				h.recordLocalState(link, session.ID, "stopped")
				h.notifyChanged()
				return map[string]any{"state": "finished", "session_id": params.SessionID, "runtime_id": runtimeID}, true, nil
			}
			return nil, true, &control.Fault{Code: "not_supported", Message: "This session runs on " + session.Host + "; stop it there"}
		case "send":
			return nil, true, &control.Fault{Code: "not_running", Message: "This session is not running; continue it first"}
		}
		// A session that left no terminal here is read from its record.
		return nil, false, nil
	}
	input := map[string]any{"terminal": terminal.Address}
	var method string
	switch operation {
	case "stop":
		method = "terminal.kill"
	case "read":
		method = "terminal.read"
		input["lines"] = 200
	case "send":
		if params.Text == "" || len(params.Text) > 1<<20 {
			return nil, true, &control.Fault{Code: "invalid_params", Message: "Invalid session input"}
		}
		method = "terminal.send"
		input["text"] = params.Text
		input["force"] = false
	}
	result, err := h.localCore().call(ctx, method, input)
	if operation == "send" && err == nil {
		var receipt struct {
			Started *bool `json:"started"`
		}
		if json.Unmarshal(result, &receipt) != nil || receipt.Started != nil && !*receipt.Started {
			return nil, true, &control.Fault{Code: "send_unconfirmed", Message: "Input was not confirmed as started; inspect the session before sending again"}
		}
	}
	if operation == "read" && err == nil {
		var screen any
		if err = json.Unmarshal(result, &screen); err != nil {
			return nil, true, err
		}
		return map[string]any{"terminal": terminal, "screen": screen}, true, nil
	}
	if operation == "stop" && err == nil {
		directory := terminal.Labels["fennec.directory"]
		if directory == "" {
			directory = fenbaseLocalDirectory(h.home, terminal.ID)
		}
		_ = h.syncLocalFenbase(ctx, link, terminal.ID, terminal.Agent, directory)
		h.recordLocalState(link, terminal.ID, "stopped")
	}
	h.notifyChanged()
	return result, true, err
}
