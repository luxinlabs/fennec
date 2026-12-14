package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fennec/internal/agentservice"
	"fennec/internal/control"
	"fennec/internal/fenbaselink"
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

// fenbaseLaunched is the server's answer to session.launch.
type fenbaseLaunched struct {
	Session agentservice.Session `json:"session"`
}

// launchFenbase creates, starts and waits for a server session with one
// request. supported is false when the server predates session.launch;
// nothing was created then. Its terminal is viewed by the attach command.
func (h *fenbaseControl) launchFenbase(ctx context.Context, link *fenbaselink.Link, createParams map[string]any) (created agentservice.Session, supported bool, err error) {
	var launched fenbaseLaunched
	if err = link.Call(ctx, "session.launch", "", createParams, &launched); err != nil {
		var fault *control.Fault
		if errors.As(err, &fault) && fault.Code == "unsupported_operation" {
			return created, false, nil
		}
		return created, true, err
	}
	return launched.Session, true, nil
}

// agentLocation is where this server last said an agent runs, when known.
func (h *fenbaseControl) agentLocation(runtimeID, name string) (string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	location, known := h.agentLocations[runtimeID+"\x00"+name]
	if !known {
		// The server lists only the agents whose location was chosen; once
		// its whole answer was read, the others run where it runs them.
		_, known = h.agentLocations[runtimeID+"\x00"]
	}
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
