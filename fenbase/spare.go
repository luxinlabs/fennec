package fenbase

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fennec/internal/agent"
	"fennec/internal/agentservice"
	"os"
	"time"
)

// FEN-1395: starting a Codex runtime takes about a second (sandbox, process,
// initialize, thread), and the native UI's startup asks the provider about
// the account, which takes up to another half second. A launch that waits
// for both cannot feel immediate. After a person's native Codex launch the
// server therefore prepares the next one: a started runtime with its thread,
// a native attachment and the answers to the UI's startup, held for the same
// person, workspace and agent. The next launch takes it instead of starting
// one, and another is prepared behind it.
//
// A spare is a session record marked Spare. It appears in no listing, and
// it becomes an ordinary session, with the launch's request identifier and
// creation time, only when a launch takes it. Spares are removed when the
// server starts, when they are no longer current, and when they are older
// than spareKept.

const (
	spareKept     = 12 * time.Hour
	spareSettle   = 1500 * time.Millisecond
	sparePrepared = 60 * time.Second
)

type spareRuntime struct {
	session    string
	host       *Host
	attachment *nativeAttachment
	// requests is the startup the attachment already ran, as the client
	// sent it; replay, done and timings are what openNative would return.
	requests [][]byte
	replay   []json.RawMessage
	done     int
	timings  []nativePreflightTiming
	thread   string
	prepared time.Time
	// missed says why no startup was prepared with the runtime.
	missed string
}

func spareKey(owner, workspace, harness string) string {
	return owner + "\x00" + workspace + "\x00" + harness
}

// spareEligible reports the launches a spare can serve: a native Codex UI
// with nothing chosen that the spare could not know ahead.
func spareEligible(harness, tui, model, project, location, host string, nativeUI bool) bool {
	return nativeUI && tui == "app-server" && agent.ConfigID(harness) == "codex" && model == "" && project == "" && (location == "" || location == "cloud") && host == ""
}

func cloneRequests(requests []json.RawMessage) [][]byte {
	cloned := make([][]byte, len(requests))
	for index, request := range requests {
		cloned[index] = append([]byte{}, request...)
	}
	return cloned
}

func sameRequests(prepared [][]byte, asked []json.RawMessage) bool {
	if len(prepared) != len(asked) {
		return false
	}
	for index := range prepared {
		if !bytes.Equal(prepared[index], asked[index]) {
			return false
		}
	}
	return true
}

func (server *Server) takeSpare(key string) *spareRuntime {
	server.spareMu.Lock()
	defer server.spareMu.Unlock()
	spare := server.spares[key]
	delete(server.spares, key)
	return spare
}

// currentRuntimeKey is the key a runtime started now for this session would
// have. A spare whose key differs was prepared for another account, agent
// build or configuration.
func (server *Server) currentRuntimeKey(connection *peer, session Session) (agentservice.RuntimeKey, error) {
	service, err := server.service(session.Owner, session.Workspace)
	if err != nil {
		return agentservice.RuntimeKey{}, err
	}
	serviceLock := server.workspaceLock("services/" + service.Scope.Key())
	serviceLock.Lock()
	defer serviceLock.Unlock()
	config, err := server.launchProfile(service.Scope.Home, session.Harness)
	if err != nil {
		return agentservice.RuntimeKey{}, err
	}
	profile, err := activeProfile(service, session.Harness)
	if err != nil {
		return agentservice.RuntimeKey{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if profile, err = server.currentGatewayProfile(ctx, service, profile); err != nil {
		return agentservice.RuntimeKey{}, err
	}
	provenance, err := runtimeProvenance(service, session, profile, config, connection.epoch)
	return provenance.Key, err
}

// claimSpare turns the prepared runtime into the session a launch asked for.
// It reports false when there is none to use; the launch then starts its own.
func (server *Server) claimSpare(connection *peer, current User, workspace Workspace, harness, request string, preflight []json.RawMessage) (Session, map[string]any, bool) {
	began := time.Now()
	spare := server.takeSpare(spareKey(current.ID, workspace.ID, harness))
	if spare == nil {
		return Session{}, nil, false
	}
	usable := func() bool {
		server.mu.Lock()
		host := server.hosts[spare.session]
		server.mu.Unlock()
		if host == nil || host != spare.host || time.Since(spare.prepared) > spareKept {
			return false
		}
		select {
		case <-host.done:
			return false
		default:
		}
		host.mu.Lock()
		ready := host.ready
		host.mu.Unlock()
		if !ready || host.authorized() != nil {
			return false
		}
		key, err := server.currentRuntimeKey(connection, host.session)
		return err == nil && key == host.key
	}
	if !usable() {
		go server.discardSpare(spare)
		return Session{}, nil, false
	}
	var session Session
	claimed := false
	err := server.Store.Update(func(next *State) error {
		if _, found := createdByRequest(*next, workspace.ID, current.ID, request); found {
			return nil
		}
		item, exists := next.Sessions[spare.session]
		if !exists || !item.Spare {
			return errors.New("spare runtime is gone")
		}
		item.Spare = false
		item.CreateRequest = request
		item.Created = time.Now().UTC()
		next.Sessions[item.ID] = item
		session, claimed = item, true
		return nil
	})
	if err != nil || !claimed {
		go server.discardSpare(spare)
		return Session{}, nil, false
	}
	spare.host.spare.Store(false)
	result := map[string]any{"thread_id": spare.thread, "agent": session.Harness, "ensured": true, "spare": true}
	// Why the prepared startup was not used, for timing reports.
	missed := spare.missed
	if spare.attachment != nil && sameRequests(spare.requests, preflight) {
		select {
		case <-spare.attachment.done:
			missed = "attachment closed"
		default:
			id, err := connection.adoptNative(spare.attachment)
			if err != nil {
				missed = err.Error()
			} else {
				result["attachment"], result["preflight"], result["preflight_done"], result["preflight_timings"] = id, spare.replay, spare.done, spare.timings
				result["ready_ms"], result["connect_ms"] = time.Since(began).Milliseconds(), 0
				return session, result, true
			}
		}
	} else if spare.attachment != nil {
		missed = "startup changed"
		spare.attachment.close()
	}
	// The runtime is ready; only the attachment is opened now.
	opened, err := server.openNative(connection, session, nativeOpenOptions{Ensure: true, Only: "app-server", Preflight: preflight})
	if err != nil {
		// The session exists and is the launch's: report it without a UI
		// attachment and let the client attach as for any session.
		return session, nil, true
	}
	if fields, ok := opened.(map[string]any); ok {
		fields["spare"], fields["spare_startup_missed"] = true, missed
		return session, fields, true
	}
	return session, nil, true
}

// prepareSpare starts the next launch's runtime in the background.
func (server *Server) prepareSpare(connection *peer, current User, workspace Workspace, harness string, preflight []json.RawMessage) {
	if server.Config.DisableSpareRuntimes {
		return
	}
	key := spareKey(current.ID, workspace.ID, harness)
	server.spareMu.Lock()
	if server.spares == nil {
		server.spares, server.sparePreparing = map[string]*spareRuntime{}, map[string]bool{}
	}
	if server.spares[key] != nil || server.sparePreparing[key] {
		server.spareMu.Unlock()
		return
	}
	server.sparePreparing[key] = true
	server.spareMu.Unlock()
	// The identity the runtime is started for. It ends with the server, not
	// with the connection whose launch asked for it.
	identity := &peer{user: connection.user, epoch: connection.epoch, workspace: workspace.ID, address: connection.address, done: make(chan struct{}), attached: map[string]uint64{}}
	requests := cloneRequests(preflight)
	server.mu.Lock()
	if server.closing {
		server.mu.Unlock()
		server.spareMu.Lock()
		delete(server.sparePreparing, key)
		server.spareMu.Unlock()
		return
	}
	server.hostWG.Add(1)
	server.mu.Unlock()
	go func() {
		defer server.hostWG.Done()
		// Let the launch that asked for this finish starting its own UI.
		time.Sleep(spareSettle)
		spare, err := server.buildSpare(identity, current, workspace, harness, requests)
		server.spareMu.Lock()
		delete(server.sparePreparing, key)
		if err == nil {
			server.spares[key] = spare
		}
		server.spareMu.Unlock()
		server.mu.Lock()
		closing := server.closing
		server.mu.Unlock()
		if err == nil && closing {
			if taken := server.takeSpare(key); taken != nil {
				server.discardSpare(taken)
			}
		}
	}()
}

func (server *Server) buildSpare(identity *peer, current User, workspace Workspace, harness string, requests [][]byte) (*spareRuntime, error) {
	server.mu.Lock()
	closing := server.closing
	server.mu.Unlock()
	if closing {
		return nil, errors.New("server is shutting down")
	}
	session, err := server.newSession(current, workspace, harness, "", "", "", "")
	if err != nil {
		return nil, err
	}
	session.NativeUI, session.Spare = true, true
	if err := server.Store.Update(func(next *State) error {
		id, err := newSessionID(next)
		if err != nil {
			return err
		}
		session.ID = id
		next.Sessions[id] = session
		return nil
	}); err != nil {
		return nil, err
	}
	host, err := server.ensureSpareReady(identity, session)
	if err != nil {
		server.removeSpareSession(session.ID)
		return nil, err
	}
	host.mu.Lock()
	socket, thread := host.nativeSocket, host.remote
	host.mu.Unlock()
	spare := &spareRuntime{session: session.ID, host: host, thread: thread, prepared: time.Now()}
	if socket == "" || thread == "" {
		server.discardSpare(spare)
		return nil, errors.New("this agent runtime does not expose a native remote UI")
	}
	// The attachment and the UI's startup are prepared too when the client
	// said what its UI asks. Without them the runtime alone is still ahead.
	if len(requests) > 0 {
		attachment, err := newNativeAttachment(host, socket)
		if err != nil {
			spare.missed = err.Error()
		} else {
			asked := make([]json.RawMessage, len(requests))
			for index, request := range requests {
				asked[index] = request
			}
			replay, done, timings, err := attachment.preflight(asked, thread)
			if err != nil {
				spare.missed = err.Error()
				attachment.close()
			} else {
				go attachment.pump()
				spare.attachment, spare.requests, spare.replay, spare.done, spare.timings = attachment, requests, replay, done, timings
			}
		}
	}
	return spare, nil
}

func (server *Server) ensureSpareReady(identity *peer, session Session) (*Host, error) {
	host, err := server.ensureReady(identity, session, sparePrepared)
	if err != nil {
		// A runtime that started but never became ready must not linger.
		server.mu.Lock()
		started := server.hosts[session.ID]
		server.mu.Unlock()
		if started != nil {
			started.Stop()
			<-started.done
		}
		return nil, err
	}
	host.spare.Store(true)
	return host, nil
}

// discardSpare stops a spare's runtime and removes its record.
func (server *Server) discardSpare(spare *spareRuntime) {
	if spare.attachment != nil {
		spare.attachment.close()
	}
	if spare.host != nil {
		spare.host.Stop()
		timer := time.NewTimer(15 * time.Second)
		select {
		case <-spare.host.done:
		case <-timer.C:
		}
		timer.Stop()
	}
	server.removeSpareSession(spare.session)
}

// removeSpareSession deletes a record that is still a spare. It is not
// counted as a deleted session: it never was one.
func (server *Server) removeSpareSession(id string) {
	workspace := ""
	removed := false
	server.Store.Update(func(state *State) error {
		session, exists := state.Sessions[id]
		if !exists || !session.Spare {
			return nil
		}
		workspace, removed = session.Workspace, true
		delete(state.Sessions, id)
		return nil
	})
	if !removed {
		return
	}
	server.Store.mu.Lock()
	delete(server.Store.eventSequences, id)
	delete(server.Store.eventIndexes, id)
	server.Store.mu.Unlock()
	os.RemoveAll(server.Store.SessionPath(workspace, id))
}

// removeStaleSpares deletes the spares a previous server process left: their
// runtimes ended with it.
func (server *Server) removeStaleSpares() {
	for id, session := range server.Store.Snapshot().Sessions {
		if session.Spare {
			server.removeSpareSession(id)
		}
	}
}
