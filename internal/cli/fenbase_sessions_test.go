package cli

import (
	"context"
	"encoding/json"
	"fennec/fenbase"
	"fennec/internal/agentservice"
	"fennec/internal/control"
	"fennec/internal/fenbaselink"
	cloudruntime "fennec/internal/runtime"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"
)

func TestBuildFenbaseListingDesktopCompatibility(t *testing.T) {
	idA := "11111111-1111-4111-8111-111111111111"
	idB := "22222222-2222-4222-8222-222222222222"
	idC := "33333333-3333-4333-8333-333333333333"
	normA := "11111111111141118111111111111111"
	normB := "22222222222242228222222222222222"
	normC := "33333333333343338333333333333333"
	created := time.Date(2026, 12, 8, 2, 0, 0, 0, time.UTC)
	active := time.Date(2026, 12, 8, 2, 5, 0, 0, time.UTC)

	status := fenbaselink.Status{Context: "demo@127.0.0.1:7443", Workspace: "demo"}
	payload1 := fenbaseSessionListPayload{
		Terminals: []cloudruntime.LocalTerminal{
			{ID: normB, Address: "tfenbase" + normB, Name: "claude", Agent: "claude", State: "live", Status: json.RawMessage(`{"state":"working"}`), Labels: map[string]string{"fennec.session": normB, "fennec.agent": "claude", "fennec.workspace": "ws-uuid"}},
			{ID: normA, Address: "tfenbase" + normA, Name: "codex", Agent: "codex", State: "live", Status: json.RawMessage(`{"state":"idle"}`), Labels: map[string]string{"fennec.session": normA, "fennec.agent": "codex", "fennec.workspace": "ws-uuid"}},
			{ID: normC, Address: "tfenbase" + normC, Name: "codex", Agent: "codex", State: "live", Status: json.RawMessage(`{"state":"idle"}`), Labels: map[string]string{"fennec.session": normC, "fennec.agent": "codex", "fennec.workspace": "ws-uuid"}},
		},
		Sessions: []agentservice.Session{
			{ID: idA, Workspace: "ws-uuid", Harness: "codex", State: "running", Created: created, LastActivity: active},
			{ID: idB, Workspace: "ws-uuid", Harness: "claude", State: "running", Created: created},
			{ID: idC, Workspace: "ws-uuid", Harness: "codex", State: "archived", Created: created},
		},
	}
	payload2 := fenbaseSessionListPayload{
		Terminals: []cloudruntime.LocalTerminal{payload1.Terminals[2], payload1.Terminals[0], payload1.Terminals[1]},
		Sessions:  payload1.Sessions,
	}

	listing1, stamp1 := buildFenbaseListing(status, payload1)
	listing2, stamp2 := buildFenbaseListing(status, payload2)
	if !reflect.DeepEqual(listing1, listing2) {
		t.Fatalf("listing changed with input order: %+v vs %+v", listing1, listing2)
	}
	if stamp1 != stamp2 {
		t.Fatalf("listing stamp changed with input order: %s vs %s", stamp1, stamp2)
	}
	if listing1["loaded"] != true || listing1["runtime_id"] != "fenbase:demo@127.0.0.1:7443" {
		t.Fatalf("unexpected listing header: %+v", listing1)
	}
	terminals := listing1["terminals"].([]map[string]any)
	if len(terminals) != 3 {
		t.Fatalf("expected 3 terminals, got %d", len(terminals))
	}
	first := terminals[0]
	labels := first["labels"].(map[string]string)
	if labels["fennec.session"] != normA || labels["fennec.agent"] != "codex" || labels["fennec.source"] != "fenbase" {
		t.Fatalf("unexpected labels: %+v", labels)
	}
	if labels["fennec.workspace"] != "" || labels["fennec.project"] != "" {
		t.Fatalf("fenbase session must omit project/workspace labels so Desktop lists it under Sessions: %+v", labels)
	}
	if first["status"].(map[string]string)["app"] != "codex" || first["status_ms"].(int64) != active.UnixMilli() {
		t.Fatalf("unexpected status/timestamps: %+v", first)
	}
	if terminals[1]["status"].(map[string]string)["state"] != "working" {
		t.Fatalf("working status lost: %+v", terminals[1])
	}
	if terminals[2]["state"] != "exited" {
		t.Fatalf("archived session should be marked exited: %+v", terminals[2])
	}
}

func TestFenbaseControlNoContextFallsBack(t *testing.T) {
	home := t.TempDir()
	t.Setenv(fenbaselink.EnvConfig, "")
	t.Setenv(fenbaselink.EnvURI, "")
	t.Setenv(fenbaselink.EnvContext, "")

	h := &fenbaseControl{home: home, ctx: context.Background(), enabled: func() bool { return true }, changed: make(chan struct{})}
	if h.active() {
		t.Fatal("active without a context")
	}
	if _, handled, err := h.handleSession(context.Background(), "list", nil); handled || err != nil {
		t.Fatalf("handleSession = %v, %v", handled, err)
	}
	if _, handled, err := h.waitSessions(context.Background(), json.RawMessage(`{}`)); handled || err != nil {
		t.Fatalf("waitSessions = %v, %v", handled, err)
	}
	if _, handled, err := h.startSession(context.Background(), json.RawMessage(`{"agent":"codex"}`)); handled || err != nil {
		t.Fatalf("startSession = %v, %v", handled, err)
	}
}

func TestFenbaseControlSessionsRoundTrip(t *testing.T) {
	home := t.TempDir()
	t.Setenv(fenbaselink.EnvConfig, "")
	t.Setenv(fenbaselink.EnvURI, "")
	t.Setenv(fenbaselink.EnvContext, "")

	store, err := fenbase.OpenStore(filepath.Join(t.TempDir(), "store"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.AddUser("alice", "fenbase-test-password", true); err != nil {
		t.Fatal(err)
	}
	var user fenbase.User
	for _, candidate := range store.Snapshot().Users {
		if candidate.Name == "alice" {
			user = candidate
			break
		}
	}
	ws, err := store.CreateWorkspace(user, "demo")
	if err != nil {
		t.Fatal(err)
	}
	server := fenbase.NewServer(store, fenbase.Config{
		InsecureLoopback: true,
		HBA:              []fenbase.HBARule{{CIDR: "127.0.0.1/32", User: "*", Workspace: "*", Method: "scram-sha-256"}},
	})
	httpServer := httptest.NewServer(server.Handler())
	defer httpServer.Close()
	defer server.Close()

	parsed, err := url.Parse(httpServer.URL)
	if err != nil {
		t.Fatal(err)
	}
	uri := "fennec://alice:fenbase-test-password@" + parsed.Host + "/" + ws.Name
	if _, err := fenbaselink.Login(home, uri, "local-demo", true, "manual"); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := &fenbaseControl{home: home, ctx: ctx, enabled: func() bool { return true }, changed: make(chan struct{})}
	h.reload()
	defer h.replace(nil, "")

	// Fenbase provider failures must use the same visible fault as the
	// resident Providers flow, rather than the generic control fallback.
	_, providerErr := h.call(ctx, json.RawMessage(`{"op":"magpie.providers","params":{"method":"GET","path":"/api/signin/export"}}`))
	var providerFailure *control.Fault
	if !asControlFault(providerErr, &providerFailure) || providerFailure.Code != "provider_failed" || providerFailure.Message != "unsupported provider operation" {
		t.Fatalf("provider fault: %v", providerErr)
	}

	// Without explicit backend:"fenbase", Fenbase handlers return handled=false
	// so normal sessions stay on the legacy Runta backend.
	if _, handled, err := h.handleSession(ctx, "list", json.RawMessage(`{}`)); handled || err != nil {
		t.Fatalf("implicit list = handled:%v err:%v, want fallback", handled, err)
	}
	if _, handled, err := h.waitSessions(ctx, json.RawMessage(`{"since":"","wait_ms":1000}`)); handled || err != nil {
		t.Fatalf("implicit wait = handled:%v err:%v, want fallback", handled, err)
	}
	if _, handled, err := h.startSession(ctx, json.RawMessage(`{"agent":"shell"}`)); handled || err != nil {
		t.Fatalf("implicit shell start = handled:%v err:%v, want fallback", handled, err)
	}

	// Explicit experimental start forwards shell/model/project to session.create
	// and never silently drops them: shell is not supported yet, a model is
	// kept on the session (this server cannot launch it), and a project the
	// workspace's board does not have is refused (FEN-1341).
	for _, c := range []struct{ raw, code string }{
		{`{"backend":"fenbase","agent":"shell"}`, "not_supported"},
		{`{"backend":"fenbase","agent":"codex","model":"gpt-5"}`, "request_failed"},
		{`{"backend":"fenbase","agent":"codex","project":"proj-1"}`, "not_found"},
	} {
		_, handled, err := h.startSession(ctx, json.RawMessage(c.raw))
		if !handled || err == nil {
			t.Fatalf("startSession(%s) = handled:%v err:%v", c.raw, handled, err)
		}
		var fault *control.Fault
		if !asControlFault(err, &fault) || fault.Code != c.code {
			t.Fatalf("startSession(%s) = %#v, want %s fault", c.raw, err, c.code)
		}
	}

	// FEN-1388: the model start created its session and then failed to
	// launch it; a failed launch removes its session.
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		var left fenbaseSessionListPayload
		if err := h.current().Call(ctx, "sessions.list", "", nil, &left); err != nil {
			t.Fatal(err)
		}
		if len(left.Sessions) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("failed start left sessions behind: %+v", left.Sessions)
		}
	}

	// Create a session directly on Fenbase and list it via explicit handleSession + waitSessions.
	var created agentservice.Session
	if err := h.current().Call(ctx, "session.create", "", map[string]string{"harness": "codex"}, &created); err != nil {
		t.Fatal(err)
	}
	res, handled, err := h.handleSession(ctx, "list", json.RawMessage(`{"backend":"fenbase"}`))
	if !handled || err != nil {
		t.Fatalf("list = handled:%v err:%v", handled, err)
	}
	listing := res.(map[string]any)
	terminals := listing["terminals"].([]map[string]any)
	if len(terminals) != 1 || !slices.ContainsFunc(terminals, func(terminal map[string]any) bool {
		return terminal["id"] == normalizeFenbaseSessionID(created.ID)
	}) {
		t.Fatalf("unexpected terminals: %+v", terminals)
	}

	waited, handled, err := h.waitSessions(ctx, json.RawMessage(`{"backend":"fenbase","since":"","wait_ms":1000}`))
	if !handled || err != nil {
		t.Fatalf("waitSessions = handled:%v err:%v", handled, err)
	}
	if waited.(map[string]any)["stamp"] == "" {
		t.Fatal("waitSessions did not return stamp")
	}

	// Reading answers in the session view's shape (terminal state and screen
	// text), not as a page of raw events.
	read, handled, err := h.handleSession(ctx, "read", json.RawMessage(`{"backend":"fenbase","session_id":"`+normalizeFenbaseSessionID(created.ID)+`"}`))
	if !handled || err != nil {
		t.Fatalf("read = handled:%v err:%v", handled, err)
	}
	view := read.(map[string]any)
	if terminal := view["terminal"].(map[string]any); terminal["state"] != "live" || terminal["agent"] != "codex" {
		t.Fatalf("read terminal = %+v", terminal)
	}
	if screen := view["screen"].(map[string]any); screen["text"] != "" || screen["complete"] != true {
		t.Fatalf("read screen = %+v", screen)
	}

	// Stopping via handleSession succeeds (bound by session ownership even without backend:"fenbase").
	if _, handled, err := h.handleSession(ctx, "stop", json.RawMessage(`{"session_id":"`+normalizeFenbaseSessionID(created.ID)+`"}`)); !handled || err != nil {
		t.Fatalf("stop = handled:%v err:%v", handled, err)
	}

	// Logging out of Fenbase disconnects it: implicit requests fall back, while
	// explicit backend:"fenbase" returns fenbase_not_connected (never crossing to Runta).
	if err := fenbaselink.Delete(home, "local-demo"); err != nil {
		t.Fatal(err)
	}
	if _, handled, err := h.handleSession(ctx, "list", json.RawMessage(`{}`)); handled || err != nil {
		t.Fatalf("after logout implicit list: handled:%v err:%v", handled, err)
	}
	var fault *control.Fault
	if _, handled, err := h.handleSession(ctx, "list", json.RawMessage(`{"backend":"fenbase"}`)); !handled || !asControlFault(err, &fault) || fault.Code != "fenbase_not_connected" {
		t.Fatalf("after logout explicit list: handled:%v err:%v, want fenbase_not_connected", handled, err)
	}
}

func asControlFault(err error, target **control.Fault) bool {
	fault, ok := err.(*control.Fault)
	if ok {
		*target = fault
	}
	return ok
}

func TestFenbaseListingPreservesSharedRowMetadata(t *testing.T) {
	parent := "tfenbaseparent-session"
	listing, _ := buildFenbaseListing(fenbaselink.Status{Context: "test"}, fenbaseSessionListPayload{
		Terminals: []cloudruntime.LocalTerminal{{
			ID: "child-session", Agent: "codex", State: "live", Title: "Fix the parser", Parent: &parent,
			Status: json.RawMessage(`{"state":"blocked"}`),
			Labels: map[string]string{"fennec.background": "true"},
		}},
	})
	row := listing["terminals"].([]map[string]any)[0]
	if row["title"] != "Fix the parser" || row["parent"] != parent || row["status"].(map[string]string)["state"] != "blocked" || row["labels"].(map[string]string)["fennec.background"] != "true" {
		t.Fatalf("shared row metadata lost: %#v", row)
	}
}
