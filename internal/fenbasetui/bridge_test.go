package fenbasetui

import (
	"context"
	"encoding/json"
	"errors"
	"fennec/fenbase"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func portable(t *testing.T, messages ...string) Startup {
	t.Helper()
	recorder := &recorder{}
	for _, message := range messages {
		request, ok := fenbase.ParseNativeStartupRequest([]byte(message), "thread-a")
		recorder.add(request, ok, false)
	}
	startup, complete, _, _ := recorder.finish()
	if !complete {
		t.Fatal("startup did not reach thread/resume")
	}
	return startup
}

var startupMessages = []string{
	`{"id":"initialize","method":"initialize","params":{"clientInfo":{"name":"codex-tui","version":"1"}}}`,
	`{"method":"initialized"}`,
	`{"id":1,"method":"account/read","params":{"refreshToken":false}}`,
	`{"id":2,"method":"account/rateLimits/read","params":{}}`,
	`{"id":3,"method":"thread/resume","params":{"threadId":"thread-a","cwd":"/Users/owner"}}`,
	`{"id":4,"method":"thread/turns/list","params":{"threadId":"thread-a"}}`,
}

// preflightAnswers is what a server returns for the startup above.
func preflightAnswers() Opened {
	return Opened{Attachment: "attachment-1", Thread: "thread-b", Agent: "codex", Ensured: true, PreflightDone: 5, Preflight: []json.RawMessage{
		json.RawMessage(`{"id":"fenbase-preflight-0","result":{"userAgent":"codex"}}`),
		json.RawMessage(`{"method":"account/updated","params":{}}`),
		json.RawMessage(`{"id":"fenbase-preflight-2","result":{"account":"owner"}}`),
		json.RawMessage(`{"id":"fenbase-preflight-3","result":{"thread":{"id":"thread-b"}}}`),
		json.RawMessage(`{"method":"thread/goal/cleared","params":{}}`),
		json.RawMessage(`{"id":"fenbase-preflight-4","result":{"data":[]}}`),
	}}
}

func TestStartupOmitsNetworkBoundRequestsAndIdentifiers(t *testing.T) {
	startup := portable(t, startupMessages...)
	if len(startup.Requests) != 5 {
		t.Fatalf("recorded %d requests: %s", len(startup.Requests), startup.Requests)
	}
	sent := startup.Preflight()
	joined := ""
	for _, message := range sent {
		joined += string(message) + "\n"
	}
	if strings.Contains(joined, "rateLimits") || strings.Contains(joined, "thread-a") || !strings.Contains(joined, fenbase.NativeThreadPlaceholder) {
		t.Fatalf("preflight = %s", joined)
	}
	if strings.Contains(string(sent[1]), `"id"`) || !strings.Contains(string(sent[0]), `"fenbase-preflight-0"`) || strings.Contains(joined, "notification") {
		t.Fatalf("identifiers wrong: %s", joined)
	}
	if !startup.Same(Startup{Requests: []json.RawMessage{startup.Requests[4], startup.Requests[3], startup.Requests[2], startup.Requests[1], startup.Requests[0]}}) {
		t.Fatal("order changed what the startup is")
	}
	fewer := Startup{Requests: []json.RawMessage{startup.Requests[3], startup.Requests[0]}}
	if !startup.Covers(fewer) || fewer.Covers(startup) || startup.Covers(Startup{Requests: []json.RawMessage{startup.Requests[0], startup.Requests[0]}}) {
		t.Fatal("a startup covers exactly the requests it holds")
	}
}

func TestReplayAnswersPredictedRequestsLocally(t *testing.T) {
	state := newReplay(portable(t, startupMessages...), preflightAnswers())
	if state == nil {
		t.Fatal("no replay")
	}
	ask := func(message string) ([]json.RawMessage, replayOutcome) {
		// A new session has another thread than the recorded one.
		request, _ := fenbase.ParseNativeStartupRequest([]byte(strings.ReplaceAll(message, "thread-a", "thread-b")), "thread-b")
		return state.take(request)
	}
	answers, outcome := ask(`{"id":"init-9","method":"initialize","params":{"clientInfo":{"name":"codex-tui","version":"1"}}}`)
	if outcome != replayAnswered || len(answers) != 2 || !strings.Contains(string(answers[0]), `"init-9"`) || !strings.Contains(string(answers[1]), "account/updated") {
		t.Fatalf("initialize: %v %s", outcome, answers)
	}
	if answers, outcome = ask(`{"method":"initialized"}`); outcome != replayAnswered || len(answers) != 0 {
		t.Fatalf("initialized: %v %s", outcome, answers)
	}
	// Asked before the resume it was predicted after.
	if answers, outcome = ask(`{"id":41,"method":"thread/turns/list","params":{"threadId":"thread-a"}}`); outcome != replayAnswered || len(answers) != 1 || !strings.Contains(string(answers[0]), `"id":41`) {
		t.Fatalf("turns: %v %s", outcome, answers)
	}
	if _, outcome = ask(`{"id":42,"method":"thread/turns/list","params":{"threadId":"thread-a"}}`); outcome != replayLive {
		t.Fatal("an answer was used twice")
	}
	if _, outcome = ask(`{"id":43,"method":"model/list","params":{}}`); outcome != replayLive {
		t.Fatal("an unpredicted request was answered")
	}
	answers, outcome = ask(`{"id":44,"method":"thread/resume","params":{"threadId":"thread-a","cwd":"/elsewhere"}}`)
	if outcome != replayAnswered || len(answers) != 2 || !strings.Contains(string(answers[0]), `"id":44`) || !strings.Contains(string(answers[1]), "thread/goal/cleared") {
		t.Fatalf("resume: %v %s", outcome, answers)
	}
}

func TestReplayResetsWhenTheUIInitializesDifferently(t *testing.T) {
	state := newReplay(portable(t, startupMessages...), preflightAnswers())
	request, _ := fenbase.ParseNativeStartupRequest([]byte(`{"id":1,"method":"initialize","params":{"clientInfo":{"name":"codex-tui","version":"2"}}}`), "thread-b")
	if _, outcome := state.take(request); outcome != replayReset {
		t.Fatalf("outcome = %v", outcome)
	}
}

// fakeServer is the Fenbase side of a bridge.
type fakeServer struct {
	mu      sync.Mutex
	calls   []string
	written []string
	toUI    chan json.RawMessage
	opened  int
}

func (server *fakeServer) Call(ctx context.Context, operation, session string, input, output any) error {
	data, _ := json.Marshal(input)
	server.mu.Lock()
	server.calls = append(server.calls, operation)
	server.mu.Unlock()
	switch operation {
	case "session.tui.read":
		select {
		case message := <-server.toUI:
			return json.Unmarshal([]byte(`{"messages":[`+string(message)+`]}`), output)
		case <-ctx.Done():
			return ctx.Err()
		}
	case "session.tui.write":
		var request struct {
			Messages []json.RawMessage `json:"messages"`
		}
		json.Unmarshal(data, &request)
		refused := make([]string, len(request.Messages))
		server.mu.Lock()
		for index, message := range request.Messages {
			server.written = append(server.written, string(message))
			if strings.Contains(string(message), "thread/list") {
				refused[index] = "native method is not available for this attachment: thread/list"
			}
		}
		server.mu.Unlock()
		return json.Unmarshal([]byte(`{"ok":true,"errors":`+string(mustJSON(refused))+`}`), output)
	case "session.tui.open":
		server.mu.Lock()
		server.opened++
		server.mu.Unlock()
		return json.Unmarshal([]byte(`{"attachment":"attachment-2","thread_id":"thread-b","agent":"codex","ensured":true}`), output)
	case "session.tui.close":
		return nil
	}
	return errors.New("unexpected " + operation)
}

func mustJSON(value any) []byte {
	data, _ := json.Marshal(value)
	return data
}

func dialBridge(t *testing.T, bridge *Bridge) *websocket.Conn {
	t.Helper()
	dialer := websocket.Dialer{NetDial: func(_, _ string) (net.Conn, error) { return net.Dial("unix", bridge.Socket) }}
	conn, _, err := dialer.Dial("ws://localhost/", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func read(t *testing.T, conn *websocket.Conn) string {
	t.Helper()
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, data, err := conn.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestBridgeAnswersStartupWithoutTheServerAndForwardsTheRest(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TMPDIR", shortTemp(t))
	server := &fakeServer{toUI: make(chan json.RawMessage, 4)}
	recorded := make(chan Startup, 1)
	bridge, err := Serve(context.Background(), server, "quiet-river", preflightAnswers(), portable(t, startupMessages...), func(startup Startup) { recorded <- startup })
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()
	ui := dialBridge(t, bridge)
	ui.WriteMessage(websocket.TextMessage, []byte(`{"id":"i","method":"initialize","params":{"clientInfo":{"name":"codex-tui","version":"1"}}}`))
	if answer := read(t, ui); !strings.Contains(answer, `"id":"i"`) || !strings.Contains(answer, "userAgent") {
		t.Fatalf("initialize answer = %s", answer)
	}
	if announced := read(t, ui); !strings.Contains(announced, "account/updated") {
		t.Fatalf("announcement = %s", announced)
	}
	ui.WriteMessage(websocket.TextMessage, []byte(`{"method":"initialized"}`))
	ui.WriteMessage(websocket.TextMessage, []byte(`{"id":5,"method":"thread/resume","params":{"threadId":"thread-b","cwd":"/here"}}`))
	if answer := read(t, ui); !strings.Contains(answer, `"id":5`) {
		t.Fatalf("resume answer = %s", answer)
	}
	read(t, ui) // thread/goal/cleared
	server.mu.Lock()
	written := len(server.written)
	server.mu.Unlock()
	if written != 0 {
		t.Fatalf("the predicted startup reached the server: %v", server.written)
	}
	// Not predicted: forwarded, and a refusal comes back as its error.
	ui.WriteMessage(websocket.TextMessage, []byte(`{"id":6,"method":"thread/list","params":{}}`))
	if answer := read(t, ui); !strings.Contains(answer, `"id":6`) || !strings.Contains(answer, "not available") {
		t.Fatalf("refusal = %s", answer)
	}
	server.toUI <- json.RawMessage(`{"method":"turn/started","params":{}}`)
	if message := read(t, ui); !strings.Contains(message, "turn/started") {
		t.Fatalf("live message = %s", message)
	}
	// Acting on the thread ends the startup; what was asked is remembered.
	ui.WriteMessage(websocket.TextMessage, []byte(`{"id":7,"method":"turn/start","params":{"threadId":"thread-b"}}`))
	ui.Close()
	select {
	case startup := <-recorded:
		if len(startup.Requests) != 4 {
			t.Fatalf("recorded %s", startup.Requests)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("startup was not recorded")
	}
	select {
	case <-bridge.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("bridge outlived its UI")
	}
}

func TestBridgeTakesACleanAttachmentForAnotherUIBuild(t *testing.T) {
	t.Setenv("TMPDIR", shortTemp(t))
	server := &fakeServer{toUI: make(chan json.RawMessage, 4)}
	bridge, err := Serve(context.Background(), server, "quiet-river", preflightAnswers(), portable(t, startupMessages...), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()
	ui := dialBridge(t, bridge)
	ui.WriteMessage(websocket.TextMessage, []byte(`{"id":"i","method":"initialize","params":{"clientInfo":{"name":"codex-tui","version":"2"}}}`))
	deadline := time.Now().Add(5 * time.Second)
	for {
		server.mu.Lock()
		opened, written := server.opened, append([]string{}, server.written...)
		server.mu.Unlock()
		if opened == 1 && len(written) == 1 && strings.Contains(written[0], `"version":"2"`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("opened %d, written %v", opened, written)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if bridge.currentAttachment() != "attachment-2" {
		t.Fatalf("attachment = %s", bridge.currentAttachment())
	}
}

// shortTemp keeps the bridge's Unix socket path within the platform limit.
func shortTemp(t *testing.T) string {
	t.Helper()
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(directory) > 60 {
		directory = "/tmp"
	}
	return directory
}
