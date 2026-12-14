package fenbase

import (
	"encoding/json"
	"os"
	"testing"
)

// FEN-1395: a runtime prepared ahead is not a session: it is listed nowhere
// and does not outlive the server process that started it.
func TestSpareRuntimeIsNotListedAndIsRemovedAtStart(t *testing.T) {
	store, server, session, connection := recoveryFixture(t)
	spare := Session{ID: "spare-river", Owner: session.Owner, Workspace: session.Workspace, Harness: "codex", State: "stopped", NativeUI: true, Spare: true}
	if err := store.Update(func(state *State) error { state.Sessions[spare.ID] = spare; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(store.SessionPath(spare.Workspace, spare.ID), 0700); err != nil {
		t.Fatal(err)
	}
	for _, operation := range []string{"session.list", "sessions.list"} {
		listed, err := server.dispatch(connection, Message{Version: 1, ID: "1", Type: operation})
		if err != nil {
			t.Fatal(err)
		}
		data, _ := json.Marshal(listed)
		if string(data) == "" || containsSession(data, spare.ID) || !containsSession(data, session.ID) {
			t.Fatalf("%s = %s", operation, data)
		}
	}
	sessions, _, err := store.SnapshotWorkspaceSessions(session.Workspace)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("backup holds %d sessions (%v)", len(sessions), err)
	}
	if !sameRequests(cloneRequests([]json.RawMessage{json.RawMessage(`{"a":1}`)}), []json.RawMessage{json.RawMessage(`{"a":1}`)}) || sameRequests(nil, []json.RawMessage{json.RawMessage(`{}`)}) {
		t.Fatal("prepared startup compared wrongly")
	}
	if !spareEligible("codex", "app-server", "", "", "", "", true) || spareEligible("codex", "app-server", "gpt", "", "", "", true) || spareEligible("claude", "app-server", "", "", "", "", true) || spareEligible("codex", "", "", "", "", "", true) {
		t.Fatal("wrong launches take a prepared runtime")
	}
	deleted := store.Snapshot().DeletedSessions
	server.removeStaleSpares()
	state := store.Snapshot()
	if _, exists := state.Sessions[spare.ID]; exists {
		t.Fatal("stale spare kept")
	}
	if _, exists := state.Sessions[session.ID]; !exists || state.DeletedSessions != deleted {
		t.Fatalf("a session was removed or counted as deleted: %+v", state.Sessions)
	}
	if _, err := os.Stat(store.SessionPath(spare.Workspace, spare.ID)); !os.IsNotExist(err) {
		t.Fatalf("spare files kept: %v", err)
	}
}

func containsSession(data []byte, id string) bool {
	var decoded any
	json.Unmarshal(data, &decoded)
	found := false
	var visit func(any)
	visit = func(value any) {
		switch item := value.(type) {
		case map[string]any:
			if item["id"] == id {
				found = true
			}
			for _, child := range item {
				visit(child)
			}
		case []any:
			for _, child := range item {
				visit(child)
			}
		}
	}
	visit(decoded)
	return found
}
