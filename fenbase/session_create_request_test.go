package fenbase

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// FEN-1388: session.create with a request_id is idempotent. Repeating the
// request, as a client does when it cannot tell whether the first one
// arrived, returns the session it already made.
func TestSessionCreateRepeatedRequestMakesOneSession(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "store"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	store.AddUser("alice", "test-password-alice", true)
	alice, _ := userByName(store.Snapshot(), "alice")
	if _, err = store.CreateWorkspace(alice, "foo"); err != nil {
		t.Fatal(err)
	}
	server := NewServer(store, Config{HBA: []HBARule{{"127.0.0.0/8", "*", "*", "scram-sha-256"}}})
	httpServer := httptest.NewServer(server.Handler())
	defer httpServer.Close()
	endpoint := "ws" + strings.TrimPrefix(httpServer.URL, "http") + "/v1"
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	client, err := Dial(ctx, ConnectionURI{Endpoint: endpoint, Username: "alice", Password: "test-password-alice", Workspace: "foo"})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	create := func(request string) Session {
		t.Helper()
		params := map[string]any{"harness": "codex", "native_ui": true}
		if request != "" {
			params["request_id"] = request
		}
		var session Session
		if err := client.Call(ctx, "session.create", "", params, &session); err != nil {
			t.Fatal(err)
		}
		return session
	}
	first, again, other := create("launch-1"), create("launch-1"), create("launch-2")
	if first.ID == "" || again.ID != first.ID {
		t.Fatalf("repeated request made %q then %q, want one session", first.ID, again.ID)
	}
	if other.ID == first.ID {
		t.Fatal("a different request returned the first request's session")
	}
	// Requests without an identifier keep making a session each.
	if create("").ID == create("").ID {
		t.Fatal("unnamed requests shared a session")
	}
	if count := len(store.Snapshot().Sessions); count != 4 {
		t.Fatalf("sessions = %d, want 4", count)
	}
	if err := client.Call(ctx, "session.create", "", map[string]any{"harness": "codex", "request_id": strings.Repeat("r", 129)}, nil); err == nil {
		t.Fatal("oversized request_id accepted")
	}
}
