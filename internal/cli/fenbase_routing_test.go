package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fennec/fenbase"
	"fennec/internal/account"
	"fennec/internal/agentservice"
	"fennec/internal/audit"
	"fennec/internal/control"
	"fennec/internal/controlplane"
	"fennec/internal/fenbaselink"
	"io"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type testFenbaseFixture struct {
	server     *fenbase.Server
	httpServer *httptest.Server
	store      *fenbase.Store
	uri        string
}

func startTestFenbaseServer(t *testing.T, workspace string) *testFenbaseFixture {
	t.Helper()
	store, err := fenbase.OpenStore(filepath.Join(t.TempDir(), "store"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddUser("alice", "fenbase-test-password", true); err != nil {
		store.Close()
		t.Fatal(err)
	}
	var user fenbase.User
	for _, candidate := range store.Snapshot().Users {
		if candidate.Name == "alice" {
			user = candidate
			break
		}
	}
	ws, err := store.CreateWorkspace(user, workspace)
	if err != nil {
		store.Close()
		t.Fatal(err)
	}
	server := fenbase.NewServer(store, fenbase.Config{
		InsecureLoopback: true,
		HBA:              []fenbase.HBARule{{CIDR: "127.0.0.1/32", User: "*", Workspace: "*", Method: "scram-sha-256"}},
	})
	httpServer := httptest.NewServer(server.Handler())
	parsed, err := url.Parse(httpServer.URL)
	if err != nil {
		httpServer.Close()
		server.Close()
		store.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		httpServer.Close()
		server.Close()
		store.Close()
	})
	return &testFenbaseFixture{
		server:     server,
		httpServer: httpServer,
		store:      store,
		uri:        "fennec://alice:fenbase-test-password@" + parsed.Host + "/" + ws.Name,
	}
}

func TestFenbaseRoutingDefaultLegacyEvenWhenEnabledAndConnected(t *testing.T) {
	home := t.TempDir()
	t.Setenv(fenbaselink.EnvConfig, "")
	t.Setenv(fenbaselink.EnvURI, "")
	t.Setenv(fenbaselink.EnvContext, "")

	fbSrv := startTestFenbaseServer(t, "demo")
	if _, err := fenbaselink.Login(home, fbSrv.uri, "ctx-a", true, "manual"); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	settings := newDesktopSettingsWithMagpie(home, func() bool { return false })
	manager := account.New(ctx, account.FileCredentials{Path: filepath.Join(home, "creds")}, "")
	services := newDaemonServices(home, manager)
	controller := registerControlApplication(ctx, services, "/bin/true", settings, audit.NewStore(home))
	handlers := controller.Handlers()

	// Enable Fenbase and confirm it is connected to ctx-a.
	if _, err := handlers["settings.set"](ctx, json.RawMessage(`{"fenbase":true}`)); err != nil {
		t.Fatalf("enable fenbase: %v", err)
	}
	if _, err := handlers["fenbase.status"](ctx, json.RawMessage(`{}`)); err != nil {
		t.Fatalf("fenbase.status: %v", err)
	}

	// Normal sessions.* (no backend:"fenbase" and no fenbase: runtime_id) MUST
	// still go to the legacy Runta backend, even when Fenbase is enabled & connected.
	var fault *control.Fault
	for _, tc := range []struct {
		method   string
		params   string
		wantCode string
	}{
		{"sessions.list", `{}`, "login_required"},
		{"sessions.refresh", `{}`, "login_required"},
		{"sessions.read", `{"session_id":"calm-fox"}`, "login_required"},
		{"sessions.send", `{"session_id":"calm-fox","text":"hi"}`, "login_required"},
		{"sessions.stop", `{"session_id":"calm-fox"}`, "login_required"},
		{"sessions.resume", `{"session_id":"calm-fox"}`, "login_required"},
		{"sessions.wait", `{"wait_ms":10}`, "not_ready"},
		{"sessions.start", `{"agent":"shell"}`, "launch_failed"},
	} {
		if _, err := handlers[tc.method](ctx, json.RawMessage(tc.params)); !errors.As(err, &fault) || fault.Code != tc.wantCode {
			t.Fatalf("%s(%s) = %v, want legacy fault %q", tc.method, tc.params, err, tc.wantCode)
		}
	}

	// Explicit experimental backend:"fenbase" works for sessions.list.
	got, err := handlers["sessions.list"](ctx, json.RawMessage(`{"backend":"fenbase"}`))
	if err != nil {
		t.Fatalf("explicit fenbase sessions.list failed: %v", err)
	}
	listing := got.(map[string]any)
	if listing["runtime_id"] != "fenbase:ctx-a" || listing["source"] != "fenbase" {
		t.Fatalf("unexpected fenbase listing: %+v", listing)
	}
}

func TestFenbaseSessionBindingAcrossContextSwitchAndDisable(t *testing.T) {
	home := t.TempDir()
	t.Setenv(fenbaselink.EnvConfig, "")
	t.Setenv(fenbaselink.EnvURI, "")
	t.Setenv(fenbaselink.EnvContext, "")

	srvA := startTestFenbaseServer(t, "ws-a")
	srvB := startTestFenbaseServer(t, "ws-b")
	if _, err := fenbaselink.Login(home, srvA.uri, "ctx-a", true, "manual"); err != nil {
		t.Fatal(err)
	}
	if _, err := fenbaselink.Login(home, srvB.uri, "ctx-b", true, "manual"); err != nil {
		t.Fatal(err)
	}
	if err := fenbaselink.Use(home, "ctx-a"); err != nil {
		t.Fatal(err)
	}

	cfgBefore, err := os.ReadFile(fenbaselink.ConfigPath(home))
	if err != nil {
		t.Fatal(err)
	}
	credBefore, err := os.ReadFile(fenbaselink.CredentialsPath(home))
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	settings := newDesktopSettingsWithMagpie(home, func() bool { return false })
	credsPath := filepath.Join(home, "creds")
	if err := os.WriteFile(credsPath, []byte(`{"token":"private-runta-token"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	manager := account.New(ctx, account.FileCredentials{Path: credsPath}, "")
	if err := manager.Restore(ctx); err != nil {
		t.Fatal(err)
	}
	services := newDaemonServices(home, manager)
	controller := registerControlApplication(ctx, services, "/bin/true", settings, audit.NewStore(home))

	var runtaMu sync.Mutex
	var runtaCalls []string
	controller.Session = func(_ context.Context, _ account.Principal, runtimeID, operation string, params controlplane.SessionParams) (any, error) {
		runtaMu.Lock()
		runtaCalls = append(runtaCalls, operation+":"+params.SessionID+":"+runtimeID)
		runtaMu.Unlock()
		return map[string]any{"backend": "runta", "op": operation, "session_id": params.SessionID}, nil
	}
	controller.Prepare = func(context.Context, account.Principal, io.Writer) error { return nil }
	handlers := controller.Handlers()

	// Enable Fenbase and create a session on ctx-a.
	if _, err := handlers["settings.set"](ctx, json.RawMessage(`{"fenbase":true}`)); err != nil {
		t.Fatal(err)
	}
	fb := services.activeFenbase()
	if fb == nil {
		t.Fatal("expected active fenbase after enable")
	}
	var created agentservice.Session
	if err := fb.current().Call(ctx, "session.create", "", map[string]string{"harness": "codex"}, &created); err != nil {
		t.Fatal(err)
	}
	normID := normalizeFenbaseSessionID(created.ID)

	// List Fenbase sessions explicitly to populate cache and ownership binding.
	listRes, err := handlers["sessions.list"](ctx, json.RawMessage(`{"backend":"fenbase"}`))
	if err != nil {
		t.Fatalf("fenbase list: %v", err)
	}
	if listRes.(map[string]any)["runtime_id"] != "fenbase:ctx-a" {
		t.Fatalf("unexpected runtime_id: %+v", listRes)
	}
	if cached, _, cachedRuntime := fb.cachedSessionListing(); cached == nil || cachedRuntime != "fenbase:ctx-a" {
		t.Fatalf("expected cached listing for fenbase:ctx-a, got %v %q", cached != nil, cachedRuntime)
	}

	// Reading S1 bound to ctx-a succeeds on Fenbase without hitting Runta.
	if _, err := handlers["sessions.read"](ctx, json.RawMessage(`{"session_id":"`+normID+`","expected_runtime_id":"fenbase:ctx-a"}`)); err != nil {
		t.Fatalf("fenbase read on ctx-a failed: %v", err)
	}

	// Switch context from ctx-a to ctx-b: cache must clear, and S1 must be rejected
	// with runtime_mismatch (never routed to ctx-b or Runta).
	if _, err := handlers["fenbase.use"](ctx, json.RawMessage(`{"name":"ctx-b"}`)); err != nil {
		t.Fatalf("fenbase.use ctx-b: %v", err)
	}
	if cached, _, _ := fb.cachedSessionListing(); cached != nil {
		t.Fatal("expected Fenbase session list cache cleared after context switch")
	}
	var fault *control.Fault
	for _, tc := range []struct {
		method string
		params string
	}{
		{"sessions.read", `{"session_id":"` + normID + `","expected_runtime_id":"fenbase:ctx-a"}`},
		{"sessions.send", `{"session_id":"` + normID + `","expected_runtime_id":"fenbase:ctx-a","text":"hello"}`},
		{"sessions.stop", `{"session_id":"` + normID + `","expected_runtime_id":"fenbase:ctx-a"}`},
		// Even without expected_runtime_id, ownership remembers S1 belongs to ctx-a.
		{"sessions.stop", `{"session_id":"` + normID + `"}`},
		{"sessions.send", `{"session_id":"` + normID + `","text":"hello"}`},
	} {
		if _, err := handlers[tc.method](ctx, json.RawMessage(tc.params)); !errors.As(err, &fault) || fault.Code != "runtime_mismatch" {
			t.Fatalf("%s(%s) after context switch = %v, want runtime_mismatch", tc.method, tc.params, err)
		}
	}

	// Switch back to ctx-a, refresh cache, then turn the Fenbase switch OFF.
	if _, err := handlers["fenbase.use"](ctx, json.RawMessage(`{"name":"ctx-a"}`)); err != nil {
		t.Fatalf("fenbase.use ctx-a: %v", err)
	}
	if _, err := handlers["sessions.list"](ctx, json.RawMessage(`{"backend":"fenbase"}`)); err != nil {
		t.Fatalf("fenbase list ctx-a: %v", err)
	}
	if _, err := handlers["settings.set"](ctx, json.RawMessage(`{"fenbase":false}`)); err != nil {
		t.Fatalf("disable fenbase: %v", err)
	}

	// Cache must be cleared and link disconnected.
	if cached, _, _ := fb.cachedSessionListing(); cached != nil {
		t.Fatal("expected Fenbase session list cache cleared on disable")
	}
	if fb.current() != nil {
		t.Fatal("expected Fenbase link disconnected on disable")
	}

	// After disabling, operations on S1 (with or without expected_runtime_id) must
	// fail with fenbase_disabled (Retryable:false on send) and NEVER cross over to Runta.
	for _, tc := range []struct {
		method string
		params string
	}{
		{"sessions.read", `{"session_id":"` + normID + `","expected_runtime_id":"fenbase:ctx-a"}`},
		{"sessions.send", `{"session_id":"` + normID + `","expected_runtime_id":"fenbase:ctx-a","text":"no-replay"}`},
		{"sessions.stop", `{"session_id":"` + normID + `","expected_runtime_id":"fenbase:ctx-a"}`},
		{"sessions.send", `{"session_id":"` + normID + `","text":"no-replay"}`},
		{"sessions.stop", `{"session_id":"` + normID + `"}`},
		{"sessions.resume", `{"session_id":"` + normID + `"}`},
	} {
		_, err := handlers[tc.method](ctx, json.RawMessage(tc.params))
		if !errors.As(err, &fault) || fault.Code != "fenbase_disabled" {
			t.Fatalf("%s(%s) after disable = %v, want fenbase_disabled", tc.method, tc.params, err)
		}
		if tc.method == "sessions.send" && fault.Retryable {
			t.Fatalf("sessions.send after disable must not be retryable: %+v", fault)
		}
	}
	runtaMu.Lock()
	gotRunta := append([]string(nil), runtaCalls...)
	runtaMu.Unlock()
	if len(gotRunta) != 0 {
		t.Fatalf("Fenbase session operations crossed over to Runta: %v", gotRunta)
	}

	// Credentials and config files must be preserved intact, and remote session S1
	// on srvA must NOT have been stopped when disabling Fenbase.
	cfgAfter, err := os.ReadFile(fenbaselink.ConfigPath(home))
	if err != nil || !bytes.Equal(cfgBefore, cfgAfter) {
		t.Fatalf("config file changed on disable: err=%v", err)
	}
	credAfter, err := os.ReadFile(fenbaselink.CredentialsPath(home))
	if err != nil || !bytes.Equal(credBefore, credAfter) {
		t.Fatalf("credentials file changed on disable: err=%v", err)
	}
	remoteSession, exists := srvA.store.Snapshot().Sessions[created.ID]
	if !exists || remoteSession.State == "stopped" {
		t.Fatalf("remote Fenbase session was deleted or stopped on disable: exists=%v state=%q", exists, remoteSession.State)
	}
}

func TestFenbaseWaitCancelledImmediatelyOnDisable(t *testing.T) {
	home := t.TempDir()
	t.Setenv(fenbaselink.EnvConfig, "")
	t.Setenv(fenbaselink.EnvURI, "")
	t.Setenv(fenbaselink.EnvContext, "")

	fbSrv := startTestFenbaseServer(t, "demo")
	if _, err := fenbaselink.Login(home, fbSrv.uri, "ctx-a", true, "manual"); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	settings := newDesktopSettingsWithMagpie(home, func() bool { return false })
	manager := account.New(ctx, account.FileCredentials{Path: filepath.Join(home, "creds")}, "")
	services := newDaemonServices(home, manager)
	controller := registerControlApplication(ctx, services, "/bin/true", settings, audit.NewStore(home))
	handlers := controller.Handlers()

	if _, err := handlers["settings.set"](ctx, json.RawMessage(`{"fenbase":true}`)); err != nil {
		t.Fatal(err)
	}
	initial, err := handlers["sessions.wait"](ctx, json.RawMessage(`{"backend":"fenbase","since":"","wait_ms":1000}`))
	if err != nil {
		t.Fatalf("initial fenbase wait: %v", err)
	}
	stamp, _ := initial.(map[string]any)["stamp"].(string)
	if stamp == "" {
		t.Fatal("initial fenbase wait returned empty stamp")
	}

	done := make(chan error, 1)
	started := time.Now()
	go func() {
		_, waitErr := handlers["sessions.wait"](ctx, json.RawMessage(`{"backend":"fenbase","since":"`+stamp+`","wait_ms":15000}`))
		done <- waitErr
	}()

	time.Sleep(80 * time.Millisecond)
	if _, err := handlers["settings.set"](ctx, json.RawMessage(`{"fenbase":false}`)); err != nil {
		t.Fatalf("disable fenbase during wait: %v", err)
	}

	select {
	case err := <-done:
		elapsed := time.Since(started)
		var fault *control.Fault
		if !errors.As(err, &fault) || fault.Code != "fenbase_disabled" {
			t.Fatalf("in-flight sessions.wait returned %v, want fenbase_disabled", err)
		}
		if elapsed > 3*time.Second {
			t.Fatalf("in-flight sessions.wait took %v to cancel on disable", elapsed)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("in-flight sessions.wait did not cancel when Fenbase was disabled")
	}
}

func TestFenbaseStartForwardsShellModelProjectToSessionCreate(t *testing.T) {
	// Against the real Fenbase server, verify shell, model, and project are
	// never silently dropped: shell reaches session.create and returns the
	// server's explicit not_supported error (never hardcoded-rejected
	// client-side), a model is kept on the session, and an unknown project is
	// refused.
	home := t.TempDir()
	t.Setenv(fenbaselink.EnvConfig, "")
	t.Setenv(fenbaselink.EnvURI, "")
	t.Setenv(fenbaselink.EnvContext, "")

	fbSrv := startTestFenbaseServer(t, "demo")
	if _, err := fenbaselink.Login(home, fbSrv.uri, "ctx-a", true, "manual"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := &fenbaseControl{home: home, ctx: ctx, enabled: func() bool { return true }, changed: make(chan struct{})}
	h.ensureRunContext()
	h.reload()
	defer h.disableAndDisconnect()

	for _, tc := range []struct {
		name     string
		payload  string
		wantCode string
		wantMsg  string
	}{
		{"shell", `{"backend":"fenbase","agent":"shell"}`, "not_supported", "shell"},
		// FEN-1341: the server takes a session's own model, so the start gets
		// as far as launching (this server has no launch profile).
		{"model", `{"backend":"fenbase","agent":"codex","model":"gpt-5"}`, "request_failed", "launch profile"},
		// FEN-1341: a project is resolved on the workspace's board; this
		// workspace has none.
		{"project", `{"backend":"fenbase","agent":"codex","project":"proj-1"}`, "not_found", "project"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, handled, err := h.startSession(ctx, json.RawMessage(tc.payload))
			var fault *control.Fault
			if !handled || !errors.As(err, &fault) || fault.Code != tc.wantCode {
				t.Fatalf("startSession(%s) = handled:%v err:%#v, want %s", tc.name, handled, err, tc.wantCode)
			}
			if !strings.Contains(strings.ToLower(fault.Message), tc.wantMsg) {
				t.Fatalf("startSession(%s) message = %q, want mention of %q", tc.name, fault.Message, tc.wantMsg)
			}
		})
	}
	// FEN-1388: the model start got as far as creating its session before
	// the launch failed. A failed launch removes the session it created, so
	// nothing is left in the list.
	deadline := time.Now().Add(10 * time.Second)
	for {
		var listing fenbaseSessionListPayload
		if err := h.current().Call(ctx, "sessions.list", "", nil, &listing); err != nil {
			t.Fatal(err)
		}
		if len(listing.Sessions) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("sessions after the failed starts = %+v, want none", listing.Sessions)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// FEN-1388: a launch is named by its request identifier. However often the
// same request reaches the daemon, it is carried out once and every caller
// gets that one result; a failed launch can be tried again.
func TestFenbaseLaunchOnceRunsARequestOnce(t *testing.T) {
	h := &fenbaseControl{}
	ctx := context.Background()
	release := make(chan struct{})
	var mu sync.Mutex
	runs := 0
	start := func() (any, error) {
		mu.Lock()
		runs++
		mu.Unlock()
		<-release
		return "session-1", nil
	}
	results := make(chan any, 3)
	for range 3 {
		go func() {
			value, err := h.launchOnce(ctx, "request-1", start)
			if err != nil {
				results <- err
				return
			}
			results <- value
		}()
	}
	time.Sleep(100 * time.Millisecond)
	close(release)
	for range 3 {
		if value := <-results; value != "session-1" {
			t.Fatalf("launchOnce = %v, want session-1", value)
		}
	}
	// A repeat after the launch finished still gets the same session.
	if value, err := h.launchOnce(ctx, "request-1", start); err != nil || value != "session-1" {
		t.Fatalf("repeated launchOnce = %v, %v", value, err)
	}
	if runs != 1 {
		t.Fatalf("the launch ran %d times, want 1", runs)
	}
	failures := 0
	fail := func() (any, error) { failures++; return nil, errors.New("no") }
	for range 2 {
		if _, err := h.launchOnce(ctx, "request-2", fail); err == nil {
			t.Fatal("failed launch reported success")
		}
	}
	if failures != 2 {
		t.Fatalf("a failed launch was retried %d times, want 2", failures)
	}
}

// FEN-1380: the selected service is one daemon-held choice. While a Fenbase
// context is selected, a sessions.wait that names no backend reports it and
// settings carry it; selecting Fennec restores the legacy answers.
func TestFenbaseSelectedServiceIsSharedByDefaultWait(t *testing.T) {
	home := t.TempDir()
	t.Setenv(fenbaselink.EnvConfig, "")
	t.Setenv(fenbaselink.EnvURI, "")
	t.Setenv(fenbaselink.EnvContext, "")

	fbSrv := startTestFenbaseServer(t, "demo")
	if _, err := fenbaselink.Login(home, fbSrv.uri, "ctx-a", true, "manual"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	settings := newDesktopSettingsWithMagpie(home, func() bool { return false })
	manager := account.New(ctx, account.FileCredentials{Path: filepath.Join(home, "creds")}, "")
	services := newDaemonServices(home, manager)
	controller := registerControlApplication(ctx, services, "/bin/true", settings, audit.NewStore(home))
	handlers := controller.Handlers()
	if _, err := handlers["settings.set"](ctx, json.RawMessage(`{"fenbase":true}`)); err != nil {
		t.Fatalf("enable fenbase: %v", err)
	}
	service := func() any {
		t.Helper()
		value, err := handlers["settings.get"](ctx, json.RawMessage(`{}`))
		if err != nil {
			t.Fatalf("settings.get: %v", err)
		}
		return value.(map[string]any)["fenbase_service"]
	}
	var fault *control.Fault
	if _, err := handlers["sessions.wait"](ctx, json.RawMessage(`{"wait_ms":10}`)); !errors.As(err, &fault) || fault.Code != "not_ready" {
		t.Fatalf("sessions.wait before selecting = %v, want legacy not_ready", err)
	}
	if got := service(); got != nil {
		t.Fatalf("fenbase_service before selecting = %v", got)
	}
	if _, err := handlers["fenbase.select"](ctx, json.RawMessage(`{"name":"ctx-a"}`)); err != nil {
		t.Fatalf("fenbase.select ctx-a: %v", err)
	}
	waited, err := handlers["sessions.wait"](ctx, json.RawMessage(`{"wait_ms":10}`))
	if err != nil {
		t.Fatalf("sessions.wait with Fenbase selected: %v", err)
	}
	if reply, ok := waited.(map[string]any); !ok || reply["service"] != "fenbase:ctx-a" {
		t.Fatalf("sessions.wait with Fenbase selected = %+v", waited)
	}
	if got := service(); got != "ctx-a" {
		t.Fatalf("fenbase_service = %v", got)
	}
	if _, err := handlers["fenbase.select"](ctx, json.RawMessage(`{"name":""}`)); err != nil {
		t.Fatalf("fenbase.select Fennec: %v", err)
	}
	if _, err := handlers["sessions.wait"](ctx, json.RawMessage(`{"wait_ms":10}`)); !errors.As(err, &fault) || fault.Code != "not_ready" {
		t.Fatalf("sessions.wait after selecting Fennec = %v, want legacy not_ready", err)
	}
	if _, err := handlers["sessions.wait"](ctx, json.RawMessage(`{"backend":"fenbase","service":true,"since":"","wait_ms":10}`)); !errors.As(err, &fault) || fault.Code != "service_changed" {
		t.Fatalf("following wait after selecting Fennec = %v, want service_changed", err)
	}
	if got := service(); got != nil {
		t.Fatalf("fenbase_service after selecting Fennec = %v", got)
	}
}
