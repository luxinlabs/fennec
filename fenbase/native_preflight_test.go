package fenbase

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// nativeAppServer answers every request on a Unix WebSocket the way an
// app-server would, announcing something of its own after thread/resume.
func nativeAppServer(t *testing.T) (string, func() []string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "a.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	seen := make(chan string, 64)
	server := &http.Server{Handler: http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		conn, err := (&websocket.Upgrader{}).Upgrade(writer, request, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var message struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			json.Unmarshal(data, &message)
			seen <- string(data)
			if len(message.ID) == 0 {
				continue
			}
			conn.WriteJSON(map[string]any{"id": message.ID, "result": map[string]string{"answered": message.Method}})
			if message.Method == "thread/resume" {
				conn.WriteJSON(map[string]any{"method": "thread/goal/cleared", "params": map[string]string{"token": "secret-value"}})
			}
		}
	})}
	go server.Serve(listener)
	t.Cleanup(func() { server.Close() })
	return path, func() []string {
		lines := []string{}
		for {
			select {
			case line := <-seen:
				lines = append(lines, line)
			case <-time.After(50 * time.Millisecond):
				return lines
			}
		}
	}
}

// FEN-1395: the startup a native UI is predicted to make runs on the server,
// under the same rules as live requests, and stops at the first request that
// would act on the thread.
func TestNativePreflightRunsStartupUnderLiveRules(t *testing.T) {
	_, server, session, _ := recoveryFixture(t)
	path, seen := nativeAppServer(t)
	stream, err := dialNativeSocket(path, 0, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	host, _ := codexHost(t, server, session, server.Store.Snapshot().Users[session.Owner].Epoch)
	host.remote = "thread-a"
	attachment := &nativeAttachment{stream: stream, host: host, done: make(chan struct{})}
	requests := []json.RawMessage{
		json.RawMessage(`{"id":"p0","method":"initialize","params":{"clientInfo":{"name":"codex-tui"}}}`),
		json.RawMessage(`{"method":"initialized"}`),
		json.RawMessage(`{"id":"p2","method":"thread/list","params":{}}`),
		json.RawMessage(`{"id":"p3","method":"thread/resume","params":{"threadId":"` + NativeThreadPlaceholder + `","cwd":"/Users/owner","model":"local-default"}}`),
		json.RawMessage(`{"id":"p3b","method":"thread/turns/list","params":{"threadId":"` + NativeThreadPlaceholder + `"}}`),
		json.RawMessage(`{"id":"p4","method":"turn/start","params":{"threadId":"` + NativeThreadPlaceholder + `","input":[]}}`),
		json.RawMessage(`{"id":"p5","method":"model/list","params":{}}`),
	}
	replay, done, timings, err := attachment.preflight(requests, "thread-a")
	if err != nil {
		t.Fatal(err)
	}
	if done != 5 {
		t.Fatalf("handled %d requests, want the five before turn/start", done)
	}
	if len(timings) != 3 {
		t.Fatalf("timings = %v", timings)
	}
	written := strings.Join(seen(), "\n")
	if strings.Contains(written, "turn/start") || strings.Contains(written, "model/list") || strings.Contains(written, "thread/list") {
		t.Fatalf("preflight ran a request it must not: %s", written)
	}
	if strings.Contains(written, "/Users/owner") || strings.Contains(written, "local-default") || !strings.Contains(written, `"threadId":"thread-a"`) {
		t.Fatalf("resume was not confined to the server's thread and policy: %s", written)
	}
	if len(replay) != 5 {
		t.Fatalf("replay = %s", replay)
	}
	if !strings.Contains(string(replay[0]), `"p0"`) || !strings.Contains(string(replay[1]), `"p2"`) || !strings.Contains(string(replay[1]), "not available") {
		t.Fatalf("answers out of order or refusal missing: %s", replay)
	}
	if !strings.Contains(string(replay[2]), `"p3"`) || !strings.Contains(string(replay[3]), "thread/goal/cleared") {
		t.Fatalf("resume answer and its announcement missing: %s", replay)
	}
	if strings.Contains(string(replay[3]), "secret-value") {
		t.Fatalf("credential field reached the client: %s", replay[3])
	}
}

func TestParseNativeStartupRequestIgnoresWhatTheServerReplaces(t *testing.T) {
	first, ok := ParseNativeStartupRequest([]byte(`{"id":7,"method":"thread/resume","params":{"threadId":"thread-a","cwd":"/one","model":"a"}}`), "thread-a")
	second, _ := ParseNativeStartupRequest([]byte(`{"id":"x","method":"thread/resume","params":{"threadId":"thread-b","cwd":"/two","model":"b"}}`), "thread-b")
	if !ok || first.Key != second.Key || !first.Startup {
		t.Fatalf("keys differ: %q %q", first.Key, second.Key)
	}
	if strings.Contains(string(first.Portable), "thread-a") || strings.Contains(string(first.Portable), `"id"`) {
		t.Fatalf("portable form keeps the thread or identifier: %s", first.Portable)
	}
	other, _ := ParseNativeStartupRequest([]byte(`{"id":8,"method":"thread/read","params":{"threadId":"thread-a","includeTurns":true}}`), "thread-a")
	plain, _ := ParseNativeStartupRequest([]byte(`{"id":9,"method":"thread/read","params":{"threadId":"thread-a","includeTurns":false}}`), "thread-a")
	if other.Key == plain.Key {
		t.Fatal("different parameters share a key")
	}
	if turn, _ := ParseNativeStartupRequest([]byte(`{"id":1,"method":"turn/start","params":{}}`), ""); turn.Startup {
		t.Fatal("turn/start counted as startup")
	}
	if _, ok := ParseNativeStartupRequest([]byte(`{"id":1,"result":{}}`), ""); ok {
		t.Fatal("a response parsed as a request")
	}
}

func TestLinkCompressesAndBoundsDecodedMessages(t *testing.T) {
	big := strings.Repeat("a", 4<<20)
	upgrader := websocket.Upgrader{EnableCompression: true}
	sent := make(chan error, 1)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if !strings.Contains(request.Header.Get("Sec-WebSocket-Extensions"), "permessage-deflate") {
			t.Error("the client did not offer compression")
		}
		conn, err := upgrader.Upgrade(writer, request, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		conn.WriteJSON(map[string]string{"data": "small"})
		// Sixteen megabytes that travel as a few kilobytes.
		sent <- conn.WriteJSON([]string{big, big, big, big})
		conn.ReadMessage()
	}))
	defer server.Close()
	dialer := websocket.Dialer{EnableCompression: true}
	conn, _, err := dialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetReadLimit(linkMessageLimit)
	var small map[string]string
	if err := readLinkJSON(conn, &small); err != nil || small["data"] != "small" {
		t.Fatalf("small message: %v %v", small, err)
	}
	var large []string
	if err := readLinkJSON(conn, &large); !errors.Is(err, websocket.ErrReadLimit) {
		t.Fatalf("a message decoding past the limit was read: %v", err)
	}
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
}
