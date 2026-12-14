package fenbase

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestNativeAttachmentConfinesRequestsToThread(t *testing.T) {
	attachment := &nativeAttachment{host: &Host{remote: "thread-a"}}
	for _, request := range []string{
		`{"id":1,"method":"thread/read","params":{"threadId":"thread-b"}}`,
		`{"id":1,"method":"thread/start","params":{}}`,
		`{"id":1,"method":"command/exec","params":{"command":["sh"]}}`,
		`{"id":1,"method":"config/value/write","params":{}}`,
		`{"id":1,"method":"account/login/start","params":{}}`,
	} {
		if _, err := attachment.validate(json.RawMessage(request)); err == nil {
			t.Fatalf("allowed unscoped request: %s", request)
		}
	}
	result, err := attachment.validate(json.RawMessage(`{"id":5,"method":"thread/resume","params":{"threadId":"thread-a","path":"/another/session","history":[],"cwd":"/operator","config":{"mcp_servers":{}},"sandbox":"danger-full-access"}}`))
	if err != nil {
		t.Fatal(err)
	}
	var response struct {
		Params map[string]any `json:"params"`
	}
	if err := json.Unmarshal(result, &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Params) != 1 || response.Params["threadId"] != "thread-a" {
		t.Fatalf("unsafe resume overrides: %s", result)
	}
}

func TestNativePermissionSelectionKeepsTenantWorkspace(t *testing.T) {
	attachment := &nativeAttachment{host: &Host{remote: "thread-a"}}
	result, err := attachment.validate(json.RawMessage(`{"id":1,"method":"thread/settings/update","params":{"threadId":"thread-a","approvalPolicy":"on-request","approvalsReviewer":"guardian_subagent","cwd":"/operator","environments":[{"cwd":"/other"}],"sandboxPolicy":{"type":"workspaceWrite","writableRoots":["/operator"]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	var response struct{ Params map[string]json.RawMessage }
	if err := json.Unmarshal(result, &response); err != nil {
		t.Fatal(err)
	}
	if string(response.Params["approvalPolicy"]) != `"on-request"` || string(response.Params["approvalsReviewer"]) != `"user"` {
		t.Fatalf("native approval selection was lost: %s", result)
	}
	if strings.Contains(string(result), "/operator") || response.Params["environments"] != nil {
		t.Fatalf("local filesystem overrides escaped: %s", result)
	}
	if _, err := attachment.validate(json.RawMessage(`{"id":2,"method":"thread/settings/update","params":{"threadId":"thread-b","approvalPolicy":"never"}}`)); err == nil {
		t.Fatal("changed another thread's permissions")
	}
}

func TestNativeTurnIsRetainedWithoutFenbaseSend(t *testing.T) {
	store, server, session, _ := recoveryFixture(t)
	host := &Host{server: server, session: session, protocol: "codex", remote: "thread-a"}
	line := `{"method":"turn/started","params":{"threadId":"thread-a","turn":{"id":"native-turn","status":"inProgress","items":[]}}}`
	var message map[string]any
	if err := json.Unmarshal([]byte(line), &message); err != nil {
		t.Fatal(err)
	}
	if err := host.recordTrajectory(line, message); err != nil {
		t.Fatal(err)
	}
	prompted, err := store.SessionPrompted(session)
	if err != nil || !prompted {
		t.Fatalf("native turn lost on resume: prompted=%v err=%v", prompted, err)
	}
	if host.currentTurn() != "native-turn" {
		t.Fatal("native turn cannot be interrupted")
	}
	// Repeated notifications must not create a second logical turn.
	if err := host.recordTrajectory(line, message); err != nil {
		t.Fatal(err)
	}
	events, err := store.Events(session, 0, 128)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, event := range events {
		if event.Kind == "turn.started" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("recorded %d turns", count)
	}
}

func TestTerminalAgentsDoNotLaunchHeadlessProtocols(t *testing.T) {
	for id, launch := range installedLaunches {
		if id == "codex" {
			continue
		}
		before := append([]string{"/pinned/agent"}, launch.arguments...)
		got := nativeTerminalCommand(id, before)
		if len(got) == 0 || got[0] != "/pinned/agent" {
			t.Fatalf("lost pinned executable for %s: %v", id, got)
		}
		for _, arg := range got {
			if arg == "--print" || arg == "acp" || arg == "app-server" || arg == "rpc" || arg == "stdio" {
				t.Fatalf("%s still starts a headless protocol: %v", id, got)
			}
		}
	}
}

func TestNativeClientRedactionPreservesProtocol(t *testing.T) {
	host := &Host{secrets: []string{"private-token", "thread/read"}}
	raw := host.nativeClientMessage([]byte(`{"id":123,"method":"thread/read","result":{"config":{"env":{"API_TOKEN":"private-token"}},"text":"private-token"}}`))
	var message map[string]any
	if err := json.Unmarshal(raw, &message); err != nil {
		t.Fatal(err)
	}
	if message["method"] != "thread/read" {
		t.Fatalf("protocol was redacted: %s", raw)
	}
	if strings.Contains(string(raw), "private-token") {
		t.Fatal("credential leaked")
	}
}
