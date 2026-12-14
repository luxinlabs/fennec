package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fennec/internal/agent"
	"fennec/internal/agentservice"
	"fennec/internal/cloudops"
	"fennec/internal/control"
	"fennec/internal/fenbaselink"
	"fennec/internal/launcher"
	cloudruntime "fennec/internal/runtime"
	"fennec/internal/sessionid"
	"fennec/internal/terminalstream"
	"path/filepath"
	"slices"
	"time"
)

// Fenbase sessions use Fennec's terminal path (FEN-1395): the daemon holds
// one terminalstream.Transport per server connection, exactly the transport
// it holds to a Fennec cloud computer, and a session is started and viewed
// through terminalstream.OfferLocal and launcher.ExecuteStream. The only
// Fenbase part is where the bytes travel: the connection that authenticated
// its user and workspace, instead of an SSH exec channel.

// fenbaseStreamCapability is how a server says it serves the terminal stream.
const fenbaseStreamCapability = "terminal_stream_v1"

// fenbaseLaunchCapability is how it says a launch operation starts a session
// before its viewer connects, and fenbaseLaunchLabel marks that viewer's
// attach.
const (
	fenbaseLaunchCapability = "terminal_launch_v1"
	fenbaseLaunchLabel      = "fenbase.launch"
)

// fenbasePlanRequest is what a terminal command asks the daemon: a new
// session of Agent, or a view of Session.
type fenbasePlanRequest struct {
	Context   string   `json:"context"`
	Session   string   `json:"session,omitempty"`
	Agent     string   `json:"agent,omitempty"`
	Directory string   `json:"directory,omitempty"`
	Arguments []string `json:"arguments,omitempty"`
}

// terminalTransport is the terminal transport of the daemon's connection to
// this server, opened on first use and replaced with the connection.
func (h *fenbaseControl) terminalTransport(ctx context.Context, link *fenbaselink.Link) (*terminalstream.Transport, error) {
	client, err := link.Wait(ctx)
	if err != nil {
		return nil, err
	}
	h.mu.Lock()
	if h.streamClient != client {
		h.streamClient, h.stream, h.streamServed, h.streamLaunches = client, nil, nil, false
	}
	served, transport := h.streamServed, h.stream
	h.mu.Unlock()
	if served == nil {
		var described struct {
			Capabilities []string `json:"capabilities"`
		}
		if err := client.Call(ctx, "api.methods", "", nil, &described); err != nil {
			return nil, err
		}
		answer := slices.Contains(described.Capabilities, fenbaseStreamCapability)
		served = &answer
		h.mu.Lock()
		if h.streamClient == client {
			h.streamServed = served
			h.streamLaunches = slices.Contains(described.Capabilities, fenbaseLaunchCapability)
		}
		h.mu.Unlock()
	}
	if !*served {
		return nil, errFenbaseNoStream
	}
	if transport != nil && !transport.Alive() {
		// A stream that failed cannot be reopened on its connection.
		client.Close()
		return nil, errors.New("the connection to the Fenbase server is recovering")
	}
	if transport == nil {
		h.mu.Lock()
		if h.streamClient == client && h.stream == nil {
			input, output := client.TerminalStream()
			h.stream = terminalstream.StartPipes(input, output)
			// A stream that ended cannot be reopened on its connection, and
			// what the server still sends for it would hold up every other
			// answer: a new connection replaces both.
			go func(stream *terminalstream.Transport) {
				<-stream.Done()
				client.Close()
			}(h.stream)
		}
		transport = h.stream
		h.mu.Unlock()
		if transport == nil {
			return nil, errors.New("the connection to the Fenbase server is recovering")
		}
	}
	if err := transport.Ready(ctx); err != nil {
		return nil, err
	}
	return transport, nil
}

var errFenbaseNoStream = errors.New("this Fenbase server does not serve terminal streams")

// streamServed reports whether this server serves the terminal stream.
func (h *fenbaseControl) fenbaseStreams(ctx context.Context, link *fenbaselink.Link) bool {
	_, err := h.terminalTransport(ctx, link)
	return err == nil
}

// terminalPlan offers a local terminal stream for a new session or for a
// view of an existing one; the command that asked runs it with
// launcher.ExecuteStream. Nothing is started before that command connects.
func (h *fenbaseControl) terminalPlan(ctx context.Context, raw json.RawMessage) (any, error) {
	if !h.isEnabled() {
		return nil, fenbaseDisabledFault()
	}
	var request fenbasePlanRequest
	if json.Unmarshal(raw, &request) != nil || (request.Session == "") == (request.Agent == "") {
		return nil, &control.Fault{Code: "invalid_params", Message: "a session or an agent is required"}
	}
	link, runtimeID, runCtx, ok := h.activeSessionLink()
	if !ok || runtimeID != fenbaseRuntimePrefix+request.Context {
		return nil, &control.Fault{Code: "fenbase_context_inactive", Message: "This Fenbase context is not the daemon's connection"}
	}
	callCtx, cancel := h.operationContext(ctx, runCtx, 28*time.Second)
	defer cancel()
	if request.Agent != "" {
		// An agent that runs on this Mac is started there, by the caller.
		location, known := h.agentLocation(runtimeID, request.Agent)
		if !known {
			var err error
			if location, err = h.readAgentLocation(callCtx, link, runtimeID, request.Agent); err != nil {
				return nil, fenbaseFault("fenbase_call_failed", err)
			}
		} else {
			go func() {
				readCtx, cancel := h.operationContext(context.Background(), runCtx, 20*time.Second)
				defer cancel()
				h.readAgentLocation(readCtx, link, runtimeID, request.Agent)
			}()
		}
		if location == "local" {
			return nil, &control.Fault{Code: "runs_locally", Message: "This agent runs on this Mac"}
		}
	}
	transport, err := h.terminalTransport(callCtx, link)
	if errors.Is(err, errFenbaseNoStream) {
		return nil, &control.Fault{Code: "not_supported", Message: err.Error()}
	}
	if err != nil {
		return nil, fenbaseFault("fenbase_call_failed", err)
	}
	directory := filepath.Join(h.home, ".config/fennec/ipc")
	if request.Agent != "" {
		id, err := sessionid.Allocate(h.home)
		if err != nil {
			return nil, err
		}
		launch := cloudruntime.LocalLaunch{ID: id, Agent: agent.ConfigID(request.Agent), LocalDirectory: request.Directory}
		// A session on the server has no command line: a lone prompt becomes
		// its first message, options stay with the server's agent defaults.
		if len(request.Arguments) == 1 && len(request.Arguments[0]) > 0 && request.Arguments[0][0] != '-' && cloudruntime.PromptAgents[launch.Agent] {
			launch.Prompt = request.Arguments[0]
		}
		path, err := offerTerminal(runCtx, transport, directory, launch)
		if err != nil {
			return nil, &control.Fault{Code: "launch_failed", Message: err.Error()}
		}
		h.recordSessionOwner(id, runtimeID)
		// The session exists once the command connects; the listing follows.
		go func() {
			for _, wait := range []time.Duration{400 * time.Millisecond, 1500 * time.Millisecond, 4 * time.Second} {
				select {
				case <-runCtx.Done():
					return
				case <-time.After(wait):
					h.notifyChanged()
				}
			}
		}()
		return launcher.LaunchPlan{StreamID: id, StreamPath: path, SessionID: id, Agent: launch.Agent, NoReceipt: true}, nil
	}
	session, err := canonicalFenbaseSessionID(request.Session)
	if err != nil {
		return nil, err
	}
	session = normalizeFenbaseSessionID(session)
	var labels map[string]string
	name, listed := "", false
	if pending, offered := h.takeOfferedLaunch(runtimeID, session); offered {
		if !pending.launched {
			return pending.plan, nil
		}
		// Its launch is on the way to the server ahead of this attach.
		name, listed, labels = pending.agent, true, map[string]string{fenbaseLaunchLabel: "sent"}
	}
	if !listed {
		name, listed = h.listedSessionAgent(runtimeID, session)
	}
	if !listed {
		if name, err = h.fenbaseSessionAgent(callCtx, link, session); err != nil {
			return nil, err
		}
	}
	stream, err := sessionid.Random()
	if err != nil {
		return nil, err
	}
	// The server finds the terminal by the session; a Fenbase listing has no
	// terminal address to give.
	opening := terminalstream.Frame{Type: "attach", ID: stream, Terminal: &cloudruntime.LocalTerminal{ID: session, Address: "tfenbase", Labels: labels}}
	path, err := offerTerminalFrame(runCtx, transport, directory, opening)
	if err != nil {
		return nil, &control.Fault{Code: "attach_failed", Message: err.Error()}
	}
	return launcher.LaunchPlan{StreamID: stream, StreamPath: path, SessionID: session, Agent: name, Resume: true, NoReceipt: true}, nil
}

// fenbaseOfferedLaunchFor is how long an offered launch waits for its viewer;
// terminalstream.OfferLocal keeps the stream open that long.
const fenbaseOfferedLaunchFor = 25 * time.Second

type fenbaseOfferedLaunch struct {
	plan    launcher.LaunchPlan
	runtime string
	until   time.Time
	// launched: the server was already asked to start it; agent is its agent.
	launched bool
	agent    string
}

// offerLaunch offers a new session of an agent as a terminal stream and
// lists it, without asking the server: the session is created by the frame
// its viewer sends. offered is false when the stream is not ready to use.
func (h *fenbaseControl) offerLaunch(runCtx context.Context, link *fenbaselink.Link, runtimeID, name string) (id string, offered bool) {
	h.mu.Lock()
	transport := h.stream
	ready := h.streamServed != nil && *h.streamServed && transport != nil && h.streamClient != nil
	launches := h.streamLaunches
	h.mu.Unlock()
	if !ready || !transport.IsReady() || !transport.Alive() {
		return "", false
	}
	id, err := sessionid.Allocate(h.home)
	if err != nil {
		return "", false
	}
	launch := cloudruntime.LocalLaunch{ID: id, Agent: agent.ConfigID(name)}
	pending := fenbaseOfferedLaunch{runtime: runtimeID, agent: launch.Agent}
	if launches {
		// The server starts creating the session now, while the window
		// starts the command that views it: the same launch operation a
		// session on a Fennec cloud computer starts with.
		if launch.Validate() != nil {
			return "", false
		}
		pending.launched = true
		go func() {
			ctx, cancel := h.operationContext(context.Background(), runCtx, 60*time.Second)
			defer cancel()
			transport.Operate(ctx, cloudops.Operation{Kind: "launch", Launch: &launch})
			h.notifyChanged()
		}()
	} else {
		path, err := offerTerminal(runCtx, transport, filepath.Join(h.home, ".config/fennec/ipc"), launch)
		if err != nil {
			return "", false
		}
		pending.plan = launcher.LaunchPlan{StreamID: id, StreamPath: path, SessionID: id, Agent: launch.Agent, NoReceipt: true}
	}
	now := time.Now()
	h.mu.Lock()
	if h.offeredLaunches == nil {
		h.offeredLaunches = map[string]fenbaseOfferedLaunch{}
	}
	for key, pending := range h.offeredLaunches {
		if now.After(pending.until) {
			delete(h.offeredLaunches, key)
		}
	}
	pending.until = now.Add(fenbaseOfferedLaunchFor)
	h.offeredLaunches[id] = pending
	h.mu.Unlock()
	h.recordSessionOwner(id, runtimeID)
	h.listLaunched(runtimeID, agentservice.Session{ID: id, Harness: name, State: "running", Created: now, NativeUI: true, TerminalUI: true})
	h.notifyChanged()
	// The server's own listing follows once the viewer has connected.
	go func() {
		for _, wait := range []time.Duration{1500 * time.Millisecond, 4 * time.Second} {
			select {
			case <-runCtx.Done():
				return
			case <-time.After(wait):
				h.notifyChanged()
			}
		}
	}()
	return id, true
}

// takeOfferedLaunch is the stream offered for a session that sessions.start
// has just named, once.
func (h *fenbaseControl) takeOfferedLaunch(runtimeID, session string) (fenbaseOfferedLaunch, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	pending, found := h.offeredLaunches[session]
	if !found || pending.runtime != runtimeID {
		return fenbaseOfferedLaunch{}, false
	}
	delete(h.offeredLaunches, session)
	return pending, time.Now().Before(pending.until)
}

// listedSessionAgent names a server session's agent from the last listing.
func (h *fenbaseControl) listedSessionAgent(runtimeID, session string) (string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var payload fenbaseSessionListPayload
	if h.listingRuntime != runtimeID || json.Unmarshal(h.listingPayload, &payload) != nil {
		return "", false
	}
	for _, row := range payload.Sessions {
		if normalizeFenbaseSessionID(row.ID) == session && row.Location != "local" && row.Harness != "" {
			return agent.ConfigID(row.Harness), true
		}
	}
	return "", false
}

// prepareLaunches opens the terminal stream of a new connection and asks
// where its agents run, so the first session does not wait for either.
func (h *fenbaseControl) prepareLaunches(runCtx context.Context, link *fenbaselink.Link, runtimeID string) {
	client, err := link.Wait(runCtx)
	h.mu.Lock()
	prepared := err != nil || h.preparedClient == client
	if !prepared {
		h.preparedClient = client
	}
	h.mu.Unlock()
	if prepared {
		return
	}
	ctx, cancel := h.operationContext(context.Background(), runCtx, 20*time.Second)
	defer cancel()
	if _, err := h.terminalTransport(ctx, link); err != nil {
		return
	}
	var preferences map[string]struct {
		Location string `json:"location"`
	}
	if link.Call(ctx, "agents.settings", "", nil, &preferences) != nil {
		return
	}
	h.mu.Lock()
	if h.agentLocations == nil {
		h.agentLocations = map[string]string{}
	}
	for name, preference := range preferences {
		h.agentLocations[runtimeID+"\x00"+name] = preference.Location
	}
	h.agentLocations[runtimeID+"\x00"] = ""
	h.mu.Unlock()
}

// fenbaseSessionAgent names the agent of a server session, and refuses one
// that runs on a computer: its terminal is there.
func (h *fenbaseControl) fenbaseSessionAgent(ctx context.Context, link *fenbaselink.Link, session string) (string, error) {
	var listing struct {
		Sessions []struct {
			ID       string `json:"id"`
			Harness  string `json:"harness"`
			Location string `json:"location"`
		} `json:"sessions"`
	}
	if err := link.Call(ctx, "sessions.list", "", nil, &listing); err != nil {
		return "", fenbaseFault("fenbase_call_failed", err)
	}
	for _, row := range listing.Sessions {
		if normalizeFenbaseSessionID(row.ID) != session {
			continue
		}
		if row.Location == "local" {
			return "", &control.Fault{Code: "runs_locally", Message: "This session runs on a computer"}
		}
		return agent.ConfigID(row.Harness), nil
	}
	return "", &control.Fault{Code: "not_found", Message: "Session not found"}
}

// fenbaseStreamPlan asks the daemon for a terminal stream. handled is false
// when this path does not apply: no daemon, an older server, or an agent or
// session that runs on this Mac.
func fenbaseStreamPlan(ctx context.Context, request fenbasePlanRequest) (plan launcher.LaunchPlan, handled bool, err error) {
	socket, err := controlSocket()
	if err != nil {
		return plan, false, nil
	}
	callCtx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	err = (control.Client{Socket: socket}).Call(callCtx, "fenbase.terminal.plan", request, &plan)
	var fault *control.Fault
	if errors.As(err, &fault) {
		switch fault.Code {
		case "not_supported", "runs_locally", "method_not_found", "unknown_method", "fenbase_context_inactive", "fenbase_disabled":
			return plan, false, nil
		}
	}
	if err != nil {
		return plan, plan.StreamPath != "" || fault != nil, err
	}
	return plan, plan.StreamPath != "", nil
}

// runFenbaseStream views a planned stream with Fennec's terminal viewer and
// follows the session across a lost connection or a replaced daemon.
func runFenbaseStream(home, contextName string, plan launcher.LaunchPlan, ready func()) error {
	intent := launcher.LaunchIntent{RequestID: plan.SessionID, Agent: plan.Agent}
	recovery := launcher.StreamRecovery{
		Lost: ready,
		Plan: func(ctx context.Context, receipt launcher.LaunchReceipt) (launcher.LaunchPlan, error) {
			if err := ensureControl(ctx); err != nil {
				return launcher.LaunchPlan{}, err
			}
			next, handled, err := fenbaseStreamPlan(ctx, fenbasePlanRequest{Context: contextName, Session: plan.SessionID})
			if err == nil && !handled {
				err = errors.New("connection is recovering")
			}
			return next, err
		},
	}
	return launcher.ExecuteStream(plan, intent, home, ready, recovery)
}
