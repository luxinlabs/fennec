package fenbase

import (
	"bufio"
	"encoding/json"
	"fennec/internal/agentservice"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// codexHost wires a Host to a scripted native transcript: every write the
// host makes lands in input, and read replays the given native lines.
func codexHost(t *testing.T, server *Server, session Session, epoch uint64) (*Host, *runtimeInput) {
	t.Helper()
	input := &runtimeInput{}
	host := &Host{command: &exec.Cmd{}, input: input, session: session, protocol: harnessProtocol(session.Harness), server: server, done: make(chan struct{})}
	host.key = agentservice.RuntimeKey{PrincipalEpoch: epoch}
	return host, input
}

func nativeWrites(t *testing.T, input *runtimeInput) []map[string]any {
	t.Helper()
	var writes []map[string]any
	scanner := bufio.NewScanner(strings.NewReader(input.String()))
	for scanner.Scan() {
		var message map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &message); err != nil {
			t.Fatal(err)
		}
		writes = append(writes, message)
	}
	input.Reset()
	return writes
}

func threadRequest(t *testing.T, writes []map[string]any) map[string]any {
	t.Helper()
	for _, message := range writes {
		if message["id"] == "new" {
			return message
		}
	}
	t.Fatalf("no thread request in %v", writes)
	return nil
}

func replayNative(host *Host, lines ...string) {
	host.read(strings.NewReader(strings.Join(lines, "\n")+"\n"), false)
}

func storedSession(t *testing.T, store *Store, id string) Session {
	t.Helper()
	session, exists := store.Snapshot().Sessions[id]
	if !exists {
		t.Fatalf("session %s missing", id)
	}
	return session
}

// FEN-1242: a Codex session that never received a prompt has a native_id
// but no rollout, so after a server restart it must start a new thread
// rather than fail on thread/resume, and then accept prompts normally.
func TestCodexSessionNeverPromptedRecoversAfterRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	user := User{ID: "owner", Name: "owner", Epoch: 1}
	if err := store.Update(func(state *State) error { state.Users[user.ID] = user; return nil }); err != nil {
		t.Fatal(err)
	}
	workspace, err := store.CreateWorkspace(user, "shared")
	if err != nil {
		t.Fatal(err)
	}
	session := Session{ID: "codex-session", Owner: user.ID, Workspace: workspace.ID, Harness: "codex", State: "created"}
	if err := store.Update(func(state *State) error { state.Sessions[session.ID] = session; return nil }); err != nil {
		t.Fatal(err)
	}

	// First server: the session starts a thread and is never prompted.
	host, input := codexHost(t, NewServer(store, Config{}), session, user.Epoch)
	replayNative(host, `{"id":"init","result":{}}`)
	if request := threadRequest(t, nativeWrites(t, input)); request["method"] != "thread/start" {
		t.Fatalf("new session request = %v", request)
	}
	replayNative(host, `{"id":"new","result":{"thread":{"id":"thread-unprompted"}}}`)
	// The empty thread is checkpointed by naming it before the session is ready (FEN-1384).
	replayNative(host, `{"id":"native-ready","result":{}}`)
	if got := storedSession(t, store, session.ID).NativeID; got != "thread-unprompted" {
		t.Fatalf("native id = %q", got)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	// Restart: reopen the store under a new server and start the session.
	store, err = OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	server := NewServer(store, Config{})
	restored := storedSession(t, store, session.ID)
	host, input = codexHost(t, server, restored, user.Epoch)
	replayNative(host, `{"id":"init","result":{}}`)
	request := threadRequest(t, nativeWrites(t, input))
	if request["method"] != "thread/start" {
		t.Fatalf("restart resumed a thread without a rollout: %v", request)
	}
	if params, _ := request["params"].(map[string]any); params["threadId"] != nil {
		t.Fatalf("fresh thread request carries the old thread: %v", request)
	}
	replayNative(host, `{"id":"new","result":{"thread":{"id":"thread-fresh"}}}`)
	// The empty thread is checkpointed by naming it before the session is ready (FEN-1384).
	replayNative(host, `{"id":"native-ready","result":{}}`)
	recovered := storedSession(t, store, session.ID)
	if recovered.State != "running" || recovered.NativeID != "thread-fresh" || recovered.Error != "" {
		t.Fatalf("recovered session = %+v", recovered)
	}

	// The recovered session accepts a prompt on the new thread.
	if err := host.Input("hello after restart"); err != nil {
		t.Fatal(err)
	}
	var turn map[string]any
	for _, message := range nativeWrites(t, input) {
		if message["method"] == "turn/start" {
			turn = message
		}
	}
	if params, _ := turn["params"].(map[string]any); params["threadId"] != "thread-fresh" {
		t.Fatalf("prompt went to %v", turn)
	}
}

// A prompted Codex session still resumes its thread, and if Codex reports
// that the thread has no rollout it starts a new thread once instead of
// failing the session.
func TestCodexResumeWithoutRolloutStartsFreshThread(t *testing.T) {
	store, server, session, _ := recoveryFixture(t)
	user := store.Snapshot().Users[session.Owner]
	session.NativeID = "thread-lost"
	if err := store.Update(func(state *State) error { state.Sessions[session.ID] = session; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendEvent(session, "turn.started", agentservice.TurnItem{Turn: "earlier", State: "in_progress"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendEvent(session, "turn.completed", agentservice.TurnItem{Turn: "earlier", State: "completed"}); err != nil {
		t.Fatal(err)
	}
	host, input := codexHost(t, server, session, user.Epoch)
	replayNative(host, `{"id":"init","result":{}}`)
	request := threadRequest(t, nativeWrites(t, input))
	if params, _ := request["params"].(map[string]any); request["method"] != "thread/resume" || params["threadId"] != "thread-lost" {
		t.Fatalf("prompted session did not resume its thread: %v", request)
	}
	replayNative(host, `{"id":"new","error":{"code":-32600,"message":"no rollout found for thread id thread-lost"}}`)
	if request := threadRequest(t, nativeWrites(t, input)); request["method"] != "thread/start" {
		t.Fatalf("no fresh thread after missing rollout: %v", request)
	}
	if got := storedSession(t, store, session.ID); got.State == "failed" {
		t.Fatalf("session failed: %+v", got)
	}
	replayNative(host, `{"id":"new","result":{"thread":{"id":"thread-replacement"}}}`)
	// The empty thread is checkpointed by naming it before the session is ready (FEN-1384).
	replayNative(host, `{"id":"native-ready","result":{}}`)
	if got := storedSession(t, store, session.ID); got.State != "running" || got.NativeID != "thread-replacement" {
		t.Fatalf("session = %+v", got)
	}
	// A second missing-rollout error is not retried again.
	if host.retryCodexThread(map[string]any{"message": "no rollout found for thread id thread-replacement"}) {
		t.Fatal("fresh thread retried twice")
	}
}

// Other harnesses keep their resume path: a failed ACP session/load still
// fails the session.
func TestNonCodexResumeFailureUnchanged(t *testing.T) {
	store, server, session, _ := recoveryFixture(t)
	user := store.Snapshot().Users[session.Owner]
	for _, harness := range HarnessCatalog() {
		if harness.Protocol == "acp" {
			session.Harness = harness.ID
			break
		}
	}
	if harnessProtocol(session.Harness) != "acp" {
		t.Fatal("no ACP harness in the catalog")
	}
	session.NativeID = "acp-session"
	if err := store.Update(func(state *State) error { state.Sessions[session.ID] = session; return nil }); err != nil {
		t.Fatal(err)
	}
	host, input := codexHost(t, server, session, user.Epoch)
	replayNative(host, `{"jsonrpc":"2.0","id":"init","result":{}}`)
	request := threadRequest(t, nativeWrites(t, input))
	if params, _ := request["params"].(map[string]any); request["method"] != "session/load" || params["sessionId"] != "acp-session" {
		t.Fatalf("acp request = %v", request)
	}
	replayNative(host, `{"jsonrpc":"2.0","id":"new","error":{"code":-32600,"message":"no rollout found"}}`)
	if got := storedSession(t, store, session.ID); got.State != "failed" {
		t.Fatalf("acp session = %+v", got)
	}
}
