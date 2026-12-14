package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fennec/internal/agent"
	"fennec/internal/agentservice"
	"fennec/internal/control"
	"fennec/internal/fenbaselink"
	"fennec/internal/fenbasetui"
	"io"
	"strings"
	"time"
)

// FEN-1395: a new Codex session on Fenbase took over twelve seconds to
// become usable. Every request to the server costs a network round trip
// (about 225 ms from the owner's Mac), a launch made about ten of them one
// after the other, each attach opened its own SSH tunnel (about four
// seconds), and the Codex UI then made a dozen dependent requests of its
// own. Now the daemon launches with one request, which also opens the
// native attachment and runs the UI's startup next to the app-server, keeps
// that attachment on its existing connection, and hands it to the attach
// command that follows.

// fenbaseBridgeRequest is what `fen fenbase attach` asks the daemon.
type fenbaseBridgeRequest struct {
	Context string `json:"context"`
	Session string `json:"session"`
	// ParkedOnly asks only for a bridge a launch already opened, so a
	// session that runs on this Mac is not looked up on the server.
	ParkedOnly bool `json:"parked_only"`
}

type fenbaseBridgeAnswer struct {
	Socket string `json:"socket,omitempty"`
	Thread string `json:"thread_id,omitempty"`
	Agent  string `json:"agent,omitempty"`
	UI     string `json:"ui,omitempty"`
}

// fenbaseNativeApp reports the agents whose native UI runs on this Mac
// against the server's app-server.
func fenbaseNativeApp(name string) bool { return agent.ConfigID(name) == "codex" }

func (h *fenbaseControl) rememberStartup(startup fenbasetui.Startup) {
	path := fenbasetui.StartupPath(h.home)
	// The stored order is kept while it still covers what the UI asked: the
	// server prepares the next session's startup for exactly these requests.
	if len(startup.Requests) == 0 || fenbasetui.LoadStartup(path).Covers(startup) {
		return
	}
	_ = fenbasetui.SaveStartup(path, startup)
}

// parkBridge keeps a bridge a launch opened until its attach command asks.
func (h *fenbaseControl) parkBridge(runtimeID, session string, bridge *fenbasetui.Bridge) {
	key := runtimeID + "\x00" + normalizeFenbaseSessionID(session)
	h.mu.Lock()
	if h.bridges == nil {
		h.bridges = map[string]*fenbasetui.Bridge{}
	}
	previous := h.bridges[key]
	h.bridges[key] = bridge
	h.mu.Unlock()
	if previous != nil {
		go previous.Close()
	}
	go func() {
		<-bridge.Done()
		h.mu.Lock()
		if h.bridges[key] == bridge {
			delete(h.bridges, key)
		}
		h.mu.Unlock()
	}()
}

func (h *fenbaseControl) takeBridge(runtimeID, session string) *fenbasetui.Bridge {
	key := runtimeID + "\x00" + normalizeFenbaseSessionID(session)
	h.mu.Lock()
	bridge := h.bridges[key]
	delete(h.bridges, key)
	h.mu.Unlock()
	if bridge == nil {
		return nil
	}
	select {
	case <-bridge.Done():
		return nil
	default:
		return bridge
	}
}

// serveBridge starts a bridge on the connection that opened the attachment.
func (h *fenbaseControl) serveBridge(runCtx context.Context, caller fenbasetui.Caller, session string, opened fenbasetui.Opened, sent fenbasetui.Startup) (*fenbasetui.Bridge, error) {
	bridge, err := fenbasetui.Serve(runCtx, caller, session, opened, sent, h.rememberStartup)
	if err != nil {
		closeCtx, stop := context.WithTimeout(context.Background(), 3*time.Second)
		caller.Call(closeCtx, "session.tui.close", session, map[string]string{"attachment": opened.Attachment}, nil)
		stop()
	}
	return bridge, err
}

// tuiBridge answers fenbase.tui.bridge: the socket of a native attachment
// for one local UI, on the daemon's own connection.
func (h *fenbaseControl) tuiBridge(ctx context.Context, raw json.RawMessage) (any, error) {
	if !h.isEnabled() {
		return nil, fenbaseDisabledFault()
	}
	var request fenbaseBridgeRequest
	if json.Unmarshal(raw, &request) != nil || request.Session == "" {
		return nil, &control.Fault{Code: "invalid_params", Message: "session is required"}
	}
	session, err := canonicalFenbaseSessionID(request.Session)
	if err != nil {
		return nil, err
	}
	link, runtimeID, runCtx, ok := h.activeSessionLink()
	if !ok || runtimeID != fenbaseRuntimePrefix+request.Context {
		return nil, &control.Fault{Code: "fenbase_context_inactive", Message: "This Fenbase context is not the daemon's connection"}
	}
	answer := func(bridge *fenbasetui.Bridge) (any, error) {
		return fenbaseBridgeAnswer{Socket: bridge.Socket, Thread: bridge.Thread, Agent: bridge.Agent}, nil
	}
	if bridge := h.takeBridge(runtimeID, session); bridge != nil {
		return answer(bridge)
	}
	if request.ParkedOnly {
		return nil, &control.Fault{Code: "not_parked", Message: "No attachment is waiting for this session"}
	}
	callCtx, cancel := h.operationContext(ctx, runCtx, 28*time.Second)
	defer cancel()
	client, err := link.Wait(callCtx)
	if err != nil {
		return nil, fenbaseFault("attach_failed", err)
	}
	sent := fenbasetui.LoadStartup(fenbasetui.StartupPath(h.home))
	var opened fenbasetui.Opened
	err = client.Call(callCtx, "session.tui.open", session, map[string]any{"ensure": true, "only": "app-server", "preflight": sent.Preflight()}, &opened)
	if err != nil && len(sent.Requests) > 0 && strings.Contains(err.Error(), "preflight") {
		sent = fenbasetui.Startup{}
		err = client.Call(callCtx, "session.tui.open", session, map[string]any{"ensure": true, "only": "app-server"}, &opened)
	}
	if err != nil {
		return nil, fenbaseFault("attach_failed", err)
	}
	if opened.UI == "terminal" || !fenbaseNativeApp(opened.Agent) {
		if opened.Attachment != "" {
			// An older server opened the terminal anyway; its viewer belongs
			// to the attach command's own connection.
			client.Call(callCtx, "session.tui.close", session, map[string]string{"attachment": opened.Attachment}, nil)
		}
		return fenbaseBridgeAnswer{UI: "terminal", Agent: opened.Agent}, nil
	}
	bridge, err := h.serveBridge(runCtx, client, session, opened, sent)
	if err != nil {
		return nil, fenbaseFault("attach_failed", err)
	}
	return answer(bridge)
}

// fenbaseLaunched is the server's answer to session.launch.
type fenbaseLaunched struct {
	Session agentservice.Session `json:"session"`
	TUI     *fenbasetui.Opened   `json:"tui"`
}

// launchFenbase creates, starts and waits for a server session with one
// request and parks its native attachment for the attach command. supported
// is false when the server predates session.launch; nothing was created then.
func (h *fenbaseControl) launchFenbase(ctx, runCtx context.Context, link *fenbaselink.Link, runtimeID, harness string, createParams map[string]any) (created agentservice.Session, supported bool, err error) {
	client, err := link.Wait(ctx)
	if err != nil {
		return created, true, err
	}
	params := map[string]any{}
	for key, value := range createParams {
		params[key] = value
	}
	var sent fenbasetui.Startup
	if fenbaseNativeApp(harness) {
		sent = fenbasetui.LoadStartup(fenbasetui.StartupPath(h.home))
		params["tui"], params["preflight"] = "app-server", sent.Preflight()
	}
	var launched fenbaseLaunched
	if err = client.Call(ctx, "session.launch", "", params, &launched); err != nil {
		var fault *control.Fault
		if errors.As(err, &fault) && fault.Code == "unsupported_operation" {
			return created, false, nil
		}
		return created, true, err
	}
	if launched.TUI != nil && launched.TUI.Attachment != "" && launched.TUI.UI != "terminal" {
		if bridge, err := h.serveBridge(runCtx, client, launched.Session.ID, *launched.TUI, sent); err == nil {
			h.parkBridge(runtimeID, launched.Session.ID, bridge)
		}
	}
	return launched.Session, true, nil
}

// agentLocation is where this server last said an agent runs, when known.
func (h *fenbaseControl) agentLocation(runtimeID, name string) (string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	location, known := h.agentLocations[runtimeID+"\x00"+name]
	return location, known
}

// readAgentLocation asks the server where an agent runs and remembers it.
func (h *fenbaseControl) readAgentLocation(ctx context.Context, link *fenbaselink.Link, runtimeID, name string) (string, error) {
	var preferences map[string]struct {
		Location string `json:"location"`
	}
	if err := link.Call(ctx, "agents.settings", "", nil, &preferences); err != nil {
		return "", err
	}
	location := preferences[name].Location
	h.mu.Lock()
	if h.agentLocations == nil {
		h.agentLocations = map[string]string{}
	}
	h.agentLocations[runtimeID+"\x00"+name] = location
	h.mu.Unlock()
	return location, nil
}

// fenbasePrepareEvery is how often a server is asked to keep a session
// prepared. The server keeps one by itself after every launch; asking covers
// a server that restarted or whose prepared session aged out.
const fenbasePrepareEvery = 10 * time.Minute

// prepareFenbase asks the server to prepare the next Codex session while the
// user looks at this server's sessions, so the first launch is as fast as
// the following ones (FEN-1395). It never waits and its failure is silent:
// a launch without a prepared session only takes longer.
func (h *fenbaseControl) prepareFenbase(runCtx context.Context, link *fenbaselink.Link, runtimeID string) {
	const harness = "codex"
	h.mu.Lock()
	if last, asked := h.preparedAt[runtimeID]; asked && time.Since(last) < fenbasePrepareEvery {
		h.mu.Unlock()
		return
	}
	if h.preparedAt == nil {
		h.preparedAt = map[string]time.Time{}
	}
	h.preparedAt[runtimeID] = time.Now()
	h.mu.Unlock()
	go func() {
		ctx, cancel := h.operationContext(context.Background(), runCtx, 20*time.Second)
		defer cancel()
		// Only for an agent the server hosts: one that runs on this Mac
		// never uses the server's runtime.
		if location, err := h.readAgentLocation(ctx, link, runtimeID, harness); err != nil || location == "local" {
			return
		}
		startup := fenbasetui.LoadStartup(fenbasetui.StartupPath(h.home))
		_ = link.Call(ctx, "session.prepare", "", map[string]any{"harness": harness, "native_ui": true, "tui": "app-server", "preflight": startup.Preflight()}, nil)
	}()
}

const fenbaseLaunchedListingFor = 1500 * time.Millisecond

// rememberListing keeps the server's last session listing, so a session this
// daemon just launched can be listed without asking the server again.
func (h *fenbaseControl) rememberListing(runtimeID string, payload fenbaseSessionListPayload) {
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	// A listing asked for before a launch finished does not hold the new
	// session; it must not replace the one that does.
	if h.listingRuntime == runtimeID && time.Now().Before(h.listingLaunchedUntil) {
		return
	}
	h.listingPayload, h.listingRuntime = data, runtimeID
}

// listLaunched adds a session this daemon just launched to the last listing
// and serves that for a moment: the window opens the session as soon as the
// listing shows it, and a fresh listing costs a slow round trip.
func (h *fenbaseControl) listLaunched(runtimeID string, session agentservice.Session) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.listingRuntime != runtimeID || len(h.listingPayload) == 0 {
		return
	}
	var payload fenbaseSessionListPayload
	if json.Unmarshal(h.listingPayload, &payload) != nil {
		return
	}
	for _, listed := range payload.Sessions {
		if listed.ID == session.ID {
			return
		}
	}
	payload.Sessions = append(payload.Sessions, session)
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	h.listingPayload, h.listingLaunchedUntil = data, time.Now().Add(fenbaseLaunchedListingFor)
}

func (h *fenbaseControl) launchedListing(runtimeID string) (fenbaseSessionListPayload, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var payload fenbaseSessionListPayload
	if h.listingRuntime != runtimeID || !time.Now().Before(h.listingLaunchedUntil) || json.Unmarshal(h.listingPayload, &payload) != nil {
		return payload, false
	}
	return payload, true
}

// fenbaseDaemonAttach runs the native UI on an attachment the daemon holds on
// its existing connection. handled is false when the daemon has none to
// offer; the caller then attaches over its own connection.
func fenbaseDaemonAttach(ctx context.Context, home, contextName, session string, parkedOnly bool, input io.Reader, output io.Writer) (handled bool, err error) {
	if contextName == "" {
		return false, nil
	}
	socket, err := controlSocket()
	if err != nil {
		return false, nil
	}
	callCtx, cancel := context.WithTimeout(ctx, 35*time.Second)
	var answer fenbaseBridgeAnswer
	err = (control.Client{Socket: socket}).Call(callCtx, "fenbase.tui.bridge", fenbaseBridgeRequest{Context: contextName, Session: session, ParkedOnly: parkedOnly}, &answer)
	cancel()
	if err != nil || answer.Socket == "" || answer.Thread == "" {
		return false, nil
	}
	return true, runFenbaseCodexUI(ctx, home, contextName, session, answer.Socket, answer.Thread, input, output)
}
