package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fennec/internal/agentservice"
	"fennec/internal/control"
	"fennec/internal/fenbaselink"
	"fennec/internal/launcher"
	cloudruntime "fennec/internal/runtime"
	"fennec/internal/sessionid"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	fenbaseWaitPollInterval = 2 * time.Second
	fenbaseRuntimePrefix    = "fenbase:"
)

func classifyExplicitSessionBackend(backend, expectedRuntimeID string) (bool, error) {
	if backend != "" && backend != "runta" && backend != "fenbase" {
		return false, &control.Fault{Code: "invalid_params", Message: "Invalid session backend"}
	}
	isFenbaseRuntime := strings.HasPrefix(expectedRuntimeID, fenbaseRuntimePrefix)
	if (backend == "fenbase" && expectedRuntimeID != "" && !isFenbaseRuntime) ||
		(backend == "runta" && isFenbaseRuntime) {
		return false, &control.Fault{Code: "runtime_mismatch", Message: "Session runtime mismatch"}
	}
	return backend == "fenbase" || isFenbaseRuntime, nil
}

func fenbaseRuntimeID(status fenbaselink.Status) string {
	if status.Context != "" {
		return fenbaseRuntimePrefix + status.Context
	}
	return fenbaseRuntimePrefix + status.Workspace
}

func (h *fenbaseControl) activeSessionLink() (*fenbaselink.Link, string, context.Context, bool) {
	if !h.isEnabled() {
		return nil, "", nil, false
	}
	h.reloadIfChanged()
	h.mu.Lock()
	link := h.link
	runCtx := h.runCtx
	if runCtx == nil {
		runCtx = h.ctx
	}
	h.mu.Unlock()
	if link == nil {
		return nil, "", nil, false
	}
	if runCtx == nil {
		runCtx = context.Background()
	}
	return link, fenbaseRuntimeID(link.Status()), runCtx, true
}

func (h *fenbaseControl) operationContext(ctx, runCtx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	opCtx, cancel := context.WithTimeout(ctx, timeout)
	if runCtx == nil {
		return opCtx, cancel
	}
	stop := context.AfterFunc(runCtx, cancel)
	return opCtx, func() {
		stop()
		cancel()
	}
}

func (h *fenbaseControl) isFenbaseSessionTarget(operation string, raw json.RawMessage) (bool, string, error) {
	var hint struct {
		Backend           string `json:"backend"`
		ExpectedRuntimeID string `json:"expected_runtime_id"`
		SessionID         string `json:"session_id"`
	}
	if len(raw) > 0 && string(raw) != "null" {
		if json.Unmarshal(raw, &hint) != nil {
			return false, "", &control.Fault{Code: "invalid_params", Message: "Invalid session parameters"}
		}
	}
	explicit, err := classifyExplicitSessionBackend(hint.Backend, hint.ExpectedRuntimeID)
	if err != nil {
		return true, "", err
	}
	if explicit {
		return true, hint.ExpectedRuntimeID, nil
	}
	switch operation {
	case "read", "peek", "send", "stop", "attach", "resume":
		if hint.Backend == "" && hint.ExpectedRuntimeID == "" && hint.SessionID != "" {
			if owner, ok := h.sessionOwner(hint.SessionID); ok {
				return true, owner, nil
			}
		}
	}
	return false, "", nil
}

func isFenbaseNotSupportedError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "not_supported") || strings.Contains(msg, "not supported") || strings.Contains(msg, "unknown harness")
}

type fenbaseSessionListPayload struct {
	Terminals []cloudruntime.LocalTerminal `json:"terminals"`
	Sessions  []agentservice.Session       `json:"sessions"`
}

func (h *fenbaseControl) activeLink() (*fenbaselink.Link, bool) {
	if !h.isEnabled() {
		return nil, false
	}
	h.reloadIfChanged()
	link := h.current()
	return link, link != nil
}

func (h *fenbaseControl) active() bool {
	_, ok := h.activeLink()
	return ok
}

func fenbaseFault(code string, err error) error {
	var fault *control.Fault
	if errors.As(err, &fault) {
		return fault
	}
	return &control.Fault{Code: code, Message: err.Error(), Retryable: !fenbaselink.Fatal(err)}
}

func normalizeFenbaseSessionID(raw string) string {
	if parsed, err := uuid.Parse(strings.TrimSpace(raw)); err == nil {
		return strings.ReplaceAll(parsed.String(), "-", "")
	}
	return strings.TrimSpace(raw)
}

func canonicalFenbaseSessionID(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if parsed, err := uuid.Parse(trimmed); err == nil {
		return parsed.String(), nil
	}
	if sessionid.Valid(trimmed) {
		return trimmed, nil
	}
	return "", &control.Fault{Code: "invalid_params", Message: "Invalid Fenbase session ID"}
}

// buildFenbaseListing adapts Fenbase's sessions.list payload into the
// cloud_listing shape Desktop's session page expects: sorted deterministically,
// with agent/status/timestamp metadata and without fennec.workspace/project
// labels (Desktop reserves those for board threads and hides them from the
// sidebar Sessions group).
func buildFenbaseListing(status fenbaselink.Status, payload fenbaseSessionListPayload) (map[string]any, string) {
	sessionsByID := make(map[string]agentservice.Session, len(payload.Sessions))
	for _, session := range payload.Sessions {
		sessionsByID[normalizeFenbaseSessionID(session.ID)] = session
	}
	terminals := make([]map[string]any, 0, max(len(payload.Terminals), len(payload.Sessions)))
	seen := make(map[string]bool, len(payload.Terminals))
	for _, terminal := range payload.Terminals {
		id := normalizeFenbaseSessionID(terminal.ID)
		if id == "" {
			id = normalizeFenbaseSessionID(terminal.Labels["fennec.session"])
		}
		if id == "" {
			continue
		}
		seen[id] = true
		session, hasSession := sessionsByID[id]
		state := terminal.State
		if state == "" {
			state = "live"
		}
		// A local session is live exactly while its terminal on this Mac is.
		if hasSession && terminal.Labels["fennec.fenbase"] == "" && (session.State == "stopped" || session.State == "failed" || session.State == "archived") {
			state = "exited"
		}
		harness := terminal.Agent
		if harness == "" {
			harness = terminal.Labels["fennec.agent"]
		}
		if harness == "" && hasSession {
			harness = session.Harness
		}
		statusState := "idle"
		if len(terminal.Status) > 0 {
			var parsed struct {
				State string `json:"state"`
			}
			if json.Unmarshal(terminal.Status, &parsed) == nil && parsed.State != "" {
				statusState = parsed.State
			}
		} else if hasSession && session.State == "failed" {
			statusState = "error"
		}
		address := terminal.Address
		if address == "" {
			address = "tfenbase" + id
		}
		row := buildFenbaseTerminalRow(id, address, harness, state, statusState, session, hasSession)
		if terminal.Title != "" {
			row["title"] = terminal.Title
		}
		if terminal.Parent != nil {
			row["parent"] = *terminal.Parent
		}
		if terminal.Labels["fennec.background"] != "" {
			row["labels"].(map[string]string)["fennec.background"] = terminal.Labels["fennec.background"]
		}
		if terminal.Labels["fennec.location"] == "local" {
			row["location"] = "local"
		}
		terminals = append(terminals, row)
	}
	for _, session := range payload.Sessions {
		id := normalizeFenbaseSessionID(session.ID)
		if id == "" || seen[id] {
			continue
		}
		state := "live"
		if session.State == "stopped" || session.State == "failed" || session.State == "archived" {
			state = "exited"
		}
		statusState := "idle"
		if session.State == "failed" {
			statusState = "error"
		}
		row := buildFenbaseTerminalRow(id, "tfenbase"+id, session.Harness, state, statusState, session, true)
		terminals = append(terminals, row)
	}
	sort.Slice(terminals, func(i, j int) bool {
		return terminals[i]["address"].(string) < terminals[j]["address"].(string)
	})
	runtimeID := fenbaseRuntimeID(status)
	listing := map[string]any{
		"loaded":     true,
		"runtime_id": runtimeID,
		"source":     "fenbase",
		"terminals":  terminals,
	}
	raw, _ := json.Marshal(listing)
	digest := sha256.Sum256(raw)
	return listing, hex.EncodeToString(digest[:8])
}

func buildFenbaseTerminalRow(id, address, harness, state, statusState string, session agentservice.Session, hasSession bool) map[string]any {
	shortID := id
	if len(shortID) > 8 {
		shortID = shortID[:8]
	}
	title := shortID
	if harness != "" {
		title = fmt.Sprintf("%s · %s", harness, shortID)
	}
	row := map[string]any{
		"id":      id,
		"address": address,
		"name":    harness,
		"agent":   harness,
		"title":   title,
		"state":   state,
		"status": map[string]string{
			"app":   harness,
			"state": statusState,
		},
		"labels": map[string]string{
			"fennec.session": id,
			"fennec.agent":   harness,
			"fennec.source":  "fenbase",
		},
	}
	if hasSession {
		if session.ParentID != "" {
			row["parent"] = "tfenbase" + normalizeFenbaseSessionID(session.ParentID)
		}
		// What this session was started with, for every client that lists it.
		if session.Location == "local" {
			row["location"], row["host"] = "local", session.Host
		}
		if session.Model != "" {
			row["model"] = session.Model
		}
		if session.Project != "" {
			row["project"] = session.Project
		}
		if !session.Created.IsZero() {
			row["created_ms"] = session.Created.UnixMilli()
		}
		if !session.LastActivity.IsZero() {
			row["status_ms"] = session.LastActivity.UnixMilli()
		} else if !session.Created.IsZero() {
			row["status_ms"] = session.Created.UnixMilli()
		}
	}
	return row
}

func (h *fenbaseControl) fetchSessions(ctx context.Context, runCtx context.Context, link *fenbaselink.Link) (map[string]any, string, error) {
	callCtx, cancel := h.operationContext(ctx, runCtx, 10*time.Second)
	defer cancel()
	status := link.Status()
	payload, launched := h.launchedListing(fenbaseRuntimeID(status))
	if !launched {
		if err := link.Call(callCtx, "sessions.list", "", nil, &payload); err != nil {
			if !h.isEnabled() {
				return nil, "", fenbaseDisabledFault()
			}
			return nil, "", fenbaseFault("fenbase_call_failed", err)
		}
		h.rememberListing(fenbaseRuntimeID(status), payload)
	}
	go h.prepareLaunches(runCtx, link, fenbaseRuntimeID(status))
	local, err := h.localFenbaseTerminals(callCtx, fenbaseRuntimeID(status))
	if err != nil {
		return nil, "", err
	}
	h.mergeLocalFenbase(link, fenbaseRuntimeID(status), &payload, local)
	listing, stamp := buildFenbaseListing(status, payload)
	h.cacheSessionListing(fenbaseRuntimeID(status), stamp, listing)
	return listing, stamp, nil
}

// mergeLocalFenbase joins the server's records of local sessions with the
// terminals this Mac runs for them: one row per session, live only while its
// terminal is. A record left running by a terminal that is gone is closed.
func (h *fenbaseControl) mergeLocalFenbase(link *fenbaselink.Link, runtimeID string, payload *fenbaseSessionListPayload, local []cloudruntime.LocalTerminal) {
	host := fenbaseLocalHost()
	live, known := map[string]bool{}, map[string]cloudruntime.LocalTerminal{}
	for _, terminal := range local {
		if previous, exists := known[terminal.ID]; !exists || previous.State != "live" {
			known[terminal.ID] = terminal
		}
		live[terminal.ID] = live[terminal.ID] || terminal.State == "live"
	}
	records := map[string]agentservice.Session{}
	for _, session := range payload.Sessions {
		if session.Location == "local" {
			records[normalizeFenbaseSessionID(session.ID)] = session
		}
	}
	terminals := payload.Terminals[:0]
	for _, terminal := range payload.Terminals {
		id := normalizeFenbaseSessionID(terminal.ID)
		record, isLocal := records[id]
		if !isLocal {
			terminals = append(terminals, terminal)
			continue
		}
		if _, here := known[id]; here {
			continue
		}
		if record.Host == host && record.State == "running" {
			terminal.State = "exited"
			go h.recordLocalState(link, record.ID, "stopped")
		}
		if terminal.Labels == nil {
			terminal.Labels = map[string]string{}
		}
		terminal.Labels["fennec.location"] = "local"
		terminals = append(terminals, terminal)
	}
	for id, terminal := range known {
		terminals = append(terminals, terminal)
		if record, recorded := records[id]; recorded && live[id] && record.Host == host {
			directory := terminal.Labels["fennec.directory"]
			if directory == "" {
				directory = fenbaseLocalDirectory(h.home, id)
			}
			h.followLocalFenbase(link, runtimeID, record.ID, record.Harness, directory)
		}
	}
	payload.Terminals = terminals
}

// waitSessions serves sessions.wait only when the caller explicitly selects
// Fenbase (backend:"fenbase" or expected_runtime_id:"fenbase:<context>").
// Disabling the Fenbase switch cancels any in-flight wait immediately.
func (h *fenbaseControl) waitSessions(ctx context.Context, raw json.RawMessage) (any, bool, error) {
	var params struct {
		Backend           string `json:"backend"`
		ExpectedRuntimeID string `json:"expected_runtime_id"`
		Since             string `json:"since"`
		WaitMS            int    `json:"wait_ms"`
		Service           bool   `json:"service"`
	}
	if len(raw) > 0 && json.Unmarshal(raw, &params) != nil || params.WaitMS < 0 {
		return nil, true, &control.Fault{Code: "invalid_params", Message: "Invalid session wait"}
	}
	targetsFenbase, routeErr := classifyExplicitSessionBackend(params.Backend, params.ExpectedRuntimeID)
	if routeErr != nil {
		return nil, true, routeErr
	}
	if !targetsFenbase {
		return nil, false, nil
	}
	if !h.isEnabled() {
		return nil, true, fenbaseDisabledFault()
	}
	wait := min(time.Duration(params.WaitMS)*time.Millisecond, maxSessionsWait)
	if params.Since == "" {
		wait = 0
	}
	deadline := time.Now().Add(wait)
	for {
		if !h.isEnabled() {
			return nil, true, fenbaseDisabledFault()
		}
		// FEN-1380: a window that follows the selected service (service:
		// true) is told when that stops being Fenbase, so it switches too.
		if params.Service && h.serviceContext() == "" {
			return nil, true, &control.Fault{Code: "service_changed", Message: "Fenbase is not the selected service"}
		}
		link, runtimeID, runCtx, ok := h.activeSessionLink()
		if !ok {
			if !h.isEnabled() {
				return nil, true, fenbaseDisabledFault()
			}
			return nil, true, &control.Fault{Code: "fenbase_not_connected", Message: "Connect to Fenbase first"}
		}
		if params.ExpectedRuntimeID != "" && params.ExpectedRuntimeID != runtimeID {
			return nil, true, &control.Fault{Code: "runtime_mismatch", Message: "Session runtime mismatch"}
		}
		changed := h.changes()
		listing, stamp, err := h.fetchSessions(ctx, runCtx, link)
		if !h.isEnabled() {
			return nil, true, fenbaseDisabledFault()
		}
		if err == nil {
			if params.Since == "" || stamp != params.Since || !time.Now().Before(deadline) {
				listing["stamp"] = stamp
				return listing, true, nil
			}
		} else if params.Since == "" || !time.Now().Before(deadline) {
			return nil, true, err
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			if err != nil {
				return nil, true, err
			}
			listing["stamp"] = stamp
			return listing, true, nil
		}
		step := min(remaining, fenbaseWaitPollInterval)
		timer := time.NewTimer(step)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, true, ctx.Err()
		case <-runCtx.Done():
			timer.Stop()
			if !h.isEnabled() {
				return nil, true, fenbaseDisabledFault()
			}
			return nil, true, runCtx.Err()
		case <-changed:
			timer.Stop()
		case <-timer.C:
		}
	}
}

// handleSession routes controlplane sessions.* calls to Fenbase ONLY when
// explicitly selected (backend:"fenbase" or expected_runtime_id:"fenbase:...")
// or when the session ID is bound to a Fenbase context. Normal sessions always
// return handled=false so the existing Runta cloud path runs unchanged.
func (h *fenbaseControl) handleSession(ctx context.Context, operation string, raw json.RawMessage) (any, bool, error) {
	targetsFenbase, expectedRuntime, routeErr := h.isFenbaseSessionTarget(operation, raw)
	if routeErr != nil {
		return nil, true, routeErr
	}
	if !targetsFenbase {
		return nil, false, nil
	}
	if !h.isEnabled() {
		return nil, true, fenbaseDisabledFault()
	}
	link, runtimeID, runCtx, ok := h.activeSessionLink()
	if !ok {
		if !h.isEnabled() {
			return nil, true, fenbaseDisabledFault()
		}
		return nil, true, &control.Fault{Code: "fenbase_not_connected", Message: "Connect to Fenbase first"}
	}
	if expectedRuntime != "" && expectedRuntime != runtimeID {
		return nil, true, &control.Fault{Code: "runtime_mismatch", Message: "Session runtime mismatch"}
	}
	if value, handled, err := h.localFenbaseOperation(ctx, link, runtimeID, operation, raw); handled {
		return value, true, err
	}
	switch operation {
	case "list", "refresh":
		listing, _, err := h.fetchSessions(ctx, runCtx, link)
		return listing, true, err
	case "stop":
		var params agentservice.SessionParams
		if len(raw) > 0 && json.Unmarshal(raw, &params) != nil {
			return nil, true, &control.Fault{Code: "invalid_params", Message: "Invalid session parameters"}
		}
		if owner, known := h.sessionOwner(params.SessionID); known && owner != runtimeID {
			return nil, true, &control.Fault{Code: "runtime_mismatch", Message: "Session runtime mismatch"}
		}
		id, err := canonicalFenbaseSessionID(params.SessionID)
		if err != nil {
			return nil, true, err
		}
		callCtx, cancel := h.operationContext(ctx, runCtx, 25*time.Second)
		defer cancel()
		var result json.RawMessage
		if err := link.Call(callCtx, "session.stop", id, nil, &result); err != nil {
			if !h.isEnabled() {
				return nil, true, fenbaseDisabledFault()
			}
			return nil, true, fenbaseFault("stop_unconfirmed", err)
		}
		h.notifyChanged()
		return map[string]any{"state": "finished", "session_id": params.SessionID, "runtime_id": runtimeID}, true, nil
	case "send":
		var params agentservice.SessionParams
		if len(raw) > 0 && json.Unmarshal(raw, &params) != nil {
			return nil, true, &control.Fault{Code: "invalid_params", Message: "Invalid session parameters"}
		}
		if owner, known := h.sessionOwner(params.SessionID); known && owner != runtimeID {
			return nil, true, &control.Fault{Code: "runtime_mismatch", Message: "Session runtime mismatch"}
		}
		id, err := canonicalFenbaseSessionID(params.SessionID)
		if err != nil {
			return nil, true, err
		}
		if params.Text == "" || len(params.Text) > 1<<20 {
			return nil, true, &control.Fault{Code: "invalid_params", Message: "Session input must contain 1-1048576 bytes"}
		}
		callCtx, cancel := h.operationContext(ctx, runCtx, 25*time.Second)
		defer cancel()
		var result json.RawMessage
		input := map[string]string{"text": params.Text, "operation_id": uuid.NewString()}
		if err := link.Call(callCtx, "session.send", id, input, &result); err != nil {
			if !h.isEnabled() {
				return nil, true, fenbaseDisabledFault()
			}
			// Never mark send retryable on failure so callers do not replay input.
			var fault *control.Fault
			if errors.As(err, &fault) {
				copyFault := *fault
				copyFault.Retryable = false
				return nil, true, &copyFault
			}
			return nil, true, &control.Fault{Code: "fenbase_call_failed", Message: err.Error(), Retryable: false}
		}
		return result, true, nil
	case "read":
		var params agentservice.SessionParams
		if len(raw) > 0 && json.Unmarshal(raw, &params) != nil {
			return nil, true, &control.Fault{Code: "invalid_params", Message: "Invalid session parameters"}
		}
		if owner, known := h.sessionOwner(params.SessionID); known && owner != runtimeID {
			return nil, true, &control.Fault{Code: "runtime_mismatch", Message: "Session runtime mismatch"}
		}
		id, err := canonicalFenbaseSessionID(params.SessionID)
		if err != nil {
			return nil, true, err
		}
		callCtx, cancel := h.operationContext(ctx, runCtx, 25*time.Second)
		defer cancel()
		result, err := readFenbaseSession(callCtx, link, id)
		if err != nil {
			if !h.isEnabled() {
				return nil, true, fenbaseDisabledFault()
			}
			return nil, true, fenbaseFault("fenbase_call_failed", err)
		}
		return result, true, nil
	case "resume":
		var params agentservice.SessionParams
		if len(raw) > 0 && json.Unmarshal(raw, &params) != nil {
			return nil, true, &control.Fault{Code: "invalid_params", Message: "Invalid session parameters"}
		}
		if owner, known := h.sessionOwner(params.SessionID); known && owner != runtimeID {
			return nil, true, &control.Fault{Code: "runtime_mismatch", Message: "Session runtime mismatch"}
		}
		id, err := canonicalFenbaseSessionID(params.SessionID)
		if err != nil {
			return nil, true, err
		}
		callCtx, cancel := h.operationContext(ctx, runCtx, 25*time.Second)
		defer cancel()
		var result json.RawMessage
		if err := link.Call(callCtx, "session.start", id, nil, &result); err != nil {
			if !h.isEnabled() {
				return nil, true, fenbaseDisabledFault()
			}
			return nil, true, fenbaseFault("attach_failed", err)
		}
		if err := link.WaitReady(callCtx, id); err != nil {
			if !h.isEnabled() {
				return nil, true, fenbaseDisabledFault()
			}
			return nil, true, fenbaseFault("attach_failed", err)
		}
		h.notifyChanged()
		return result, true, nil
	default:
		return nil, true, &control.Fault{Code: "not_supported", Message: "Session operation " + operation + " is not supported on Fenbase yet"}
	}
}

// startSession creates and starts a Fenbase session only when the caller
// explicitly selects Fenbase (backend:"fenbase" or expected_runtime_id:"fenbase:...").
// Shell is not rejected client-side; parsed Model and Project are forwarded to
// session.create, and unsupported capabilities surface as explicit not_supported.
//
// FEN-1388: request_id names the launch. Repeating it returns the launch
// already made instead of a second session, and a launch that fails after
// its session was created removes that session.
func (h *fenbaseControl) startSession(ctx context.Context, raw json.RawMessage) (any, bool, error) {
	var request struct {
		Backend           string `json:"backend"`
		ExpectedRuntimeID string `json:"expected_runtime_id"`
		RequestID         string `json:"request_id"`
	}
	if json.Unmarshal(raw, &request) != nil || !validFenbaseLaunchRequest(request.RequestID) {
		return nil, true, &control.Fault{Code: "invalid_params", Message: "Invalid session"}
	}
	targetsFenbase, routeErr := classifyExplicitSessionBackend(request.Backend, request.ExpectedRuntimeID)
	if routeErr != nil {
		return nil, true, routeErr
	}
	if !targetsFenbase {
		return nil, false, nil
	}
	if request.RequestID == "" {
		return h.startSessionOnce(ctx, raw, uuid.NewString())
	}
	value, err := h.launchOnce(ctx, request.RequestID, func() (any, error) {
		value, _, err := h.startSessionOnce(ctx, raw, request.RequestID)
		return value, err
	})
	return value, true, err
}

func (h *fenbaseControl) startSessionOnce(ctx context.Context, raw json.RawMessage, request string) (any, bool, error) {
	var params struct {
		Backend           string `json:"backend"`
		ExpectedRuntimeID string `json:"expected_runtime_id"`
		Agent             string `json:"agent"`
		Model             string `json:"model"`
		Project           string `json:"project"`
		Message           string `json:"message"`
		// FEN-1380: a terminal command (codex, claude, ...) started with
		// Fenbase selected carries where it was typed and its arguments.
		Directory string   `json:"directory"`
		Arguments []string `json:"arguments"`
	}
	if json.Unmarshal(raw, &params) != nil {
		return nil, true, &control.Fault{Code: "invalid_params", Message: "Invalid session"}
	}
	targetsFenbase, routeErr := classifyExplicitSessionBackend(params.Backend, params.ExpectedRuntimeID)
	if routeErr != nil {
		return nil, true, routeErr
	}
	if !targetsFenbase {
		return nil, false, nil
	}
	if params.Directory != "" && !filepath.IsAbs(params.Directory) || len(params.Arguments) > 256 {
		return nil, true, &control.Fault{Code: "invalid_params", Message: "Invalid session"}
	}
	if !h.isEnabled() {
		return nil, true, fenbaseDisabledFault()
	}
	link, runtimeID, runCtx, ok := h.activeSessionLink()
	if !ok {
		if !h.isEnabled() {
			return nil, true, fenbaseDisabledFault()
		}
		return nil, true, &control.Fault{Code: "fenbase_not_connected", Message: "Connect to Fenbase first"}
	}
	if params.ExpectedRuntimeID != "" && params.ExpectedRuntimeID != runtimeID {
		return nil, true, &control.Fault{Code: "runtime_mismatch", Message: "Session runtime mismatch"}
	}
	agent := strings.TrimSpace(params.Agent)
	model := strings.TrimSpace(params.Model)
	project := strings.TrimSpace(params.Project)
	message := strings.TrimSpace(params.Message)
	if agent == "" || len(params.Message) > 16000 || len(params.Model) > 80 || strings.ContainsAny(params.Model, "\x00\r\n") {
		return nil, true, &control.Fault{Code: "invalid_params", Message: "Invalid session"}
	}
	if agent == launcher.ShellAgent && (model != "" || message != "" || project != "") {
		return nil, true, &control.Fault{Code: "invalid_params", Message: "Invalid session"}
	}
	// Where the agent runs is the server's to say. When it last said the
	// server, the launch starts at once and the answer is checked beside it
	// instead of ahead of it (FEN-1395); a changed answer undoes the launch.
	startLocal := func() (any, bool, error) {
		result, err := h.startLocalFenbase(ctx, link, runtimeID, agent, model, project, message, params.Directory, params.Arguments)
		return result, true, err
	}
	var located chan string
	if location, known := h.agentLocation(runtimeID, agent); known && location != "local" {
		located = make(chan string, 1)
		go func() {
			readCtx, cancel := h.operationContext(context.Background(), runCtx, 20*time.Second)
			defer cancel()
			// Without an answer the last known location stands.
			location, _ := h.readAgentLocation(readCtx, link, runtimeID, agent)
			located <- location
		}()
	} else {
		location, err := h.readAgentLocation(ctx, link, runtimeID, agent)
		if err != nil {
			return nil, true, err
		}
		if location == "local" {
			return startLocal()
		}
	}
	// A session on the server has no command line: a lone prompt becomes
	// its first message, options stay with the server's agent defaults.
	if message == "" && len(params.Arguments) == 1 && !strings.HasPrefix(params.Arguments[0], "-") && len(params.Arguments[0]) <= 16000 {
		message = strings.TrimSpace(params.Arguments[0])
	}
	message, err := fenbaseProjectIntro(ctx, link, project, message)
	if err != nil {
		return nil, true, err
	}
	// FEN-1395: a plain New session costs one round trip, as a typed agent
	// command does. The daemon offers the launch as a terminal stream and
	// answers at once; the window's attach command connects to that stream,
	// and its one frame creates, starts and shows the session. A session with
	// a first message is created here, so it runs whether or not it is viewed.
	if message == "" && located != nil {
		if id, offered := h.offerLaunch(runCtx, link, runtimeID, agent); offered {
			return map[string]string{"session_id": id, "runtime_id": runtimeID, "location": "cloud"}, true, nil
		}
	}
	// The agent runs its own terminal UI on the server; the attach command
	// views it through Fennec's terminal stream (FEN-1395).
	createParams := map[string]any{"harness": agent, "native_ui": true, "terminal_ui": true, "request_id": request}
	callCtx, cancel := h.operationContext(ctx, runCtx, 30*time.Second)
	defer cancel()
	created, launched, err := h.launchFenbase(callCtx, link, createParams)
	if err != nil && located != nil {
		// The server refuses to host an agent that now runs on this Mac.
		select {
		case location := <-located:
			if location == "local" {
				h.discardFailedLaunch(link, runCtx, "", createParams)
				return startLocal()
			}
			located = nil
		case <-callCtx.Done():
		}
	}
	if err != nil {
		// The session may exist, started or not. Find it by its request and
		// remove it, so a failed launch never leaves a session behind.
		h.discardFailedLaunch(link, runCtx, "", createParams)
		if !h.isEnabled() {
			return nil, true, fenbaseDisabledFault()
		}
		if isFenbaseNotSupportedError(err) {
			return nil, true, &control.Fault{Code: "not_supported", Message: err.Error()}
		}
		return nil, true, fenbaseFault("launch_failed", err)
	}
	if !launched {
		// A server without session.launch: create, start and wait in turn.
		if err := link.Call(callCtx, "session.create", "", createParams, &created); err != nil {
			if !fenbaseCreateRejected(err) {
				// No answer: the session may exist. Find it by its request and
				// remove it, so a timeout never leaves a session behind.
				h.discardFailedLaunch(link, runCtx, "", createParams)
			}
			if !h.isEnabled() {
				return nil, true, fenbaseDisabledFault()
			}
			if isFenbaseNotSupportedError(err) {
				return nil, true, &control.Fault{Code: "not_supported", Message: err.Error()}
			}
			return nil, true, fenbaseFault("launch_failed", err)
		}
		if err := link.Call(callCtx, "session.start", created.ID, nil, nil); err != nil {
			h.discardFailedLaunch(link, runCtx, created.ID, createParams)
			if !h.isEnabled() {
				return nil, true, fenbaseDisabledFault()
			}
			return nil, true, fenbaseFault("launch_failed", err)
		}
		if err := link.WaitReady(callCtx, created.ID); err != nil {
			h.discardFailedLaunch(link, runCtx, created.ID, createParams)
			if !h.isEnabled() {
				return nil, true, fenbaseDisabledFault()
			}
			return nil, true, fenbaseFault("launch_failed", err)
		}
	}
	if located != nil {
		select {
		case location := <-located:
			if location == "local" {
				h.discardFailedLaunch(link, runCtx, created.ID, createParams)
				return startLocal()
			}
		case <-callCtx.Done():
		}
	}
	if message != "" {
		if err := link.Call(callCtx, "session.send", created.ID, map[string]string{"text": message, "operation_id": uuid.NewString()}, nil); err != nil {
			if !h.isEnabled() {
				return nil, true, fenbaseDisabledFault()
			}
			return nil, true, &control.Fault{Code: "send_failed", Message: err.Error(), Retryable: false}
		}
	}
	h.recordSessionOwner(created.ID, runtimeID)
	h.listLaunched(runtimeID, created)
	h.notifyChanged()
	return map[string]string{
		"session_id": normalizeFenbaseSessionID(created.ID),
		"runtime_id": runtimeID,
		"location":   "cloud",
	}, true, nil
}

const (
	fenbaseReadPages = 400
	fenbaseReadBytes = 256 << 10
)

// readFenbaseSession answers sessions.read in the shape the clients' session
// views already use for the cloud computer: the terminal's state and the
// screen text. A Fenbase session has no terminal screen, so the text is its
// conversation, written the way `fen fenbase attach` replays it. Long
// sessions keep the latest text and report the screen as incomplete.
func readFenbaseSession(ctx context.Context, link *fenbaselink.Link, id string) (map[string]any, error) {
	var listing fenbaseSessionListPayload
	if err := link.Call(ctx, "sessions.list", "", nil, &listing); err != nil {
		return nil, err
	}
	state, harness, found := "live", "", false
	for _, session := range listing.Sessions {
		if normalizeFenbaseSessionID(session.ID) != normalizeFenbaseSessionID(id) {
			continue
		}
		found, harness = true, session.Harness
		if session.State == "stopped" || session.State == "failed" || session.State == "archived" {
			state = "exited"
		}
	}
	if !found {
		return nil, &control.Fault{Code: "session_not_found", Message: "Session not found"}
	}
	var text bytes.Buffer
	displayed := map[string]string{}
	complete := true
	after := uint64(0)
	for page := 0; ; page++ {
		if page == fenbaseReadPages {
			complete = false
			break
		}
		var events []agentservice.SessionEvent
		if err := link.Call(ctx, "trajectory.export", id, map[string]any{"after": after}, &events); err != nil {
			return nil, err
		}
		if len(events) == 0 {
			break
		}
		for _, event := range events {
			after = event.Sequence
			if event.Kind == "turn.completed" {
				clear(displayed)
				text.WriteString("\n\n")
				continue
			}
			if err := printFenbaseEventAt(&text, event, false, displayed, true); err != nil {
				return nil, err
			}
		}
		if text.Len() > 2*fenbaseReadBytes {
			complete = false
			text.Next(text.Len() - fenbaseReadBytes)
		}
	}
	screen := text.String()
	if len(screen) > fenbaseReadBytes {
		complete = false
		screen = screen[len(screen)-fenbaseReadBytes:]
	}
	if !complete {
		// Start at a line, never inside a multi-byte character.
		if cut := strings.IndexByte(screen, '\n'); cut >= 0 {
			screen = screen[cut+1:]
		}
	}
	short := normalizeFenbaseSessionID(id)
	return map[string]any{
		"terminal": map[string]any{"id": short, "agent": harness, "state": state, "labels": map[string]string{"fennec.session": short, "fennec.agent": harness, "fennec.source": "fenbase"}},
		"screen":   map[string]any{"text": strings.TrimRight(screen, "\n"), "complete": complete},
	}, nil
}
