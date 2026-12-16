package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/gorilla/websocket"
)

func startFakeCodexAppServer(t *testing.T, socketPath string, initial []codexAppServerThread) (func() []string, func()) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(socketPath), 0700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	threads := append([]codexAppServerThread{}, initial...)
	archived := map[string]bool{}
	var methods []string

	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var req struct {
				ID     *int            `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if json.Unmarshal(data, &req) != nil || req.ID == nil {
				continue
			}
			mu.Lock()
			methods = append(methods, req.Method)
			var result any
			var rpcErr any
			switch req.Method {
			case "initialize":
				result = map[string]any{"userAgent": "fake-codex"}
			case "thread/loaded/list":
				var ids []string
				for _, th := range threads {
					if !archived[th.ID] && th.Status.Type != "notLoaded" {
						ids = append(ids, th.ID)
					}
				}
				result = map[string]any{"data": ids}
			case "thread/list":
				var out []codexAppServerThread
				for _, th := range threads {
					if !archived[th.ID] {
						out = append(out, th)
					}
				}
				result = map[string]any{"data": out}
			case "thread/read":
				var p struct {
					ThreadID string `json:"threadId"`
				}
				_ = json.Unmarshal(req.Params, &p)
				found := false
				for _, th := range threads {
					if th.ID == p.ThreadID && !archived[th.ID] {
						result = map[string]any{"thread": th}
						found = true
						break
					}
				}
				if !found {
					rpcErr = map[string]any{"code": -32000, "message": "not found"}
				}
			case "thread/archive":
				var p struct {
					ThreadID string `json:"threadId"`
				}
				_ = json.Unmarshal(req.Params, &p)
				archived[p.ThreadID] = true
				result = map[string]any{}
			case "thread/resume":
				var params struct {
					ThreadID string `json:"threadId"`
				}
				_ = json.Unmarshal(req.Params, &params)
				if params.ThreadID != threads[0].ID {
					rpcErr = map[string]any{"code": -32000, "message": "conversation locked"}
				} else {
					result = map[string]any{"thread": threads[0]}
				}
			case "turn/start":
				result = map[string]any{"turn": map[string]any{"id": "turn-1"}}
			default:
				result = map[string]any{}
			}
			mu.Unlock()
			resp := map[string]any{"jsonrpc": "2.0", "id": *req.ID}
			if rpcErr != nil {
				resp["error"] = rpcErr
			} else {
				resp["result"] = result
			}
			_ = conn.WriteJSON(resp)
		}
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	return func() []string {
			mu.Lock()
			defer mu.Unlock()
			return append([]string{}, methods...)
		}, func() {
			srv.Close()
			ln.Close()
		}
}

func TestCodexAppServerListReadSendStop(t *testing.T) {
	// Use a short temp directory so the AF_UNIX control socket stays under the
	// 104/108-byte sun_path limit on macOS and Linux.
	home, err := os.MkdirTemp("/tmp", "fx-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	sock := CodexAppServerSocket(filepath.Join(home, ".local/fennec/chatgpt/codex"))
	tid := "01a24213-ee9a-7791-8d53-9fa1ed530705"
	ephemeralID := "01a24213-ee9a-7791-8d53-9fa1ed530706"
	cliDupID := "01a24213-ee9a-7791-8d53-9fa1ed530707"

	th := codexAppServerThread{
		ID:        tid,
		Name:      "Inspect runtime location",
		Cwd:       filepath.Join(home, "work"),
		CreatedAt: 1700000000,
		UpdatedAt: 1700000050,
		Source:    "vscode",
		Turns: []codexAppServerTurn{{
			ID: "t1",
			Items: []codexAppServerItem{
				{Type: "userMessage", Role: "user", Text: "where are you?"},
				{Type: "agentMessage", Role: "assistant", Text: "in the cloud"},
			},
		}},
	}
	th.Status.Type = "active"
	th.Status.ActiveFlags = []string{"waitingOnApproval"}

	ephemeral := codexAppServerThread{ID: ephemeralID, Name: "temp", Ephemeral: true, Source: "vscode"}
	cliDup := codexAppServerThread{ID: cliDupID, Name: "dup", Cwd: "/root/.fen/existing", Source: "cli"}

	methods, stopServer := startFakeCodexAppServer(t, sock, []codexAppServerThread{th, ephemeral, cliDup})
	defer stopServer()

	rt := &LocalRuntime{
		Home: home,
		Query: func(context.Context, string, any) (json.RawMessage, error) {
			return json.RawMessage(`{"terminals":[{"address":"t1","state":"live","agent":"codex","cwd":"/root/.fen/existing","labels":{"fennec.session":"nut-right","fennec.agent":"codex"}}],"machines":[]}`), nil
		},
	}

	raw, err := rt.List(context.Background())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	var listing struct {
		Terminals []struct {
			Address string            `json:"address"`
			Agent   string            `json:"agent"`
			State   string            `json:"state"`
			Title   string            `json:"title"`
			Status  map[string]string `json:"status"`
			Labels  map[string]string `json:"labels"`
		} `json:"terminals"`
	}
	if err := json.Unmarshal(raw, &listing); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(listing.Terminals) != 2 {
		t.Fatalf("expected 2 terminals (1 herdr + 1 app-server), got %d: %s", len(listing.Terminals), string(raw))
	}
	appRow := listing.Terminals[1]
	wantID := "01a24213ee9a77918d539fa1ed530705"
	if !IsCodexAppServerAddress(appRow.Address) {
		t.Fatalf("expected tapp address, got %q", appRow.Address)
	}
	if appRow.Labels["fennec.session"] != wantID || appRow.Labels["fennec.agent"] != "codex" {
		t.Fatalf("unexpected labels: %+v", appRow.Labels)
	}
	if appRow.Title != "Inspect runtime location" {
		t.Fatalf("unexpected title: %q", appRow.Title)
	}
	if appRow.Status["state"] != "blocked" {
		t.Fatalf("expected blocked status, got %+v", appRow.Status)
	}

	readRaw, err := rt.Read(context.Background(), appRow.Address, wantID, false)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !json.Valid(readRaw) {
		t.Fatalf("invalid read json")
	}

	lockedID, _ := codexThreadSessionID(cliDupID)
	if _, err := rt.Send(context.Background(), codexAppServerAddress(sock, lockedID), lockedID, "continue"); err == nil {
		t.Fatal("sent input despite a rejected resume")
	}
	if calls := methods(); !slices.Contains(calls, "thread/resume") || slices.Contains(calls, "turn/start") {
		t.Fatalf("unexpected calls on locked conversation: %v", calls)
	}
	if _, err := rt.Send(context.Background(), appRow.Address, wantID, "continue"); err != nil {
		t.Fatalf("Send: %v", err)
	}

	stopped, err := rt.Stop(context.Background(), appRow.Address, wantID)
	if err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if stopped.State != "finished" {
		t.Fatalf("expected finished state, got %q", stopped.State)
	}

	rawAfter, err := rt.List(context.Background())
	if err != nil {
		t.Fatalf("List after stop: %v", err)
	}
	var after struct {
		Terminals []map[string]any `json:"terminals"`
	}
	_ = json.Unmarshal(rawAfter, &after)
	if len(after.Terminals) != 1 {
		t.Fatalf("expected archived app-server thread removed from list, got %d", len(after.Terminals))
	}
}

func TestCodexAppServerAttachArgs(t *testing.T) {
	got := codexAppServerAttachArgs("/tmp/app-server.sock", "/tmp/work", "01a24213-ee9a-7791-8d53-9fa1ed530705")
	want := []string{
		"-c", "check_for_update_on_startup=false",
		"--remote", "unix:///tmp/app-server.sock",
		"-C", "/tmp/work",
		"resume", "01a24213-ee9a-7791-8d53-9fa1ed530705",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("attach args = %q, want %q", got, want)
	}

	gotNoCwd := codexAppServerAttachArgs("/tmp/app-server.sock", "", "01a24213-ee9a-7791-8d53-9fa1ed530705")
	wantNoCwd := []string{
		"-c", "check_for_update_on_startup=false",
		"--remote", "unix:///tmp/app-server.sock",
		"resume", "01a24213-ee9a-7791-8d53-9fa1ed530705",
	}
	if !slices.Equal(gotNoCwd, wantNoCwd) {
		t.Fatalf("attach args without cwd = %q, want %q", gotNoCwd, wantNoCwd)
	}
}

func TestCodexAppServerAttachDisablesUpdateCheck(t *testing.T) {
	home, err := os.MkdirTemp("/tmp", "fxa-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })

	codexHome := filepath.Join(home, ".local/fennec/chatgpt/codex")
	sock := CodexAppServerSocket(codexHome)
	cwd := filepath.Join(home, "work")
	if err := os.MkdirAll(cwd, 0700); err != nil {
		t.Fatalf("MkdirAll cwd: %v", err)
	}
	tid := "01a24213-ee9a-7791-8d53-9fa1ed530705"
	sessionID := "01a24213ee9a77918d539fa1ed530705"

	_, stopServer := startFakeCodexAppServer(t, sock, []codexAppServerThread{{
		ID:     tid,
		Name:   "Attach test",
		Cwd:    cwd,
		Source: "vscode",
	}})
	defer stopServer()

	fakeBinDir := filepath.Join(home, ".local/fennec/agents/bin")
	if err := os.MkdirAll(fakeBinDir, 0700); err != nil {
		t.Fatalf("MkdirAll fakeBinDir: %v", err)
	}
	fakeCodex := filepath.Join(fakeBinDir, "codex")
	script := "#!/bin/sh\nprintf 'CODEX_HOME=%s\\n' \"$CODEX_HOME\"\nfor a in \"$@\"; do printf 'ARG=%s\\n' \"$a\"; done\n"
	if err := os.WriteFile(fakeCodex, []byte(script), 0700); err != nil {
		t.Fatalf("WriteFile fake codex: %v", err)
	}

	rt := &LocalRuntime{Home: home}
	address := codexAppServerAddress(sock, sessionID)
	var out, diag bytes.Buffer
	code, err := rt.Attach(context.Background(), address, sessionID, strings.NewReader(""), &out, &diag)
	if err != nil || code != 0 {
		t.Fatalf("Attach code=%d err=%v diag=%q", code, err, diag.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	wantLines := []string{
		"CODEX_HOME=" + codexHome,
		"ARG=-c",
		"ARG=check_for_update_on_startup=false",
		"ARG=--remote",
		"ARG=unix://" + sock,
		"ARG=-C",
		"ARG=" + cwd,
		"ARG=resume",
		"ARG=" + tid,
	}
	if !slices.Equal(lines, wantLines) {
		t.Fatalf("Attach invocation =\n%s\nwant:\n%s", strings.Join(lines, "\n"), strings.Join(wantLines, "\n"))
	}
	if _, err := os.Stat(filepath.Join(codexHome, "config.toml")); !os.IsNotExist(err) {
		t.Fatalf("Attach must not create or modify user config.toml, stat err=%v", err)
	}
}

func TestResolveCodexBinaryMatchesAppServerPrecedence(t *testing.T) {
	home := t.TempDir()
	agentsBin := filepath.Join(home, ".local/fennec/agents/bin/codex")
	nodeBin := filepath.Join(home, ".local/fennec/node/bin/codex")
	writeExe := func(path string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}

	fallback := filepath.Join(home, "custom/codex")
	lookup := func(name string) (string, error) {
		if name == "codex" {
			return fallback, nil
		}
		return "", os.ErrNotExist
	}

	rt := &LocalRuntime{Home: home, Lookup: lookup}
	if got, err := rt.findCodexBinary(); err != nil || got != fallback {
		t.Fatalf("fallback findCodexBinary() = %q, %v; want %q", got, err, fallback)
	}

	writeExe(agentsBin)
	if got, err := rt.findCodexBinary(); err != nil || got != agentsBin {
		t.Fatalf("managed-only findCodexBinary() = %q, %v; want %q", got, err, agentsBin)
	}
	if got, err := resolveCodexBinary(home, lookup); err != nil || got != agentsBin {
		t.Fatalf("managed-only resolveCodexBinary() = %q, %v; want %q", got, err, agentsBin)
	}

	writeExe(nodeBin)
	gotAttach, err := rt.findCodexBinary()
	if err != nil || gotAttach != nodeBin {
		t.Fatalf("both-present findCodexBinary() = %q, %v; want %q", gotAttach, err, nodeBin)
	}
	gotServer, err := resolveCodexBinary(home, lookup)
	if err != nil || gotServer != nodeBin {
		t.Fatalf("both-present resolveCodexBinary() = %q, %v; want %q", gotServer, err, nodeBin)
	}
	if gotAttach != gotServer {
		t.Fatalf("attach binary %q != app-server binary %q", gotAttach, gotServer)
	}
}
